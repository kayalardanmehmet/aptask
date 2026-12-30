package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

type Server struct {
	cfg   Config
	store *store.Store
	hub   *Hub
	mux   *http.ServeMux
}

func New(cfg Config, st *store.Store) *Server {
	s := &Server{
		cfg:   cfg,
		store: st,
		hub:   NewHub(st),
		mux:   http.NewServeMux(),
	}
	s.registerRoutes()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) Hub() *Hub {
	return s.hub
}

func (s *Server) Shutdown() {
	s.hub.Shutdown()
}

func (s *Server) registerRoutes() {
	// Health
	s.mux.HandleFunc("GET /api/health", s.handleHealth)

	// Auth
	s.mux.HandleFunc("POST /api/auth/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("GET /api/auth/me", s.requireUser(s.handleMe))

	// Team Users
	s.mux.HandleFunc("GET /api/users", s.requireUser(s.handleListUsers))
	s.mux.HandleFunc("POST /api/users", s.requireAdmin(s.handleCreateUser))
	s.mux.HandleFunc("DELETE /api/users/{id}", s.requireAdmin(s.handleDeleteUser))

	// Workers (User Management)
	s.mux.HandleFunc("GET /api/workers", s.requireUser(s.handleListWorkers))
	s.mux.HandleFunc("POST /api/workers", s.requireUser(s.handleCreateWorker))
	s.mux.HandleFunc("DELETE /api/workers/{id}", s.requireUser(s.handleDeleteWorker))

	// Worker CLI Authenticated Endpoints
	s.mux.HandleFunc("GET /api/worker/whoami", s.requireWorker(s.handleWorkerWhoAmI))
	s.mux.HandleFunc("POST /api/worker/bindings", s.requireWorker(s.handleWorkerUpsertBinding))
	s.mux.HandleFunc("POST /api/worker/tasks/claim", s.requireWorker(s.handleWorkerClaimTask))
	s.mux.HandleFunc("GET /api/worker/tasks/{id}", s.requireWorker(s.handleWorkerGetTask))
	s.mux.HandleFunc("PATCH /api/worker/tasks/{id}", s.requireWorker(s.handleWorkerUpdateTask))
	s.mux.HandleFunc("GET /api/worker/tasks/cleanup", s.requireWorker(s.handleWorkerCleanupTasks))

	// WebSocket Channels
	s.mux.HandleFunc("GET /api/ws/worker", s.requireWorker(s.handleWorkerWS))
	s.mux.HandleFunc("GET /api/ws/client", s.requireUser(s.handleClientWS))

	// Projects & Components
	s.mux.HandleFunc("GET /api/projects", s.requireUser(s.handleListProjects))
	s.mux.HandleFunc("POST /api/projects", s.requireUser(s.handleCreateProject))
	s.mux.HandleFunc("GET /api/projects/{id}", s.requireUser(s.handleGetProject))
	s.mux.HandleFunc("PATCH /api/projects/{id}", s.requireUser(s.handleUpdateProject))
	s.mux.HandleFunc("DELETE /api/projects/{id}", s.requireUser(s.handleDeleteProject))

	s.mux.HandleFunc("GET /api/projects/{projectId}/components", s.requireUser(s.handleListComponents))
	s.mux.HandleFunc("POST /api/projects/{projectId}/components", s.requireUser(s.handleCreateComponent))
	s.mux.HandleFunc("PATCH /api/components/{id}", s.requireUser(s.handleUpdateComponent))
	s.mux.HandleFunc("DELETE /api/components/{id}", s.requireUser(s.handleDeleteComponent))

	// Tasks & Comments
	s.mux.HandleFunc("GET /api/tasks", s.requireUser(s.handleListTasks))
	s.mux.HandleFunc("POST /api/tasks", s.requireUser(s.handleCreateTask))
	s.mux.HandleFunc("GET /api/tasks/{id}", s.requireUser(s.handleGetTask))
	s.mux.HandleFunc("PATCH /api/tasks/{id}", s.requireUser(s.handleUpdateTask))
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.requireUser(s.handleDeleteTask))

	s.mux.HandleFunc("GET /api/tasks/{id}/comments", s.requireUser(s.handleListTaskComments))
	s.mux.HandleFunc("POST /api/tasks/{id}/comments", s.requireUser(s.handleCreateTaskComment))
	s.mux.HandleFunc("GET /api/tasks/{id}/logs", s.requireUser(s.handleListTaskLogs))
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.requireUser(s.handleCancelTask))

	// Static PWA fallback
	s.mux.HandleFunc("/", s.handleSPAFallback)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	if err := s.store.Ping(r.Context()); err != nil {
		dbStatus = "error"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"db":      dbStatus,
		"service": "aptask-server",
		"version": protocol.Version,
		"time":    time.Now().UTC(),
	})
}

func (s *Server) handleSPAFallback(w http.ResponseWriter, r *http.Request) {
	if s.cfg.WebDist != "" {
		if info, err := os.Stat(s.cfg.WebDist); err == nil && info.IsDir() {
			requested := filepath.Join(s.cfg.WebDist, filepath.Clean(r.URL.Path))
			if st, err := os.Stat(requested); err == nil && !st.IsDir() {
				http.ServeFile(w, r, requested)
				return
			}
			indexFile := filepath.Join(s.cfg.WebDist, "index.html")
			if _, err := os.Stat(indexFile); err == nil {
				http.ServeFile(w, r, indexFile)
				return
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "aptask API server is running. Build web/ to serve the PWA.",
		"version": protocol.Version,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}
