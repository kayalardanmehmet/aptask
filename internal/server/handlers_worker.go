package server

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func (s *Server) handleWorkerClaimTask(w http.ResponseWriter, r *http.Request) {
	var req protocol.ClaimTaskRequest
	if err := decodeJSON(r, &req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	worker := currentWorker(r)
	resp, err := s.store.ClaimNextTask(r.Context(), worker.ID, req.ComponentIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to claim task")
		return
	}

	if resp.Claimed && resp.Task != nil {
		s.hub.SetWorkerStatus(worker.ID, protocol.WorkerBusy)
		s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: *resp.Task})
		if updatedWorker, err := s.store.GetWorkerByID(r.Context(), worker.ID); err == nil {
			s.hub.BroadcastWorkerStatus(updatedWorker)
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleWorkerUpdateTask(w http.ResponseWriter, r *http.Request) {
	var req protocol.WorkerTaskUpdateRequest
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Status != nil && !req.Status.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid task status")
		return
	}

	worker := currentWorker(r)
	task, prevStatus, aiComment, linkedAttachments, err := s.store.UpdateTaskByWorker(r.Context(), worker.ID, r.PathValue("id"), req)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "task is not claimed by this worker")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update task")
		return
	}

	s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: task})
	if aiComment != nil {
		s.hub.BroadcastClients(protocol.EventCommentCreated, protocol.CommentCreatedPayload{
			TaskID:  task.ID,
			Comment: *aiComment,
			Task:    task,
		})
	}
	for _, att := range linkedAttachments {
		s.hub.BroadcastClients(protocol.EventAttachmentCreated, protocol.AttachmentCreatedPayload{
			TaskID:     task.ID,
			Attachment: att,
		})
	}
	if task.Status != prevStatus {
		if task.Status == protocol.TaskStatusReady && prevStatus == protocol.TaskStatusInProgress {
			// Auto-requeued due to a queued follow-up comment posted during the run.
			s.notifyIfTaskEligible(r.Context(), task)
		} else {
			if task.Status == protocol.TaskStatusInReview || task.Status == protocol.TaskStatusDone {
				s.notifyUnblockedDependents(r.Context(), task.ID)
			}
			if s.push != nil {
				s.push.NotifyTaskStatus(task)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

func (s *Server) handleWorkerGetTask(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)
	task, comp, err := s.store.ResolveTaskForWorker(r.Context(), worker.ID, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "multiple tasks match that sequence number; specify the full task id (tsk_...)")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	writeJSON(w, http.StatusOK, protocol.WorkerTaskDetailResponse{
		Task:      task,
		Component: comp,
	})
}

func (s *Server) handleWorkerCleanupTasks(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)
	items, err := s.store.ListWorkerCleanupTasks(r.Context(), worker.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list cleanup tasks")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": items})
}

func (s *Server) handleListTaskLogs(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if _, err := s.store.GetTask(r.Context(), taskID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}

	var afterID int64
	if raw := r.URL.Query().Get("after_id"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v >= 0 {
			afterID = v
		}
	}
	limit := 500
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v > 0 {
			limit = v
		}
	}

	logs, err := s.store.ListTaskLogs(r.Context(), taskID, afterID, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list task logs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) handleCancelTask(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	task, err := s.store.StopInProgressTask(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "task is not currently in progress")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to cancel task")
		return
	}

	s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: task})
	if task.ClaimedByWorkerID != nil {
		s.hub.SendToWorker(*task.ClaimedByWorkerID, protocol.EventTaskCancel, protocol.TaskCancelPayload{
			TaskID: task.ID,
			Reason: "stopped by user",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}
