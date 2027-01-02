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
	defaultHeartbeatInterval     = 15 * time.Second
	defaultPollInterval          = 60 * time.Second
	defaultConfigReloadInterval  = 5 * time.Second
	defaultRepoConfigWarnAfter   = 5 * time.Second
	defaultRepoConfigLoadTimeout = 30 * time.Second
	defaultLogFlushInterval      = 250 * time.Millisecond
	defaultLogBatchSize          = 20
	wsSendQueueSize              = 128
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
	PreviousRunStartedAt   *time.Time
	WorktreePath           string
	BaseBranch             string
	BranchName             string
	Reused                 bool
	Log                    func(stream, content string)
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
	Config                config.GlobalConfig
	ConfigLoader          func() (config.GlobalConfig, error)
	ConfigReloadInterval  time.Duration
	RepoConfigLoader      func(repoPath string) (protocol.RepoBindingConfig, error)
	RepoConfigWarnAfter   time.Duration
	RepoConfigLoadTimeout time.Duration
	Client                *client.Client
	Worktrees             *worktree.Manager
	Executor              TaskExecutor
	HeartbeatInterval     time.Duration
	PollInterval          time.Duration
	MaxConcurrency        int
	Logger                *log.Logger
}

type Daemon struct {
	cfgMu                 sync.RWMutex
	cfg                   config.GlobalConfig
	configLoader          func() (config.GlobalConfig, error)
	configReloadInterval  time.Duration
	repoConfigLoader      func(repoPath string) (protocol.RepoBindingConfig, error)
	repoConfigWarnAfter   time.Duration
	repoConfigLoadTimeout time.Duration
	client                *client.Client
	worktrees             *worktree.Manager
	executor              TaskExecutor
	heartbeatInterval     time.Duration
	pollInterval          time.Duration
	logger                *log.Logger
	hostname              string

	claimCh chan struct{}
	wg      sync.WaitGroup

	mu             sync.Mutex
	maxConcurrency int
	inFlightSlots  int
	activeTasks    map[string]context.CancelFunc
	wsSend         chan []byte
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
	reloadInt := opts.ConfigReloadInterval
	if reloadInt <= 0 {
		reloadInt = defaultConfigReloadInterval
	}
	repoWarn := opts.RepoConfigWarnAfter
	if repoWarn <= 0 {
		repoWarn = defaultRepoConfigWarnAfter
	}
	repoTimeout := opts.RepoConfigLoadTimeout
	if repoTimeout <= 0 {
		repoTimeout = defaultRepoConfigLoadTimeout
	}
	repoLoader := opts.RepoConfigLoader
	if repoLoader == nil {
		repoLoader = config.LoadRepoConfig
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
		cfg:                   opts.Config,
		configLoader:          opts.ConfigLoader,
		configReloadInterval:  reloadInt,
		repoConfigLoader:      repoLoader,
		repoConfigWarnAfter:   repoWarn,
		repoConfigLoadTimeout: repoTimeout,
		client:                opts.Client,
		worktrees:             wt,
		executor:              exec,
		heartbeatInterval:     hb,
		pollInterval:          poll,
		maxConcurrency:        maxConc,
		logger:                logger,
		hostname:              hostname,
		claimCh:               make(chan struct{}, 1),
		activeTasks:           make(map[string]context.CancelFunc),
	}
}

// ReloadConfig reloads local repository bindings from ConfigLoader (if configured).
// When bindings change, it updates in-memory state, announces the new component IDs to the server
// over WebSocket, and triggers an immediate claim check without interrupting running tasks.
func (d *Daemon) ReloadConfig() bool {
	return d.reloadConfig(true, true)
}

func (d *Daemon) reloadConfig(notifyWS, triggerClaim bool) bool {
	if d.configLoader == nil {
		return false
	}
	fresh, err := d.configLoader()
	if err != nil {
		d.logger.Printf("warning: failed to reload local config: %v", err)
		return false
	}

	d.cfgMu.Lock()
	changed := !repoBindingsEqual(d.cfg.Repos, fresh.Repos)
	if changed {
		d.cfg.Repos = append([]config.LocalRepoBinding(nil), fresh.Repos...)
	}
	if fresh.WorktreesDir != "" && d.cfg.WorktreesDir != fresh.WorktreesDir {
		d.cfg.WorktreesDir = fresh.WorktreesDir
	}
	repoCount := len(d.cfg.Repos)
	compIDs := d.cfg.ComponentIDs()
	d.cfgMu.Unlock()

	if !changed {
		return false
	}

	d.logger.Printf("reloaded local config — %d local repo binding(s)", repoCount)
	if notifyWS {
		d.sendWS(protocol.EventWorkerHello, protocol.WorkerHelloPayload{
			Hostname:      d.hostname,
			Version:       protocol.Version,
			ComponentIDs:  compIDs,
			ActiveTaskIDs: d.activeTaskIDs(),
		})
	}
	if triggerClaim {
		d.triggerClaim()
	}
	return true
}

func repoBindingsEqual(a, b []config.LocalRepoBinding) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ComponentID != b[i].ComponentID ||
			a[i].LocalPath != b[i].LocalPath ||
			a[i].ComponentSlug != b[i].ComponentSlug {
			return false
		}
	}
	return true
}

func (d *Daemon) componentIDs() []string {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return d.cfg.ComponentIDs()
}

func (d *Daemon) findRepoByComponentID(componentID string) (config.LocalRepoBinding, bool) {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return d.cfg.FindRepoByComponentID(componentID)
}

func (d *Daemon) workerToken() string {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return d.cfg.WorkerToken
}

func (d *Daemon) repoCount() int {
	d.cfgMu.RLock()
	defer d.cfgMu.RUnlock()
	return len(d.cfg.Repos)
}

// Run executes the worker daemon until ctx is cancelled.
func (d *Daemon) Run(ctx context.Context) error {
	// Sync worker metadata (e.g. max_concurrency) if reachable.
	if whoami, err := d.client.WhoAmI(ctx); err == nil {
		if whoami.Worker.MaxConcurrency > 0 {
			d.setMaxConcurrency(whoami.Worker.MaxConcurrency)
		}
		d.logger.Printf("worker %q (%s) initialized — %d local repo binding(s), concurrency=%d",
			whoami.Worker.Name, whoami.Worker.ID, d.repoCount(), d.getMaxConcurrency())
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
			"Authorization": []string{"Bearer " + d.workerToken()},
		},
	})
	dialCancel()
	if err != nil {
		return err
	}
	conn.SetReadLimit(1 << 20)

	sessCtx, sessCancel := context.WithCancel(ctx)
	sendCh := make(chan []byte, wsSendQueueSize)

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

	// Refresh local repo bindings before announcing components in worker.hello.
	d.reloadConfig(false, false)

	// Write worker.hello synchronously before starting outbound writer or triggering ClaimTask
	// so server-side reconnect reconciliation sees worker.hello before any fresh HTTP claim.
	helloEnv, err := protocol.NewWSEnvelope(protocol.EventWorkerHello, protocol.WorkerHelloPayload{
		Hostname:      d.hostname,
		Version:       protocol.Version,
		ComponentIDs:  d.componentIDs(),
		ActiveTaskIDs: d.activeTaskIDs(),
	})
	if err != nil {
		return err
	}
	helloFrame, err := json.Marshal(helloEnv)
	if err != nil {
		return err
	}
	helloCtx, helloCancel := context.WithTimeout(sessCtx, 10*time.Second)
	err = conn.Write(helloCtx, websocket.MessageText, helloFrame)
	helloCancel()
	if err != nil {
		return err
	}

	d.mu.Lock()
	d.wsSend = sendCh
	d.mu.Unlock()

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

	// Trigger immediate claim, concurrency sync & cleanup sync on every connect/reconnect.
	d.triggerClaim()
	go d.syncWorkerConfig(sessCtx)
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

	case protocol.EventWorkerConfig:
		var p protocol.WorkerConfigPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil || p.MaxConcurrency < 1 {
			return
		}
		if d.setMaxConcurrency(p.MaxConcurrency) {
			d.logger.Printf("updated max_concurrency to %d", p.MaxConcurrency)
			d.triggerClaim()
		}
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

	var reloadTicker *time.Ticker
	var reloadCh <-chan time.Time
	if d.configLoader != nil && d.configReloadInterval > 0 {
		reloadTicker = time.NewTicker(d.configReloadInterval)
		reloadCh = reloadTicker.C
		defer reloadTicker.Stop()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case <-d.claimCh:
			d.tryClaimAvailable(ctx)
		case <-ticker.C:
			d.tryClaimAvailable(ctx)
		case <-reloadCh:
			d.ReloadConfig()
		}
	}
}

func (d *Daemon) tryClaimAvailable(ctx context.Context) {
	// Pick up any newly bound local repos (e.g. from `aptask init`) before claiming.
	d.reloadConfig(true, false)

	compIDs := d.componentIDs()
	if len(compIDs) == 0 {
		return
	}

	for {
		// Only claim if a concurrency slot is immediately free.
		if !d.tryAcquireSlot() {
			return
		}

		resp, err := d.client.ClaimTask(ctx, compIDs)
		if err != nil {
			d.releaseSlot()
			if ctx.Err() == nil {
				d.logger.Printf("claim check failed: %v", err)
			}
			return
		}
		if !resp.Claimed || resp.Task == nil || resp.Component == nil || resp.Run == nil {
			d.releaseSlot()
			return
		}

		// Register the active task synchronously before spawning the executor goroutine so
		// worker.hello / heartbeat / cancel signals never miss an in-flight claimed task.
		taskCtx, taskCancel := context.WithCancel(ctx)
		d.registerActiveTask(resp.Task.ID, taskCancel)

		d.wg.Add(1)
		go func(claimed protocol.ClaimTaskResponse, tCtx context.Context, tCancel context.CancelFunc) {
			defer d.wg.Done()
			defer func() {
				tCancel()
				d.unregisterActiveTask(claimed.Task.ID)
				d.releaseSlot()
				d.sendHeartbeat()
				d.triggerClaim()
			}()
			d.executeClaimedTask(tCtx, claimed)
		}(resp, taskCtx, taskCancel)
	}
}

func (d *Daemon) tryAcquireSlot() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.inFlightSlots >= d.maxConcurrency {
		return false
	}
	d.inFlightSlots++
	return true
}

func (d *Daemon) releaseSlot() {
	d.mu.Lock()
	if d.inFlightSlots > 0 {
		d.inFlightSlots--
	}
	d.mu.Unlock()
}

func (d *Daemon) getMaxConcurrency() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.maxConcurrency
}

func (d *Daemon) setMaxConcurrency(n int) bool {
	if n < 1 {
		n = 1
	}
	d.mu.Lock()
	changed := d.maxConcurrency != n
	d.maxConcurrency = n
	d.mu.Unlock()
	return changed
}

func (d *Daemon) syncWorkerConfig(ctx context.Context) {
	syncCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	whoami, err := d.client.WhoAmI(syncCtx)
	if err != nil || whoami.Worker.MaxConcurrency < 1 {
		return
	}
	if d.setMaxConcurrency(whoami.Worker.MaxConcurrency) {
		d.logger.Printf("synced max_concurrency to %d from server", whoami.Worker.MaxConcurrency)
		d.triggerClaim()
	}
}

func (d *Daemon) executeClaimedTask(taskCtx context.Context, claimed protocol.ClaimTaskResponse) {
	task := *claimed.Task
	comp := *claimed.Component
	run := *claimed.Run

	// Immediately mark worker busy and open log streaming before touching local disk so
	// remote Live Logs and `Stop run` work even if local repo access stalls (e.g. macOS TCC).
	d.sendHeartbeat()
	batcher := d.newLogBatcher(task.ID, run.ID)
	defer batcher.Close()

	d.logger.Printf("claimed task %s (#%d: %s) [run=%s, component=%s]", task.ID, task.SeqNum, task.Title, run.ID, task.ComponentID)

	binding, ok := d.findRepoByComponentID(task.ComponentID)
	if !ok {
		d.reloadConfig(false, false)
		binding, ok = d.findRepoByComponentID(task.ComponentID)
	}
	if !ok {
		msg := fmt.Sprintf("component %s is not configured on this workstation", task.ComponentID)
		d.logger.Printf("task %s references unbound local component %s", task.ID, task.ComponentID)
		batcher.Add("stderr", msg)
		batcher.Flush()
		d.failTask(context.Background(), task.ID, run.ID, msg)
		return
	}

	batcher.Add("system", fmt.Sprintf("Task claimed by worker; preparing local repository (%s)...", binding.LocalPath))

	repoCfg, err := d.loadRepoConfigWithTimeout(taskCtx, binding.LocalPath, batcher)
	if err != nil {
		if errors.Is(taskCtx.Err(), context.Canceled) {
			d.logger.Printf("task %s cancelled while loading repo config", task.ID)
			batcher.Add("system", "Task cancelled while loading local repository config.")
			batcher.Flush()
			return
		}
		d.logger.Printf("failed to load %s in %s: %v", config.RepoConfigFileName, binding.LocalPath, err)
		batcher.Add("stderr", fmt.Sprintf("Failed to load %s: %v", config.RepoConfigFileName, err))
		batcher.Flush()
		d.failTask(context.Background(), task.ID, run.ID, fmt.Sprintf("failed to read %s: %v", config.RepoConfigFileName, err))
		return
	}

	timeout := time.Duration(repoCfg.TimeoutMinutes) * time.Minute
	if timeout <= 0 {
		timeout = time.Duration(config.DefaultTimeoutMinutes) * time.Minute
	}
	runCtx, runCancel := context.WithTimeout(taskCtx, timeout)
	defer runCancel()

	slug := binding.ComponentSlug
	if slug == "" {
		slug = comp.Slug
	}
	defaultBranch := strings.TrimSpace(comp.DefaultBranch)
	if defaultBranch == "" {
		defaultBranch = config.DefaultBaseBranch
	}
	baseBranch := strings.TrimSpace(claimed.BaseBranch)
	if baseBranch == "" {
		baseBranch = strings.TrimSpace(task.BaseBranch)
	}
	if baseBranch == "" {
		baseBranch = defaultBranch
	}

	wtRes, err := d.worktrees.EnsureWorktree(runCtx, worktree.EnsureOptions{
		RepoPath:           binding.LocalPath,
		ComponentSlug:      slug,
		TaskID:             task.ID,
		TaskSeq:            task.SeqNum,
		TaskTitle:          task.Title,
		ExistingBranch:     task.BranchName,
		BaseBranch:         baseBranch,
		FallbackBaseBranch: defaultBranch,
		CopyFiles:          repoCfg.CopyFiles,
		SetupCommand:       repoCfg.SetupCommand,
		LogFn:              batcher.Add,
	})
	if err != nil {
		batcher.Add("stderr", fmt.Sprintf("Worktree setup failed: %v", err))
		batcher.Flush()
		if errors.Is(runCtx.Err(), context.Canceled) {
			d.logger.Printf("task %s cancelled during worktree setup", task.ID)
			return
		}
		d.logger.Printf("task %s worktree setup failed: %v", task.ID, err)
		d.failTask(context.Background(), task.ID, run.ID, fmt.Sprintf("worktree setup failed: %v", err))
		return
	}

	// Persist provisioned branch name on the server.
	if wtRes.BranchName != "" && wtRes.BranchName != task.BranchName {
		branch := wtRes.BranchName
		if updated, err := d.client.UpdateTask(runCtx, task.ID, protocol.WorkerTaskUpdateRequest{
			RunID:      run.ID,
			BranchName: &branch,
		}); err == nil {
			task = updated
		} else {
			d.logger.Printf("warning: failed to update branch_name for task %s: %v", task.ID, err)
		}
	}

	execErr := d.executor.Execute(runCtx, ExecutionContext{
		Task:                   task,
		Component:              comp,
		Run:                    run,
		Comments:               claimed.Comments,
		Attachments:            claimed.Attachments,
		RepoBinding:            binding,
		RepoConfig:             repoCfg,
		EffectiveModelTier:     claimed.EffectiveModelTier,
		Model:                  claimed.Model,
		Effort:                 claimed.Effort,
		PreviousRunInterrupted: claimed.PreviousRunInterrupted,
		PreviousRunStartedAt:   claimed.PreviousRunStartedAt,
		WorktreePath:           wtRes.WorktreePath,
		BaseBranch:             baseBranch,
		BranchName:             wtRes.BranchName,
		Reused:                 wtRes.Reused,
		Log:                    batcher.Add,
	})
	batcher.Flush()

	if execErr != nil {
		if errors.Is(runCtx.Err(), context.Canceled) {
			d.logger.Printf("task %s cancelled", task.ID)
			return
		}
		var alreadyReported *AlreadyReportedError
		if !errors.As(execErr, &alreadyReported) {
			d.logger.Printf("task %s execution failed: %v", task.ID, execErr)
			d.failTask(context.Background(), task.ID, run.ID, execErr.Error())
		} else {
			d.logger.Printf("task %s ended with reported error: %v", task.ID, execErr)
		}
		return
	}
	d.logger.Printf("task %s run %s completed", task.ID, run.ID)
}

func (d *Daemon) loadRepoConfigWithTimeout(ctx context.Context, repoPath string, batcher *logBatcher) (protocol.RepoBindingConfig, error) {
	type loadResult struct {
		cfg protocol.RepoBindingConfig
		err error
	}
	resCh := make(chan loadResult, 1)
	go func() {
		cfg, err := d.repoConfigLoader(repoPath)
		resCh <- loadResult{cfg: cfg, err: err}
	}()

	tccFolder := config.MacOSTCCProtectedFolder(repoPath)

	warnAfter := d.repoConfigWarnAfter
	if warnAfter <= 0 {
		warnAfter = defaultRepoConfigWarnAfter
	}
	timeout := d.repoConfigLoadTimeout
	if timeout <= 0 {
		timeout = defaultRepoConfigLoadTimeout
	}

	warnTimer := time.NewTimer(warnAfter)
	defer warnTimer.Stop()
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()

	warned := false
	for {
		select {
		case res := <-resCh:
			return res.cfg, res.err
		case <-ctx.Done():
			return protocol.RepoBindingConfig{}, ctx.Err()
		case <-warnTimer.C:
			if !warned {
				warned = true
				var msg string
				if tccFolder != "" {
					msg = fmt.Sprintf(
						"Still waiting to read %s in %s — macOS may be blocking background daemon access to ~/%s with a Privacy & Security permission prompt. Approve the prompt on the Mac (or grant Full Disk Access / move repos out of ~/%s).",
						config.RepoConfigFileName, repoPath, tccFolder, tccFolder,
					)
				} else {
					msg = fmt.Sprintf("Still waiting to read %s in %s (filesystem access is unusually slow or blocked)...", config.RepoConfigFileName, repoPath)
				}
				d.logger.Printf("warning: %s", msg)
				if batcher != nil {
					batcher.Add("stderr", msg)
					batcher.Flush()
				}
			}
		case <-timeoutTimer.C:
			if tccFolder != "" {
				return protocol.RepoBindingConfig{}, fmt.Errorf(
					"timed out after %s reading %s in %s (likely blocked by macOS ~/%s Privacy & Security prompt for background launchd service; approve access on the Mac or move the repo outside ~/%s)",
					timeout.Round(time.Second), config.RepoConfigFileName, repoPath, tccFolder, tccFolder,
				)
			}
			return protocol.RepoBindingConfig{}, fmt.Errorf(
				"timed out after %s reading %s in %s",
				timeout.Round(time.Second), config.RepoConfigFileName, repoPath,
			)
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

	binding, ok := d.findRepoByComponentID(p.ComponentID)
	if !ok {
		d.reloadConfig(false, false)
		binding, ok = d.findRepoByComponentID(p.ComponentID)
	}
	if ok {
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
