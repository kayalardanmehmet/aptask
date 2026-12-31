package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"aptask/internal/cli/client"
	"aptask/internal/cli/config"
	"aptask/internal/cli/worktree"
	"aptask/internal/protocol"
)

const (
	defaultHeartbeatInterval = 15 * time.Second
	defaultPollInterval      = 60 * time.Second
	defaultLogFlushInterval  = 250 * time.Millisecond
	defaultLogBatchSize      = 20
	wsSendQueueSize          = 128
)

// ExecutionContext provides everything an AI runner needs once a task is claimed and its worktree is ready.
type ExecutionContext struct {
	Task               protocol.Task
	Component          protocol.Component
	Run                protocol.TaskRun
	Comments           []protocol.TaskComment
	Attachments        []protocol.TaskAttachment
	RepoBinding        config.LocalRepoBinding
	RepoConfig         protocol.RepoBindingConfig
	EffectiveModelTier     protocol.ModelTier
	Model                  string
	Effort                 string
	PreviousRunInterrupted bool
	WorktreePath           string
	BranchName         string
	Reused             bool
	Log                func(stream, content string)
}

// TaskExecutor executes a claimed task inside its provisioned git worktree.
// Phase 3 plugs in the agy & claude CLI runner adapters here.
type TaskExecutor interface {
	Execute(ctx context.Context, execCtx ExecutionContext) error
}

// Phase2StubExecutor validates worktree provisioning and pauses the task gracefully until Phase 3 runners arrive.
type Phase2StubExecutor struct {
	Client *client.Client
}

func (e Phase2StubExecutor) Execute(ctx context.Context, ec ExecutionContext) error {
	ec.Log("system", fmt.Sprintf("Worktree prepared at %s (branch: %s, runner: %s)", ec.WorktreePath, ec.BranchName, ec.RepoConfig.Runner))
	ec.Log("system", "AI runner execution (agy / claude) will run here starting in Phase 3.")
	if e.Client != nil {
		status := protocol.TaskStatusNeedsInput
		question := fmt.Sprintf("Worktree prepared on branch %s. AI runner (%s) execution is scheduled in Phase 3.", ec.BranchName, ec.RepoConfig.Runner)
		_, err := e.Client.UpdateTask(ctx, ec.Task.ID, protocol.WorkerTaskUpdateRequest{
			RunID:           ec.Run.ID,
			Status:          &status,
			PendingQuestion: &question,
			RunStatus:       "needs_input",
		})
		return err
	}
	return nil
}

type Options struct {
	Config            config.GlobalConfig
	Client            *client.Client
	Worktrees         *worktree.Manager
	Executor          TaskExecutor
	HeartbeatInterval time.Duration
	PollInterval      time.Duration
	MaxConcurrency    int
	Logger            *log.Logger
}

type Daemon struct {
	cfg               config.GlobalConfig
	client            *client.Client
	worktrees         *worktree.Manager
	executor          TaskExecutor
	heartbeatInterval time.Duration
	pollInterval      time.Duration
	maxConcurrency    int
	logger            *log.Logger
	hostname          string

	claimCh chan struct{}
	sem     chan struct{}
	wg      sync.WaitGroup

	mu          sync.Mutex
	activeTasks map[string]context.CancelFunc
	wsSend      chan []byte
}

func New(opts Options) *Daemon {
	hb := opts.HeartbeatInterval
	if hb <= 0 {
		hb = defaultHeartbeatInterval
	}
	poll := opts.PollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}
	maxConc := opts.MaxConcurrency
	if maxConc <= 0 {
		maxConc = 1
	}
	logger := opts.Logger
	if logger == nil {
		logger = log.Default()
	}
	exec := opts.Executor
	if exec == nil {
		exec = NewRunnerExecutor(opts.Client)
	}
	wt := opts.Worktrees
	if wt == nil {
		wtDir := opts.Config.WorktreesDir
		if wtDir == "" {
			wtDir, _ = config.DefaultWorktreesDir()
		}
		wt = worktree.NewManager(wtDir)
	}
	hostname, _ := os.Hostname()

	return &Daemon{
		cfg:               opts.Config,
		client:            opts.Client,
		worktrees:         wt,
		executor:          exec,
		heartbeatInterval: hb,
		pollInterval:      poll,
		maxConcurrency:    maxConc,
		logger:            logger,
		hostname:          hostname,
		claimCh:           make(chan struct{}, 1),
		sem:               make(chan struct{}, maxConc),
		activeTasks:       make(map[string]context.CancelFunc),
	}
}

// Run executes the worker daemon until ctx is cancelled.
func (d *Daemon) Run(ctx context.Context) error {
	// Sync worker metadata (e.g. max_concurrency) if reachable.
	if whoami, err := d.client.WhoAmI(ctx); err == nil {
		if whoami.Worker.MaxConcurrency > 0 && whoami.Worker.MaxConcurrency != d.maxConcurrency {
			d.maxConcurrency = whoami.Worker.MaxConcurrency
			d.sem = make(chan struct{}, d.maxConcurrency)
		}
		d.logger.Printf("worker %q (%s) initialized — %d local repo binding(s), concurrency=%d",
			whoami.Worker.Name, whoami.Worker.ID, len(d.cfg.Repos), d.maxConcurrency)
	} else if ctx.Err() != nil {
		return nil
	} else {
		d.logger.Printf("warning: initial whoami check failed (will keep retrying via WS): %v", err)
	}

	d.wg.Add(1)
	go func() {
		defer d.wg.Done()
		d.claimLoop(ctx)
	}()

	d.wsReconnectLoop(ctx)

	// Cancel any in-flight tasks and wait for clean teardown.
	d.cancelAllTasks()
	d.wg.Wait()
	return nil
}

func (d *Daemon) wsReconnectLoop(ctx context.Context) {
	backoff := time.Second
	const maxBackoff = 30 * time.Second

	for {
		if ctx.Err() != nil {
			return
		}

		connectedAt := time.Now()
		err := d.runWSSession(ctx)
		if ctx.Err() != nil {
			return
		}

		// Reset backoff if the connection stayed healthy for at least 15s.
		if time.Since(connectedAt) >= 15*time.Second {
			backoff = time.Second
		}

		jitter := time.Duration(rand.Int63n(int64(backoff/4) + 1))
		wait := backoff + jitter
		d.logger.Printf("websocket disconnected (%v); reconnecting in %s...", err, wait.Round(time.Millisecond))

		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (d *Daemon) runWSSession(ctx context.Context) error {
	wsURL, err := d.client.WorkerWSURL()
	if err != nil {
		return err
	}

	dialCtx, dialCancel := context.WithTimeout(ctx, 15*time.Second)
	conn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization": []string{"Bearer " + d.cfg.WorkerToken},
		},
	})
	dialCancel()
	if err != nil {
		return err
	}
	conn.SetReadLimit(1 << 20)

	sessCtx, sessCancel := context.WithCancel(ctx)
	sendCh := make(chan []byte, wsSendQueueSize)

	d.mu.Lock()
	d.wsSend = sendCh
	d.mu.Unlock()

	defer func() {
		sessCancel()
		d.mu.Lock()
		if d.wsSend == sendCh {
			d.wsSend = nil
		}
		d.mu.Unlock()
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	d.logger.Printf("connected to %s", wsURL)

	// Start outbound writer goroutine.
	writeErrCh := make(chan error, 1)
	go func() {
		for {
			select {
			case <-sessCtx.Done():
				writeErrCh <- nil
				return
			case frame := <-sendCh:
				wCtx, wCancel := context.WithTimeout(sessCtx, 10*time.Second)
				err := conn.Write(wCtx, websocket.MessageText, frame)
				wCancel()
				if err != nil {
					sessCancel()
					writeErrCh <- err
					return
				}
			}
		}
	}()

	// Send worker.hello immediately.
	d.sendWS(protocol.EventWorkerHello, protocol.WorkerHelloPayload{
		Hostname:      d.hostname,
		Version:       protocol.Version,
		ComponentIDs:  d.cfg.ComponentIDs(),
		ActiveTaskIDs: d.activeTaskIDs(),
	})

	// Trigger immediate claim & cleanup sync on every connect/reconnect.
	d.triggerClaim()
	go d.syncPendingCleanups(sessCtx)

	// Start heartbeat loop.
	go func() {
		ticker := time.NewTicker(d.heartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessCtx.Done():
				return
			case <-ticker.C:
				d.sendHeartbeat()
			}
		}
	}()

	// Read incoming server frames.
	for {
		_, data, err := conn.Read(sessCtx)
		if err != nil {
			select {
			case wErr := <-writeErrCh:
				if wErr != nil {
					return wErr
				}
			default:
			}
			return err
		}

		var env protocol.WSEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		d.handleServerEvent(ctx, env)
	}
}

func (d *Daemon) handleServerEvent(ctx context.Context, env protocol.WSEnvelope) {
	switch env.Type {
	case protocol.EventTaskAvailable:
		d.triggerClaim()

	case protocol.EventTaskCancel:
		var p protocol.TaskCancelPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || p.TaskID == "" {
			return
		}
		d.logger.Printf("received cancel signal for task %s (%s)", p.TaskID, p.Reason)
		d.cancelTask(p.TaskID)

	case protocol.EventWorktreeCleanup:
		var p protocol.WorktreeCleanupPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || p.TaskID == "" {
			return
		}
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.cleanupTaskWorktree(ctx, p)
		}()
	}
}

func (d *Daemon) triggerClaim() {
	select {
	case d.claimCh <- struct{}{}:
	default:
	}
}

func (d *Daemon) claimLoop(ctx context.Context) {
	ticker := time.NewTicker(d.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-d.claimCh:
			d.tryClaimAvailable(ctx)
		case <-ticker.C:
			d.tryClaimAvailable(ctx)
		}
	}
}

func (d *Daemon) tryClaimAvailable(ctx context.Context) {
	compIDs := d.cfg.ComponentIDs()
	if len(compIDs) == 0 {
		return
	}

	for {
		// Only claim if a concurrency slot is immediately free.
		select {
		case d.sem <- struct{}{}:
		default:
			return
		}

		resp, err := d.client.ClaimTask(ctx, compIDs)
		if err != nil {
			<-d.sem
			if ctx.Err() == nil {
				d.logger.Printf("claim check failed: %v", err)
			}
			return
		}
		if !resp.Claimed || resp.Task == nil || resp.Component == nil || resp.Run == nil {
			<-d.sem
			return
		}

		d.wg.Add(1)
		go func(claimed protocol.ClaimTaskResponse) {
			defer d.wg.Done()
			defer func() {
				<-d.sem
				d.sendHeartbeat()
				d.triggerClaim()
			}()
			d.executeClaimedTask(ctx, claimed)
		}(resp)
	}
}

func (d *Daemon) executeClaimedTask(parentCtx context.Context, claimed protocol.ClaimTaskResponse) {
	task := *claimed.Task
	comp := *claimed.Component
	run := *claimed.Run

	binding, ok := d.cfg.FindRepoByComponentID(task.ComponentID)
	if !ok {
		d.logger.Printf("task %s references unbound local component %s", task.ID, task.ComponentID)
		d.failTask(parentCtx, task.ID, run.ID, fmt.Sprintf("component %s is not configured on this workstation", task.ComponentID))
		return
	}

	repoCfg, err := config.LoadRepoConfig(binding.LocalPath)
	if err != nil {
		d.logger.Printf("failed to load .aptask.json in %s: %v", binding.LocalPath, err)
		d.failTask(parentCtx, task.ID, run.ID, fmt.Sprintf("failed to read %s: %v", config.RepoConfigFileName, err))
		return
	}

	timeout := time.Duration(repoCfg.TimeoutMinutes) * time.Minute
	if timeout <= 0 {
		timeout = time.Duration(config.DefaultTimeoutMinutes) * time.Minute
	}
	taskCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	d.registerActiveTask(task.ID, cancel)
	defer d.unregisterActiveTask(task.ID)
	d.sendHeartbeat()

	batcher := d.newLogBatcher(task.ID, run.ID)
	defer batcher.Close()

	slug := binding.ComponentSlug
	if slug == "" {
		slug = comp.Slug
	}
	baseBranch := strings.TrimSpace(comp.DefaultBranch)
	if baseBranch == "" {
		baseBranch = config.DefaultBaseBranch
	}

	wtRes, err := d.worktrees.EnsureWorktree(taskCtx, worktree.EnsureOptions{
		RepoPath:       binding.LocalPath,
		ComponentSlug:  slug,
		TaskID:         task.ID,
		TaskSeq:        task.SeqNum,
		TaskTitle:      task.Title,
		ExistingBranch: task.BranchName,
		BaseBranch:     baseBranch,
		CopyFiles:      repoCfg.CopyFiles,
		SetupCommand:   repoCfg.SetupCommand,
		LogFn:          batcher.Add,
	})
	if err != nil {
		batcher.Add("stderr", fmt.Sprintf("Worktree setup failed: %v", err))
		batcher.Flush()
		if errors.Is(taskCtx.Err(), context.Canceled) {
			return
		}
		d.failTask(context.Background(), task.ID, run.ID, fmt.Sprintf("worktree setup failed: %v", err))
		return
	}

	// Persist provisioned branch name on the server.
	if wtRes.BranchName != "" && wtRes.BranchName != task.BranchName {
		branch := wtRes.BranchName
		if updated, err := d.client.UpdateTask(taskCtx, task.ID, protocol.WorkerTaskUpdateRequest{
			RunID:      run.ID,
			BranchName: &branch,
		}); err == nil {
			task = updated
		} else {
			d.logger.Printf("warning: failed to update branch_name for task %s: %v", task.ID, err)
		}
	}

	execErr := d.executor.Execute(taskCtx, ExecutionContext{
		Task:               task,
		Component:          comp,
		Run:                run,
		Comments:           claimed.Comments,
		Attachments:        claimed.Attachments,
		RepoBinding:        binding,
		RepoConfig:         repoCfg,
		EffectiveModelTier:     claimed.EffectiveModelTier,
		Model:                  claimed.Model,
		Effort:                 claimed.Effort,
		PreviousRunInterrupted: claimed.PreviousRunInterrupted,
		WorktreePath:           wtRes.WorktreePath,
		BranchName:         wtRes.BranchName,
		Reused:             wtRes.Reused,
		Log:                batcher.Add,
	})
	batcher.Flush()

	if execErr != nil && !errors.Is(taskCtx.Err(), context.Canceled) {
		var alreadyReported *AlreadyReportedError
		if !errors.As(execErr, &alreadyReported) {
			d.logger.Printf("task %s execution failed: %v", task.ID, execErr)
			d.failTask(context.Background(), task.ID, run.ID, execErr.Error())
		} else {
			d.logger.Printf("task %s ended with reported error: %v", task.ID, execErr)
		}
	}
}

func (d *Daemon) failTask(ctx context.Context, taskID, runID, reason string) {
	failCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	status := protocol.TaskStatusFailed
	_, err := d.client.UpdateTask(failCtx, taskID, protocol.WorkerTaskUpdateRequest{
		RunID:         runID,
		Status:        &status,
		ResultSummary: &reason,
		RunStatus:     "failed",
	})
	if err != nil {
		d.logger.Printf("warning: failed to report failure for task %s: %v", taskID, err)
	}
}

func (d *Daemon) syncPendingCleanups(ctx context.Context) {
	items, err := d.client.ListCleanupTasks(ctx)
	if err != nil {
		return
	}
	for _, item := range items {
		if ctx.Err() != nil {
			return
		}
		d.cleanupTaskWorktree(ctx, protocol.WorktreeCleanupPayload{
			TaskID:      item.TaskID,
			ComponentID: item.ComponentID,
			BranchName:  item.BranchName,
			Status:      item.Status,
		})
	}
}

func (d *Daemon) cleanupTaskWorktree(ctx context.Context, p protocol.WorktreeCleanupPayload) {
	cleanCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	if binding, ok := d.cfg.FindRepoByComponentID(p.ComponentID); ok {
		wtPath := d.worktrees.WorktreePath(binding.ComponentSlug, p.TaskID)
		if _, err := os.Stat(wtPath); errors.Is(err, os.ErrNotExist) {
			return
		}
		if err := d.worktrees.RemoveWorktree(cleanCtx, binding.LocalPath, binding.ComponentSlug, p.TaskID, p.BranchName); err != nil {
			d.logger.Printf("warning: failed to remove worktree for task %s: %v", p.TaskID, err)
		} else {
			d.logger.Printf("cleaned up local worktree for %s task %s", p.Status, p.TaskID)
		}
		return
	}

	if info, ok := d.worktrees.FindWorktreeByTaskID(cleanCtx, p.TaskID); ok {
		if err := d.worktrees.RemoveWorktreePath(cleanCtx, "", info.Path, p.BranchName); err != nil {
			d.logger.Printf("warning: failed to remove orphaned worktree %s: %v", info.Path, err)
		} else {
			d.logger.Printf("cleaned up orphaned worktree %s", info.Path)
		}
	}
}

func (d *Daemon) registerActiveTask(taskID string, cancel context.CancelFunc) {
	d.mu.Lock()
	d.activeTasks[taskID] = cancel
	d.mu.Unlock()
}

func (d *Daemon) unregisterActiveTask(taskID string) {
	d.mu.Lock()
	delete(d.activeTasks, taskID)
	d.mu.Unlock()
}

func (d *Daemon) cancelTask(taskID string) {
	d.mu.Lock()
	cancel, ok := d.activeTasks[taskID]
	d.mu.Unlock()
	if ok {
		cancel()
	}
}

func (d *Daemon) cancelAllTasks() {
	d.mu.Lock()
	cancels := make([]context.CancelFunc, 0, len(d.activeTasks))
	for _, fn := range d.activeTasks {
		cancels = append(cancels, fn)
	}
	d.mu.Unlock()
	for _, fn := range cancels {
		fn()
	}
}

func (d *Daemon) activeTaskIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	ids := make([]string, 0, len(d.activeTasks))
	for id := range d.activeTasks {
		ids = append(ids, id)
	}
	return ids
}

func (d *Daemon) sendHeartbeat() {
	active := d.activeTaskIDs()
	status := protocol.WorkerOnline
	if len(active) > 0 {
		status = protocol.WorkerBusy
	}
	d.sendWS(protocol.EventWorkerHeartbeat, protocol.WorkerHeartbeatPayload{
		Status:        status,
		ActiveTaskIDs: active,
	})
}

func (d *Daemon) sendWS(eventType string, payload any) {
	env, err := protocol.NewWSEnvelope(eventType, payload)
	if err != nil {
		return
	}
	frame, err := json.Marshal(env)
	if err != nil {
		return
	}

	d.mu.Lock()
	ch := d.wsSend
	d.mu.Unlock()
	if ch == nil {
		return
	}

	select {
	case ch <- frame:
	default:
	}
}

type logBatcher struct {
	daemon *Daemon
	taskID string
	runID  string

	mu      sync.Mutex
	entries []protocol.TaskLogEntry
	stopCh  chan struct{}
	closed  bool
}

func (d *Daemon) newLogBatcher(taskID, runID string) *logBatcher {
	b := &logBatcher{
		daemon: d,
		taskID: taskID,
		runID:  runID,
		stopCh: make(chan struct{}),
	}
	go func() {
		ticker := time.NewTicker(defaultLogFlushInterval)
		defer ticker.Stop()
		for {
			select {
			case <-b.stopCh:
				return
			case <-ticker.C:
				b.Flush()
			}
		}
	}()
	return b
}

func (b *logBatcher) Add(stream, content string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.entries = append(b.entries, protocol.TaskLogEntry{
		Stream:  stream,
		Content: content,
	})
	shouldFlush := len(b.entries) >= defaultLogBatchSize
	b.mu.Unlock()

	if shouldFlush {
		b.Flush()
	}
}

func (b *logBatcher) Flush() {
	b.mu.Lock()
	if len(b.entries) == 0 {
		b.mu.Unlock()
		return
	}
	batch := b.entries
	b.entries = nil
	b.mu.Unlock()

	b.daemon.sendWS(protocol.EventTaskLogBatch, protocol.TaskLogBatchPayload{
		TaskID:  b.taskID,
		RunID:   b.runID,
		Entries: batch,
	})
}

func (b *logBatcher) Close() {
	b.mu.Lock()
	if !b.closed {
		b.closed = true
		close(b.stopCh)
	}
	b.mu.Unlock()
	b.Flush()
}
