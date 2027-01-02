package server

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func (s *Server) notifyIfTaskEligible(ctx context.Context, task protocol.Task) {
	if task.Status != protocol.TaskStatusReady {
		return
	}
	ok, err := s.store.IsTaskDependencySatisfied(ctx, task)
	if err == nil && ok {
		s.hub.NotifyTaskAvailable(task)
	}
}

func (s *Server) notifyUnblockedDependents(ctx context.Context, parentTaskID string) {
	deps, err := s.store.ListUnblockedReadyDependents(ctx, parentTaskID)
	if err != nil {
		return
	}
	for _, dep := range deps {
		s.hub.NotifyTaskAvailable(dep)
	}
}

func (s *Server) handleListTasks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	tasks, err := s.store.ListTasks(r.Context(), store.TaskFilter{
		ProjectID:        strings.TrimSpace(q.Get("project_id")),
		ComponentID:      strings.TrimSpace(q.Get("component_id")),
		Status:           strings.TrimSpace(q.Get("status")),
		AssignedWorkerID: strings.TrimSpace(q.Get("assigned_worker_id")),
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list tasks")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

func (s *Server) handleCreateTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProjectID        string                  `json:"project_id"`
		ComponentID      string                  `json:"component_id"`
		Title            string                  `json:"title"`
		Description      string                  `json:"description"`
		Status           protocol.TaskStatus     `json:"status"`
		Priority         protocol.TaskPriority   `json:"priority"`
		ModelTier        protocol.ModelTier      `json:"model_tier"`
		DependsOnTaskID  *string                 `json:"depends_on_task_id"`
		DependencyMode   protocol.DependencyMode `json:"dependency_mode"`
		AssignedWorkerID *string                 `json:"assigned_worker_id"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.ProjectID) == "" || strings.TrimSpace(req.ComponentID) == "" || strings.TrimSpace(req.Title) == "" {
		writeError(w, http.StatusBadRequest, "project_id, component_id, and title are required")
		return
	}
	if req.Status == "" {
		req.Status = protocol.TaskStatusBacklog
	}
	if req.Status != protocol.TaskStatusBacklog && req.Status != protocol.TaskStatusReady {
		writeError(w, http.StatusBadRequest, "initial task status must be 'backlog' or 'ready'")
		return
	}
	if req.Priority == "" {
		req.Priority = protocol.PriorityNormal
	}
	if !req.Priority.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid priority")
		return
	}
	if req.ModelTier == "" {
		req.ModelTier = protocol.ModelTierDefault
	}
	if !req.ModelTier.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid model_tier")
		return
	}
	if req.DependencyMode == "" {
		req.DependencyMode = protocol.DependencyModeWaitMerge
	}
	if !req.DependencyMode.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid dependency_mode")
		return
	}
	if req.DependsOnTaskID != nil && strings.TrimSpace(*req.DependsOnTaskID) == "" {
		req.DependsOnTaskID = nil
	}

	if req.AssignedWorkerID != nil && strings.TrimSpace(*req.AssignedWorkerID) == "" {
		req.AssignedWorkerID = nil
	}

	user := currentUser(r)
	task, err := s.store.CreateTask(r.Context(), store.CreateTaskInput{
		ProjectID:        req.ProjectID,
		ComponentID:      req.ComponentID,
		Title:            req.Title,
		Description:      req.Description,
		Status:           req.Status,
		Priority:         req.Priority,
		ModelTier:        req.ModelTier,
		DependsOnTaskID:  req.DependsOnTaskID,
		DependencyMode:   req.DependencyMode,
		CreatedBy:        user.ID,
		AssignedWorkerID: req.AssignedWorkerID,
	})
	if err != nil {
		if errors.Is(err, store.ErrInvalidDependency) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project, component, dependency task, or worker not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create task")
		return
	}
	s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: task})
	s.notifyIfTaskEligible(r.Context(), task)
	writeJSON(w, http.StatusCreated, map[string]any{"task": task})
}

func (s *Server) handleGetTask(w http.ResponseWriter, r *http.Request) {
	detail, err := s.store.GetTaskDetail(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

func (s *Server) handleUpdateTask(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Title            *string                  `json:"title"`
		Description      *string                  `json:"description"`
		ComponentID      *string                  `json:"component_id"`
		Status           *protocol.TaskStatus     `json:"status"`
		Priority         *protocol.TaskPriority   `json:"priority"`
		ModelTier        *protocol.ModelTier      `json:"model_tier"`
		DependsOnTaskID  *string                  `json:"depends_on_task_id"`
		ClearDependency  bool                     `json:"clear_dependency"`
		DependencyMode   *protocol.DependencyMode `json:"dependency_mode"`
		AssignedWorkerID *string                  `json:"assigned_worker_id"`
		ClearAssignee    bool                     `json:"clear_assignee"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Title != nil && strings.TrimSpace(*req.Title) == "" {
		writeError(w, http.StatusBadRequest, "title cannot be empty")
		return
	}
	if req.Status != nil && !req.Status.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid task status")
		return
	}
	if req.Priority != nil && !req.Priority.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid task priority")
		return
	}
	if req.ModelTier != nil && !req.ModelTier.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid model_tier")
		return
	}
	if req.DependencyMode != nil && !req.DependencyMode.IsValid() {
		writeError(w, http.StatusBadRequest, "invalid dependency_mode")
		return
	}
	if req.DependsOnTaskID != nil && strings.TrimSpace(*req.DependsOnTaskID) == "" {
		req.DependsOnTaskID = nil
		req.ClearDependency = true
	}
	if req.AssignedWorkerID != nil && strings.TrimSpace(*req.AssignedWorkerID) == "" {
		req.AssignedWorkerID = nil
		req.ClearAssignee = true
	}

	taskID := r.PathValue("id")
	prev, err := s.store.GetTask(r.Context(), taskID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}

	task, err := s.store.UpdateTask(r.Context(), taskID, store.UpdateTaskInput{
		Title:            req.Title,
		Description:      req.Description,
		ComponentID:      req.ComponentID,
		Status:           req.Status,
		Priority:         req.Priority,
		ModelTier:        req.ModelTier,
		DependsOnTaskID:  req.DependsOnTaskID,
		ClearDependency:  req.ClearDependency,
		DependencyMode:   req.DependencyMode,
		AssignedWorkerID: req.AssignedWorkerID,
		ClearAssignee:    req.ClearAssignee,
	})
	if err != nil {
		if errors.Is(err, store.ErrInvalidDependency) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task or referenced resource not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update task")
		return
	}

	s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: task})
	depChanged := (prev.DependsOnTaskID == nil) != (task.DependsOnTaskID == nil) ||
		(prev.DependsOnTaskID != nil && task.DependsOnTaskID != nil && *prev.DependsOnTaskID != *task.DependsOnTaskID) ||
		prev.DependencyMode != task.DependencyMode
	if task.Status == protocol.TaskStatusReady && (prev.Status != protocol.TaskStatusReady || depChanged) {
		s.notifyIfTaskEligible(r.Context(), task)
	}
	if task.Status != prev.Status && (task.Status == protocol.TaskStatusDone || task.Status == protocol.TaskStatusInReview) {
		s.notifyUnblockedDependents(r.Context(), task.ID)
	}
	if prev.Status == protocol.TaskStatusInProgress && task.Status == protocol.TaskStatusCancelled && task.ClaimedByWorkerID != nil {
		s.hub.SendToWorker(*task.ClaimedByWorkerID, protocol.EventTaskCancel, protocol.TaskCancelPayload{
			TaskID: task.ID,
			Reason: "task cancelled",
		})
	}
	if (task.Status == protocol.TaskStatusDone || task.Status == protocol.TaskStatusCancelled) && prev.Status != task.Status && task.ClaimedByWorkerID != nil {
		s.hub.SendToWorker(*task.ClaimedByWorkerID, protocol.EventWorktreeCleanup, protocol.WorktreeCleanupPayload{
			TaskID:      task.ID,
			ComponentID: task.ComponentID,
			BranchName:  task.BranchName,
			Status:      task.Status,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{"task": task})
}

func (s *Server) handleDeleteTask(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	prev, _ := s.store.GetTask(r.Context(), taskID)
	dependents, _ := s.store.ListDependentTasks(r.Context(), taskID)
	keys, _ := s.store.ListAttachmentKeysByTask(r.Context(), taskID)
	if err := s.store.DeleteTask(r.Context(), taskID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete task")
		return
	}
	s.deleteStorageKeysAsync(keys)

	for _, dep := range dependents {
		if refreshed, err := s.store.GetTask(r.Context(), dep.ID); err == nil {
			s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: refreshed})
			s.notifyIfTaskEligible(r.Context(), refreshed)
		}
	}

	if prev.ID != "" && prev.ClaimedByWorkerID != nil {
		if prev.Status == protocol.TaskStatusInProgress {
			s.hub.SendToWorker(*prev.ClaimedByWorkerID, protocol.EventTaskCancel, protocol.TaskCancelPayload{
				TaskID: prev.ID,
				Reason: "task deleted",
			})
		}
		s.hub.SendToWorker(*prev.ClaimedByWorkerID, protocol.EventWorktreeCleanup, protocol.WorktreeCleanupPayload{
			TaskID:      prev.ID,
			ComponentID: prev.ComponentID,
			BranchName:  prev.BranchName,
			Status:      protocol.TaskStatusCancelled,
		})
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Comments

func (s *Server) handleListTaskComments(w http.ResponseWriter, r *http.Request) {
	taskID := r.PathValue("id")
	if _, err := s.store.GetTask(r.Context(), taskID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	comments, err := s.store.ListTaskComments(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list comments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": comments})
}

func (s *Server) handleCreateTaskComment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Body           string   `json:"body"`
		TriggersResume bool     `json:"triggers_resume"`
		AttachmentIDs  []string `json:"attachment_ids"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Body) == "" && len(req.AttachmentIDs) == 0 {
		writeError(w, http.StatusBadRequest, "comment body or attachment is required")
		return
	}

	user := currentUser(r)
	authorID := user.ID
	comment, task, linkedAttachments, err := s.store.CreateTaskCommentWithAttachments(
		r.Context(),
		r.PathValue("id"),
		protocol.CommentAuthorUser,
		&authorID,
		req.Body,
		req.TriggersResume,
		req.AttachmentIDs,
	)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}

	for _, att := range linkedAttachments {
		s.hub.BroadcastClients(protocol.EventAttachmentCreated, protocol.AttachmentCreatedPayload{
			TaskID:     task.ID,
			Attachment: att,
		})
	}
	s.hub.BroadcastClients(protocol.EventCommentCreated, protocol.CommentCreatedPayload{
		TaskID:  task.ID,
		Comment: comment,
		Task:    task,
	})
	if req.TriggersResume && task.Status == protocol.TaskStatusReady {
		s.hub.BroadcastClients(protocol.EventTaskUpdated, protocol.TaskUpdatedPayload{Task: task})
		s.notifyIfTaskEligible(r.Context(), task)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"comment":     comment,
		"task":        task,
		"attachments": linkedAttachments,
	})
}
