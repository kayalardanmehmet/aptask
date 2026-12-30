package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/store"
)

func main() {
	cfg := server.LoadConfigFromEnv()

	st, err := store.Open(cfg.DBPath)
	if err != nil {
		log.Fatalf("failed to open sqlite store (%s): %v", cfg.DBPath, err)
	}
	defer func() {
		if err := st.Close(); err != nil {
			log.Printf("error closing sqlite store: %v", err)
		}
	}()

	if err := st.MarkAllWorkersOffline(context.Background()); err != nil {
		log.Printf("warning: failed to reset worker states on startup: %v", err)
	}

	apiServer := server.New(cfg, st)
	if err := apiServer.BootstrapAdmin(context.Background()); err != nil {
		log.Fatalf("failed to bootstrap admin user: %v", err)
	}

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           apiServer.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	apiServer.Hub().StartWatchdog(ctx)

	go func() {
		log.Printf("aptask-server v%s listening on %s (db=%s, storage=%s, push=%v)",
			protocol.Version, cfg.Addr, cfg.DBPath, apiServer.Storage().Driver(), apiServer.Push().Enabled())
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server error: %v", err)
		}
	}()

	<-ctx.Done()
	log.Println("shutting down aptask-server...")
	apiServer.Shutdown()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
