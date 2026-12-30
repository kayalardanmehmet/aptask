package main

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"aptask/internal/protocol"
)

func main() {
	addr := envOrDefault("APTASK_ADDR", ":8080")
	webDist := envOrDefault("APTASK_WEB_DIST", "./web/dist")

	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "ok",
			"service": "aptask-server",
			"version": protocol.Version,
			"time":    time.Now().UTC(),
		})
	})

	// Serve compiled React + Vite PWA static assets when present (SPA fallback).
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if info, err := os.Stat(webDist); err == nil && info.IsDir() {
			requested := filepath.Join(webDist, filepath.Clean(r.URL.Path))
			if st, err := os.Stat(requested); err == nil && !st.IsDir() {
				http.ServeFile(w, r, requested)
				return
			}
			indexFile := filepath.Join(webDist, "index.html")
			if _, err := os.Stat(indexFile); err == nil {
				http.ServeFile(w, r, indexFile)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"message": "aptask API server is running. Build web/ to serve the PWA.",
			"version": protocol.Version,
		})
	})

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("aptask-server v%s listening on %s", protocol.Version, addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down aptask-server...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
