package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func (s *Server) handleWorkerWS(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // CLI worker authenticates via Bearer token, not cookies
	})
	if err != nil {
		log.Printf("worker ws accept error (%s): %v", worker.ID, err)
		return
	}
	conn.SetReadLimit(1 << 20) // 1 MiB max frame

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	compIDs := make([]string, 0, len(worker.Bindings))
	for _, b := range worker.Bindings {
		compIDs = append(compIDs, b.ComponentID)
	}

	wc := s.hub.RegisterWorker(worker.ID, compIDs, conn, cancel)

	if err := s.store.UpdateWorkerPresence(connCtx, worker.ID, "", protocol.WorkerOnline); err == nil {
		if updated, err := s.store.GetWorkerByID(connCtx, worker.ID); err == nil {
			s.hub.BroadcastWorkerStatus(updated)
		}
	}

	go writePump(connCtx, conn, wc.send, cancel)

	defer func() {
		cancel()
		_ = conn.Close(websocket.StatusNormalClosure, "")
		if s.hub.UnregisterWorker(wc) {
			bgCtx, bgCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer bgCancel()
			if err := s.store.UpdateWorkerPresence(bgCtx, worker.ID, "", protocol.WorkerOffline); err == nil {
				if updated, err := s.store.GetWorkerByID(bgCtx, worker.ID); err == nil {
					s.hub.BroadcastWorkerStatus(updated)
				}
			}
		}
	}()

	for {
		_, data, err := conn.Read(connCtx)
		if err != nil {
			return
		}

		var env protocol.WSEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}

		s.handleWorkerWSMessage(connCtx, worker.ID, wc, env)
	}
}

func (s *Server) handleWorkerWSMessage(ctx context.Context, workerID string, wc *workerConn, env protocol.WSEnvelope) {
	switch env.Type {
	case protocol.EventWorkerHello:
		var p protocol.WorkerHelloPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return
		}
		if len(p.ComponentIDs) > 0 {
			s.hub.MergeWorkerComponents(workerID, p.ComponentIDs)
		}
		status := protocol.WorkerOnline
		if len(p.ActiveTaskIDs) > 0 {
			status = protocol.WorkerBusy
		}
		s.hub.TouchWorker(wc, status)
		if err := s.store.UpdateWorkerPresence(ctx, workerID, p.Hostname, status); err == nil {
			if updated, err := s.store.GetWorkerByID(ctx, workerID); err == nil {
				s.hub.BroadcastWorkerStatus(updated)
			}
		}
		if res, err := s.store.ReconcileWorkerActiveTasks(ctx, workerID, p.ActiveTaskIDs, store.DefaultMaxConsecutiveInterrupts); err != nil {
			log.Printf("worker %s reconnect reconciliation failed: %v", workerID, err)
		} else {
			s.hub.BroadcastReconcileResult(res)
		}

	case protocol.EventWorkerHeartbeat:
		var p protocol.WorkerHeartbeatPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return
		}
		status := p.Status
		if len(p.ActiveTaskIDs) > 0 {
			status = protocol.WorkerBusy
		} else if status == "" {
			status = protocol.WorkerOnline
		}
		changed := s.hub.TouchWorker(wc, status)
		if err := s.store.UpdateWorkerPresence(ctx, workerID, "", status); err == nil && changed {
			if updated, err := s.store.GetWorkerByID(ctx, workerID); err == nil {
				s.hub.BroadcastWorkerStatus(updated)
			}
		}

	case protocol.EventTaskLogBatch:
		s.hub.TouchWorker(wc, "")
		var p protocol.TaskLogBatchPayload
		if err := json.Unmarshal(env.Payload, &p); err != nil {
			return
		}
		if p.TaskID == "" || p.RunID == "" || len(p.Entries) == 0 {
			return
		}
		logs, err := s.store.AppendTaskLogs(ctx, p.RunID, p.TaskID, p.Entries)
		if err != nil {
			log.Printf("failed to append task logs (task=%s run=%s): %v", p.TaskID, p.RunID, err)
			return
		}
		if len(logs) > 0 {
			s.hub.BroadcastClients(protocol.EventTaskLogAppended, protocol.TaskLogAppendedPayload{
				TaskID: p.TaskID,
				RunID:  p.RunID,
				Logs:   logs,
			})
		}
	}
}

func (s *Server) handleClientWS(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Same-origin is always allowed; additionally allow local Vite dev server origins.
		OriginPatterns: []string{"localhost:*", "127.0.0.1:*"},
	})
	if err != nil {
		log.Printf("client ws accept error (%s): %v", user.ID, err)
		return
	}
	conn.SetReadLimit(64 << 10) // 64 KiB

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	cc := s.hub.RegisterClient(user.ID, conn, cancel)
	defer func() {
		cancel()
		s.hub.UnregisterClient(cc)
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	go writePump(connCtx, conn, cc.send, cancel)

	for {
		if _, _, err := conn.Read(connCtx); err != nil {
			return
		}
	}
}
