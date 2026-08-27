// Package api contains the HTTP server setup and handlers for Persend.
package api

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
)

// NewRouter returns the HTTP handler serving the Persend API.
func NewRouter(logger *slog.Logger) http.Handler {
	r := chi.NewRouter()
	r.Get("/healthz", handleHealthz(logger))
	return r
}
