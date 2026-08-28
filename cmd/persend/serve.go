package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/persend/persend/internal/api"
	"github.com/persend/persend/internal/store"
	"github.com/persend/persend/internal/worker"
)

const shutdownTimeout = 10 * time.Second

// runServe starts the ingest API and the River delivery workers in one
// process (v1: single binary; API/worker split is a v2 concern).
func runServe(logger *slog.Logger) error {
	ctx, stop := signal.NotifyContext(rootContext(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	st, err := store.New(ctx, databaseURL())
	if err != nil {
		return err
	}
	defer st.Close()

	// PERSEND_MAX_ATTEMPTS shrinks the retry budget for demos/chaos runs.
	cfg := worker.Config{MaxAttempts: envInt("PERSEND_MAX_ATTEMPTS", 0)}
	// PERSEND_FAST=1: local demo/chaos profile — crashed workers' jobs are
	// rescued in ~30s instead of 1h, and lock-contention backoff is snappy.
	if os.Getenv("PERSEND_FAST") == "1" {
		cfg.JobTimeout = 20 * time.Second
		cfg.RescueStuckAfter = 30 * time.Second
		cfg.LockSnoozeMin = 100 * time.Millisecond
		cfg.LockSnoozeJitter = 200 * time.Millisecond
		cfg.FetchPollInterval = 200 * time.Millisecond
	}

	riverClient, err := worker.NewRiverClient(st.Pool, st, logger, cfg)
	if err != nil {
		return err
	}
	if err := riverClient.Start(ctx); err != nil {
		return err
	}

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	srv := &http.Server{
		Addr:    ":" + port,
		Handler: api.NewRouter(logger, &api.Service{Store: st, River: riverClient}),
	}

	serverErr := make(chan error, 1)
	go func() {
		logger.Info("server starting", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
		}
	}()

	select {
	case err := <-serverErr:
		logger.Error("server failed", "error", err)
		return err
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("http shutdown failed", "error", err)
	}
	if err := riverClient.Stop(shutdownCtx); err != nil {
		logger.Error("river shutdown failed", "error", err)
	}
	logger.Info("server stopped")
	return nil
}
