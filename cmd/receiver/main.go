// Command receiver runs the local test webhook receiver on :9090 (see
// internal/receiver for the fault-injection query params, and GET /stats for
// the per-webhook-id counters used to spot duplicate deliveries).
package main

import (
	"log/slog"
	"net/http"
	"os"

	"github.com/persend/persend/internal/receiver"
)

// Matches the fixed secret written by `persend seed`.
const defaultSecret = "whsec_cGVyc2VuZC1kZXYtc2VjcmV0LTI0Ynl0"

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	secret := os.Getenv("WEBHOOK_SECRET")
	if secret == "" {
		secret = defaultSecret
	}
	port := os.Getenv("RECEIVER_PORT")
	if port == "" {
		port = "9090"
	}

	logger.Info("test receiver listening", "addr", ":"+port)
	if err := http.ListenAndServe(":"+port, receiver.New(secret, logger).Handler()); err != nil {
		logger.Error("receiver failed", "error", err)
		os.Exit(1)
	}
}
