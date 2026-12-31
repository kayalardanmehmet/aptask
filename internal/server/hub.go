package server

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/coder/websocket"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

const (
	defaultHeartbeatTimeout       = 60 * time.Second
	defaultWatchdogInterval       = 15 * time.Second
	defaultOfflineTaskGracePeriod = 5 * time.Minute
	wsWriteTimeout                = 10 * time.Second
	wsPingInterval                = 25 * time.Second
	wsSendBufferSize              = 64
)

type workerConn struct {
	workerID   string
	conn       *websocket.Conn
	send       chan []byte
	components map[string]struct{}
	status     protocol.WorkerStatus
	lastSeen   time.Time
	cancel     context.CancelFunc
}

type clientConn struct {
	userID string
	conn   *websocket.Conn
	send   chan []byte
	cancel context.CancelFunc
}

// Hub coordinates live WebSocket connections for CLI workers and Web PWA clients.
type Hub struct {
	store                  *store.Store
	heartbeatTimeout       time.Duration
	watchdogInterval       time.Duration
	offlineTaskGracePeriod time.Duration
	onTaskFailed           func(protocol.Task)

	mu      sync.RWMutex
	workers map[string]*workerConn
	clients map[*clientConn]struct{}

	stopOnce sync.Once
	stopCh   chan struct{}
}

func NewHub(st *store.Store) *Hub {
	return &Hub{
		store:                  st,
		heartbeatTimeout:       defaultHeartbeatTimeout,
		watchdogInterval:       defaultWatchdogInterval,
		offlineTaskGracePeriod: defaultOfflineTaskGracePeriod,
		workers:                make(map[string]*workerConn),
		clients:                make(map[*clientConn]struct{}),
		stopCh:                 make(chan struct{}),
	}
}

// SetOfflineTaskGracePeriod configures how long an offline worker's in_progress task waits before watchdog recovery.
func (h *Hub) SetOfflineTaskGracePeriod(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if d > 0 {
		h.offlineTaskGracePeriod = d
	}
}

// SetTaskFailedCallback registers a hook invoked when watchdog/reconciliation marks a task failed (e.g. Web Push).
func (h *Hub) SetTaskFailedCallback(fn func(protocol.Task)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.onTaskFailed = fn
}

// SetTimeouts configures heartbeat and watchdog intervals (primarily for tests).
func (h *Hub) SetTimeouts(heartbeatTimeout, watchdogInterval time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if heartbeatTimeout > 0 {
		h.heartbeatTimeout = heartbeatTimeout
	}
	if watchdogInterval > 0 {
		h.watchdogInterval = watchdogInterval
	}
}

// StartWatchdog periodically evicts unresponsive workers and marks stale DB workers offline.
func (h *Hub) StartWatchdog(ctx context.Context) {
	h.mu.RLock()
	interval := h.watchdogInterval
	h.mu.RUnlock()

	ticker := time.NewTicker(interval)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-h.stopCh:
				return
			case <-ticker.C:
				h.checkStaleWorkers(ctx)
			}
		}
	}()
}

func (h *Hub) checkStaleWorkers(ctx context.Context) {
	h.mu.RLock()
	timeout := h.heartbeatTimeout
	cutoff := time.Now().UTC().Add(-timeout)
	var expired []*workerConn
	for _, wc := range h.workers {
		if wc.lastSeen.Before(cutoff) {
			expired = append(expired, wc)
		}
	}
	h.mu.RUnlock()

	for _, wc := range expired {
		log.Printf("worker %s heartbeat timed out; closing connection", wc.workerID)
		wc.cancel()
		_ = wc.conn.Close(websocket.StatusGoingAway, "heartbeat timeout")
	}

	if h.store == nil {
		return
	}
	staleWorkers, err := h.store.MarkStaleWorkersOffline(ctx, cutoff)
	if err != nil {
		log.Printf("watchdog stale worker check failed: %v", err)
		return
	}
	for _, w := range staleWorkers {
		h.BroadcastWorkerStatus(w)
	}

	h.mu.RLock()
	grace := h.offlineTaskGracePeriod
	h.mu.RUnlock()
	if res, err := h.store.ReconcileOfflineWorkerTasks(ctx, time.Now().UTC().Add(-grace), store.DefaultMaxConsecutiveInterrupts); err != nil {
		log.Printf("watchdog offline task reconciliation failed: %v", err)
	} else {
		h.BroadcastReconcileResult(res)
	}
}

// BroadcastReconcileResult notifies web clients, eligible workers, and push hooks for reconciled tasks.
func (h *Hub) BroadcastReconcileResult(res store.ReconcileResult) {
	for _, t := range res.Requeued {
		log.Printf("reconcile: re-queued interrupted task %s (#%d) for recovery", t.ID, t.SeqNum)
		h.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: t})
		h.NotifyTaskAvailable(t)
	}
	h.mu.RLock()
	failHook := h.onTaskFailed
	h.mu.RUnlock()
	for _, t := range res.Failed {
		log.Printf("reconcile: marked repeatedly interrupted task %s (#%d) as failed", t.ID, t.SeqNum)
		h.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: t})
		if failHook != nil {
			failHook(t)
		}
	}
}

// Shutdown closes all active WebSocket connections cleanly.
func (h *Hub) Shutdown() {
	h.stopOnce.Do(func() {
		close(h.stopCh)
	})

	h.mu.Lock()
	workers := make([]*workerConn, 0, len(h.workers))
	for _, wc := range h.workers {
		workers = append(workers, wc)
	}
	clients := make([]*clientConn, 0, len(h.clients))
	for cc := range h.clients {
		clients = append(clients, cc)
	}
	h.workers = make(map[string]*workerConn)
	h.clients = make(map[*clientConn]struct{})
	h.mu.Unlock()

	for _, wc := range workers {
		wc.cancel()
		_ = wc.conn.Close(websocket.StatusGoingAway, "server shutting down")
	}
	for _, cc := range clients {
		cc.cancel()
		_ = cc.conn.Close(websocket.StatusGoingAway, "server shutting down")
	}
}

func (h *Hub) RegisterWorker(workerID string, componentIDs []string, conn *websocket.Conn, cancel context.CancelFunc) *workerConn {
	comps := make(map[string]struct{}, len(componentIDs))
	for _, id := range componentIDs {
		if id != "" {
			comps[id] = struct{}{}
		}
	}
	wc := &workerConn{
		workerID:   workerID,
		conn:       conn,
		send:       make(chan []byte, wsSendBufferSize),
		components: comps,
		status:     protocol.WorkerOnline,
		lastSeen:   time.Now().UTC(),
		cancel:     cancel,
	}

	h.mu.Lock()
	prev := h.workers[workerID]
	h.workers[workerID] = wc
	h.mu.Unlock()

	if prev != nil {
		prev.cancel()
		_ = prev.conn.Close(websocket.StatusNormalClosure, "replaced by new connection")
	}
	return wc
}

// UnregisterWorker removes wc only if it is still the active connection for that workerID.
// Returns true if this worker now has no active connection.
func (h *Hub) UnregisterWorker(wc *workerConn) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur, ok := h.workers[wc.workerID]; ok && cur == wc {
		delete(h.workers, wc.workerID)
		return true
	}
	return false
}

func (h *Hub) TouchWorker(wc *workerConn, status protocol.WorkerStatus) (statusChanged bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	wc.lastSeen = time.Now().UTC()
	if status != "" && wc.status != status {
		wc.status = status
		return true
	}
	return false
}

func (h *Hub) SetWorkerStatus(workerID string, status protocol.WorkerStatus) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if wc, ok := h.workers[workerID]; ok {
		wc.status = status
		wc.lastSeen = time.Now().UTC()
	}
}

func (h *Hub) MergeWorkerComponents(workerID string, componentIDs []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	wc, ok := h.workers[workerID]
	if !ok {
		return
	}
	for _, cid := range componentIDs {
		if cid != "" {
			wc.components[cid] = struct{}{}
		}
	}
}

func (h *Hub) AddWorkerComponent(workerID, componentID string) {
	if componentID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if wc, ok := h.workers[workerID]; ok {
		wc.components[componentID] = struct{}{}
	}
}

func (h *Hub) IsWorkerConnected(workerID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.workers[workerID]
	return ok
}

func (h *Hub) RegisterClient(userID string, conn *websocket.Conn, cancel context.CancelFunc) *clientConn {
	cc := &clientConn{
		userID: userID,
		conn:   conn,
		send:   make(chan []byte, wsSendBufferSize),
		cancel: cancel,
	}
	h.mu.Lock()
	h.clients[cc] = struct{}{}
	h.mu.Unlock()
	return cc
}

func (h *Hub) UnregisterClient(cc *clientConn) {
	h.mu.Lock()
	delete(h.clients, cc)
	h.mu.Unlock()
}

func encodeFrame(eventType string, payload any) ([]byte, error) {
	env, err := protocol.NewWSEnvelope(eventType, payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(env)
}

func (h *Hub) BroadcastClients(eventType string, payload any) {
	frame, err := encodeFrame(eventType, payload)
	if err != nil {
		log.Printf("hub: failed to encode %s: %v", eventType, err)
		return
	}

	h.mu.RLock()
	clients := make([]*clientConn, 0, len(h.clients))
	for cc := range h.clients {
		clients = append(clients, cc)
	}
	h.mu.RUnlock()

	for _, cc := range clients {
		select {
		case cc.send <- frame:
		default:
			// Slow consumer; disconnect so client reconnects cleanly.
			cc.cancel()
		}
	}
}

func (h *Hub) BroadcastWorkerStatus(w protocol.Worker) {
	h.BroadcastClients(protocol.EventWorkerStatus, protocol.WorkerStatusPayload{
		WorkerID:   w.ID,
		Name:       w.Name,
		Hostname:   w.Hostname,
		Status:     w.Status,
		LastSeenAt: w.LastSeenAt,
	})
}

func (h *Hub) SendToWorker(workerID string, eventType string, payload any) bool {
	frame, err := encodeFrame(eventType, payload)
	if err != nil {
		log.Printf("hub: failed to encode %s for worker %s: %v", eventType, workerID, err)
		return false
	}

	h.mu.RLock()
	wc, ok := h.workers[workerID]
	h.mu.RUnlock()
	if !ok {
		return false
	}

	select {
	case wc.send <- frame:
		return true
	default:
		wc.cancel()
		return false
	}
}

// NotifyTaskAvailable pushes a task.available event to eligible connected workers.
func (h *Hub) NotifyTaskAvailable(task protocol.Task) int {
	frame, err := encodeFrame(protocol.EventTaskAvailable, protocol.TaskAvailablePayload{
		TaskID:           task.ID,
		ProjectID:        task.ProjectID,
		ComponentID:      task.ComponentID,
		AssignedWorkerID: task.AssignedWorkerID,
	})
	if err != nil {
		log.Printf("hub: failed to encode task.available: %v", err)
		return 0
	}

	h.mu.RLock()
	var targets []*workerConn
	for _, wc := range h.workers {
		if _, bound := wc.components[task.ComponentID]; !bound {
			continue
		}
		if task.AssignedWorkerID != nil && *task.AssignedWorkerID != wc.workerID {
			continue
		}
		// Resume affinity: preserve worktree & AI session ownership unless reassigned.
		if task.AssignedWorkerID == nil && task.ClaimedByWorkerID != nil && task.AISessionID != "" && *task.ClaimedByWorkerID != wc.workerID {
			continue
		}
		targets = append(targets, wc)
	}
	h.mu.RUnlock()

	sent := 0
	for _, wc := range targets {
		select {
		case wc.send <- frame:
			sent++
		default:
			wc.cancel()
		}
	}
	return sent
}

func writePump(ctx context.Context, conn *websocket.Conn, send <-chan []byte, cancel context.CancelFunc) {
	ticker := time.NewTicker(wsPingInterval)
	defer func() {
		ticker.Stop()
		cancel()
	}()

	for {
		select {
		case <-ctx.Done():
			return
		case msg, ok := <-send:
			if !ok {
				return
			}
			wCtx, wCancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Write(wCtx, websocket.MessageText, msg)
			wCancel()
			if err != nil {
				return
			}
		case <-ticker.C:
			pCtx, pCancel := context.WithTimeout(ctx, wsWriteTimeout)
			err := conn.Ping(pCtx)
			pCancel()
			if err != nil {
				return
			}
		}
	}
}
