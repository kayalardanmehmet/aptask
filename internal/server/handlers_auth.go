package server

import (
	"errors"
	"net/http"
	"strings"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Email) == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "email and password are required")
		return
	}

	userRec, err := s.store.GetUserByEmail(r.Context(), req.Email)
	if err != nil || !VerifyPassword(userRec.PasswordHash, req.Password) {
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}

	token, expiresAt, err := s.store.CreateSession(r.Context(), userRec.ID, sessionTTL)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}

	s.setSessionCookie(w, token, expiresAt)
	writeJSON(w, http.StatusOK, map[string]any{
		"user":       userRec.User,
		"token":      token,
		"expires_at": expiresAt,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if token := extractSessionToken(r); token != "" {
		_ = s.store.DeleteSessionByToken(r.Context(), token)
	}
	s.clearSessionCookie(w)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"user": currentUser(r),
	})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list users")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email    string            `json:"email"`
		Name     string            `json:"name"`
		Password string            `json:"password"`
		Role     protocol.UserRole `json:"role"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	req.Name = strings.TrimSpace(req.Name)
	if req.Email == "" || req.Name == "" || len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "email, name, and password (min 8 chars) are required")
		return
	}
	if req.Role == "" {
		req.Role = protocol.RoleMember
	}
	if !req.Role.IsValid() {
		writeError(w, http.StatusBadRequest, "role must be 'admin' or 'member'")
		return
	}

	hash, err := HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to hash password")
		return
	}

	user, err := s.store.CreateUser(r.Context(), req.Email, req.Name, hash, req.Role)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "a user with this email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create user")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"user": user})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == currentUser(r).ID {
		writeError(w, http.StatusBadRequest, "cannot delete your own account")
		return
	}
	if err := s.store.DeleteUser(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "cannot delete user with existing tasks")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete user")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Workers

func (s *Server) handleListWorkers(w http.ResponseWriter, r *http.Request) {
	workers, err := s.store.ListWorkers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list workers")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workers": workers})
}

func (s *Server) handleCreateWorker(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           string `json:"name"`
		Hostname       string `json:"hostname"`
		MaxConcurrency int    `json:"max_concurrency"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "worker name is required")
		return
	}
	if req.MaxConcurrency <= 0 {
		req.MaxConcurrency = 1
	}

	user := currentUser(r)
	worker, rawToken, err := s.store.CreateWorker(r.Context(), user.ID, req.Name, req.Hostname, req.MaxConcurrency)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create worker")
		return
	}

	// Token is returned once upon creation for `aptask login`.
	writeJSON(w, http.StatusCreated, map[string]any{
		"worker": worker,
		"token":  rawToken,
	})
}

func (s *Server) handleUpdateWorker(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name           *string `json:"name"`
		MaxConcurrency *int    `json:"max_concurrency"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeError(w, http.StatusBadRequest, "worker name cannot be empty")
		return
	}
	if req.MaxConcurrency != nil && (*req.MaxConcurrency < 1 || *req.MaxConcurrency > 16) {
		writeError(w, http.StatusBadRequest, "max_concurrency must be between 1 and 16")
		return
	}

	id := r.PathValue("id")
	worker, err := s.store.UpdateWorker(r.Context(), id, req.Name, req.MaxConcurrency)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "worker not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update worker")
		return
	}

	s.hub.BroadcastWorkerStatus(worker)
	if req.MaxConcurrency != nil {
		s.hub.SendToWorker(worker.ID, protocol.EventWorkerConfig, protocol.WorkerConfigPayload{
			MaxConcurrency: worker.MaxConcurrency,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"worker": worker})
}

func (s *Server) handleDeleteWorker(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if err := s.store.DeleteWorker(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "worker not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete worker")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Worker CLI Endpoints (Bearer Worker Token)

func (s *Server) handleWorkerWhoAmI(w http.ResponseWriter, r *http.Request) {
	worker := currentWorker(r)
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load projects")
		return
	}
	wsSettings, err := s.store.GetWorkspaceSettings(r.Context())
	if err != nil {
		wsSettings = protocol.DefaultWorkspaceSettings()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"worker":   worker,
		"projects": projects,
		"settings": wsSettings,
		"version":  protocol.Version,
	})
}

func (s *Server) handleWorkerUpsertBinding(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ComponentID string              `json:"component_id"`
		RunnerType  protocol.RunnerType `json:"runner_type"`
		LocalPath   string              `json:"local_path"`
		Hostname    string              `json:"hostname"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.ComponentID) == "" || !req.RunnerType.IsValid() {
		writeError(w, http.StatusBadRequest, "valid component_id and runner_type ('agy' or 'claude') are required")
		return
	}

	worker := currentWorker(r)
	if req.Hostname != "" {
		_ = s.store.UpdateWorkerPresence(r.Context(), worker.ID, req.Hostname, worker.Status)
	}

	binding, err := s.store.UpsertWorkerBinding(r.Context(), worker.ID, req.ComponentID, req.RunnerType, req.LocalPath)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "component not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save worker binding")
		return
	}
	s.hub.AddWorkerComponent(worker.ID, binding.ComponentID)
	if updated, err := s.store.GetWorkerByID(r.Context(), worker.ID); err == nil {
		s.hub.BroadcastWorkerStatus(updated)
	}
	writeJSON(w, http.StatusOK, map[string]any{"binding": binding})
}
