package server

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"aptask/internal/protocol"
	"aptask/internal/server/push"
	"aptask/internal/server/storage"
	"aptask/internal/server/store"
)

// Option customizes Server dependencies (useful for injecting custom storage or push senders).
type Option func(*serverOptions)

type serverOptions struct {
	storage    storage.Store
	pushSender push.Sender
}

func WithStorage(st storage.Store) Option {
	return func(o *serverOptions) {
		o.storage = st
	}
}

func WithPushSender(sender push.Sender) Option {
	return func(o *serverOptions) {
		o.pushSender = sender
	}
}

type Server struct {
	cfg     Config
	store   *store.Store
	hub     *Hub
	storage storage.Store
	push    *push.Service
	mux     *http.ServeMux
}

func New(cfg Config, st *store.Store, opts ...Option) *Server {
	var o serverOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	if cfg.MaxUploadBytes <= 0 {
		cfg.MaxUploadBytes = defaultMaxUploadBytes
	}

	blobStore := o.storage
	if blobStore == nil {
		uploadsDir := strings.TrimSpace(cfg.UploadsDir)
		if uploadsDir == "" {
			if cfg.DBPath != "" && cfg.DBPath != ":memory:" && !strings.HasPrefix(cfg.DBPath, "file:") {
				uploadsDir = filepath.Join(filepath.Dir(cfg.DBPath), "uploads")
			} else {
				uploadsDir = filepath.Join(os.TempDir(), "aptask-uploads")
			}
		}
		var err error
		blobStore, err = storage.New(storage.Config{
			Driver:            cfg.StorageDriver,
			UploadsDir:        uploadsDir,
			S3Endpoint:        cfg.S3Endpoint,
			S3Region:          cfg.S3Region,
			S3BucketName:      cfg.S3BucketName,
			S3AccessKeyID:     cfg.S3AccessKeyID,
			S3SecretAccessKey: cfg.S3SecretAccessKey,
		})
		if err != nil {
			log.Fatalf("failed to initialize attachment storage (%s): %v", cfg.StorageDriver, err)
		}
	}

	vapidSubject := strings.TrimSpace(cfg.VAPIDSubject)
	if vapidSubject == "" && strings.TrimSpace(cfg.AdminEmail) != "" {
		vapidSubject = "mailto:" + strings.TrimSpace(cfg.AdminEmail)
	}
	pushSvc := push.NewService(st, push.Config{
		Subject:    vapidSubject,
		PublicKey:  cfg.VAPIDPublicKey,
		PrivateKey: cfg.VAPIDPrivateKey,
	}, o.pushSender)
	if err := pushSvc.EnsureKeys(context.Background()); err != nil {
		log.Printf("warning: failed to initialize VAPID push keys: %v", err)
	}

	s := &Server{
		cfg:     cfg,
		store:   st,
		hub:     NewHub(st),
		storage: blobStore,
		push:    pushSvc,
		mux:     http.NewServeMux(),
	}
	if pushSvc != nil {
		s.hub.SetTaskFailedCallback(pushSvc.NotifyTaskStatus)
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

func (s *Server) Push() *push.Service {
	return s.push
}

func (s *Server) Storage() storage.Store {
	return s.storage
}

func (s *Server) Shutdown() {
	s.hub.Shutdown()
	if s.push != nil {
		s.push.Shutdown()
	}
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

	// Workspace Settings
	s.mux.HandleFunc("GET /api/settings", s.requireUser(s.handleGetSettings))
	s.mux.HandleFunc("PATCH /api/settings", s.requireAdmin(s.handleUpdateSettings))

	// Workers (User Management)
	s.mux.HandleFunc("GET /api/workers", s.requireUser(s.handleListWorkers))
	s.mux.HandleFunc("POST /api/workers", s.requireUser(s.handleCreateWorker))
	s.mux.HandleFunc("PATCH /api/workers/{id}", s.requireUser(s.handleUpdateWorker))
	s.mux.HandleFunc("DELETE /api/workers/{id}", s.requireUser(s.handleDeleteWorker))

	// Worker CLI Authenticated Endpoints
	s.mux.HandleFunc("GET /api/worker/whoami", s.requireWorker(s.handleWorkerWhoAmI))
	s.mux.HandleFunc("POST /api/worker/bindings", s.requireWorker(s.handleWorkerUpsertBinding))
	s.mux.HandleFunc("POST /api/worker/tasks/claim", s.requireWorker(s.handleWorkerClaimTask))
	s.mux.HandleFunc("GET /api/worker/tasks/{id}", s.requireWorker(s.handleWorkerGetTask))
	s.mux.HandleFunc("PATCH /api/worker/tasks/{id}", s.requireWorker(s.handleWorkerUpdateTask))
	s.mux.HandleFunc("GET /api/worker/tasks/cleanup", s.requireWorker(s.handleWorkerCleanupTasks))
	s.mux.HandleFunc("POST /api/worker/tasks/{id}/attachments", s.requireWorker(s.handleWorkerUploadTaskAttachments))
	s.mux.HandleFunc("GET /api/worker/attachments/{id}", s.requireWorker(s.handleWorkerDownloadAttachment))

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

	// Tasks, Comments, Logs & Attachments
	s.mux.HandleFunc("GET /api/tasks", s.requireUser(s.handleListTasks))
	s.mux.HandleFunc("POST /api/tasks", s.requireUser(s.handleCreateTask))
	s.mux.HandleFunc("GET /api/tasks/{id}", s.requireUser(s.handleGetTask))
	s.mux.HandleFunc("PATCH /api/tasks/{id}", s.requireUser(s.handleUpdateTask))
	s.mux.HandleFunc("DELETE /api/tasks/{id}", s.requireUser(s.handleDeleteTask))

	s.mux.HandleFunc("GET /api/tasks/{id}/comments", s.requireUser(s.handleListTaskComments))
	s.mux.HandleFunc("POST /api/tasks/{id}/comments", s.requireUser(s.handleCreateTaskComment))
	s.mux.HandleFunc("GET /api/tasks/{id}/logs", s.requireUser(s.handleListTaskLogs))
	s.mux.HandleFunc("POST /api/tasks/{id}/cancel", s.requireUser(s.handleCancelTask))

	s.mux.HandleFunc("POST /api/tasks/{id}/attachments", s.requireUser(s.handleUploadTaskAttachments))
	s.mux.HandleFunc("GET /api/attachments/{id}", s.requireUser(s.handleDownloadAttachment))
	s.mux.HandleFunc("DELETE /api/attachments/{id}", s.requireUser(s.handleDeleteAttachment))

	// Web Push Notifications (VAPID)
	s.mux.HandleFunc("GET /api/push/vapid-key", s.requireUser(s.handleGetVAPIDKey))
	s.mux.HandleFunc("GET /api/push/subscriptions", s.requireUser(s.handleListPushSubscriptions))
	s.mux.HandleFunc("POST /api/push/subscriptions", s.requireUser(s.handleUpsertPushSubscription))
	s.mux.HandleFunc("DELETE /api/push/subscriptions", s.requireUser(s.handleDeletePushSubscription))
	s.mux.HandleFunc("POST /api/push/test", s.requireUser(s.handleTestPush))

	// Static PWA fallback
	s.mux.HandleFunc("/", s.handleSPAFallback)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	statusCode := http.StatusOK
	status := "ok"
	dbStatus := "ok"
	if err := s.store.Ping(r.Context()); err != nil {
		statusCode = http.StatusServiceUnavailable
		status = "degraded"
		dbStatus = "error"
	}
	writeJSON(w, statusCode, map[string]any{
		"status":       status,
		"db":           dbStatus,
		"storage":      s.storage.Driver(),
		"push_enabled": s.push != nil && s.push.Enabled(),
		"service":      "aptask-server",
		"version":      protocol.Version,
		"commit":       protocol.Commit,
		"time":         time.Now().UTC(),
	})
}

func (s *Server) handleSPAFallback(w http.ResponseWriter, r *http.Request) {
	// Never mask unknown API routes with index.html.
	if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	if s.cfg.WebDist != "" {
		distAbs, err := filepath.Abs(s.cfg.WebDist)
		if err == nil {
			if info, err := os.Stat(distAbs); err == nil && info.IsDir() {
				cleanRel := strings.TrimPrefix(filepath.Clean("/"+r.URL.Path), "/")
				requested := filepath.Join(distAbs, filepath.FromSlash(cleanRel))
				if rel, err := filepath.Rel(distAbs, requested); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
					if st, err := os.Stat(requested); err == nil && !st.IsDir() {
						setStaticCacheHeaders(w, cleanRel)
						http.ServeFile(w, r, requested)
						return
					}
				}
				indexFile := filepath.Join(distAbs, "index.html")
				if _, err := os.Stat(indexFile); err == nil {
					w.Header().Set("Cache-Control", "no-cache")
					http.ServeFile(w, r, indexFile)
					return
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"message": "aptask API server is running. Build web/ to serve the PWA.",
		"version": protocol.Version,
	})
}

func setStaticCacheHeaders(w http.ResponseWriter, relPath string) {
	switch {
	case strings.HasPrefix(relPath, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	case relPath == "index.html" || relPath == "sw.js" || relPath == "manifest.webmanifest":
		w.Header().Set("Cache-Control", "no-cache")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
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
