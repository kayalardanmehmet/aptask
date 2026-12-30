package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"aptask/internal/protocol"
	"aptask/internal/server"
	"aptask/internal/server/store"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "probe local /api/health endpoint and exit 0 if healthy")
	showVersion := flag.Bool("version", false, "print server version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("aptask-server %s\n", protocol.BuildInfo())
		return
	}

	cfg := server.LoadConfigFromEnv()

	if *healthcheck {
		if err := runHealthcheck(cfg.Addr); err != nil {
			fmt.Fprintf(os.Stderr, "healthcheck failed: %v\n", err)
			os.Exit(1)
		}
		return
	}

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
		log.Printf("aptask-server %s listening on %s (db=%s, storage=%s, push=%v)",
			protocol.BuildInfo(), cfg.Addr, cfg.DBPath, apiServer.Storage().Driver(), apiServer.Push().Enabled())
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

func runHealthcheck(addr string) error {
	host, port, err := net.SplitHostPort(strings.TrimSpace(addr))
	if err != nil {
		port = strings.TrimPrefix(strings.TrimSpace(addr), ":")
		if port == "" {
			port = "8080"
		}
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	target := "http://" + net.JoinHostPort(host, port) + "/api/health"
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(target)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d from %s", resp.StatusCode, target)
	}
	return nil
}
