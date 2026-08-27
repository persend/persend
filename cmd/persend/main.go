// Command persend is the single Persend binary:
//
//	persend serve        — run the ingest API and delivery workers
//	persend seed         — create the dev tenant/app/endpoint (idempotent)
//	persend dlq list     — show exhausted deliveries (the logical DLQ)
//	persend dlq redrive  — re-enqueue an exhausted delivery
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(logger)
	case "seed":
		err = runSeed(logger)
	case "dlq":
		err = runDLQ(logger, os.Args[2:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		logger.Error("command failed", "command", os.Args[1], "error", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `usage: persend <command>

commands:
  serve                 run the ingest API + delivery workers
  seed                  create dev tenant/app/endpoint (idempotent)
  dlq list              list exhausted deliveries
  dlq redrive --message <uuid> --endpoint <uuid>
                        re-enqueue an exhausted delivery (fresh retry cycle)`)
}

func databaseURL() string {
	if v := os.Getenv("DATABASE_URL"); v != "" {
		return v
	}
	return "postgres://persend:persend@localhost:5432/persend?sslmode=disable"
}

func envInt(name string, fallback int) int {
	if v := os.Getenv(name); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func rootContext() context.Context {
	return context.Background()
}
