// Package api contains the HTTP server setup and handlers for Persend.
package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// NewRouter returns the HTTP handler serving the Persend API.
// Note: no authentication yet — planned for Month 2 (see README known limitations).
func NewRouter(logger *slog.Logger, ing Ingestor) http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", handleHealthz(logger))
	r.Post("/v1/applications/{app_id}/messages", handleCreateMessage(ing, logger))
	return r
}
