package api

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const (
	// maxBodyBytes caps an ingest request body at 256KB.
	maxBodyBytes = 256 << 10
	// maxIdemKeyLen caps the Idempotency-Key header length.
	maxIdemKeyLen = 255
)

var eventTypeRe = regexp.MustCompile(`^[a-z0-9_.]{1,64}$`)

type createMessageRequest struct {
	EventType string          `json:"event_type"`
	Payload   json.RawMessage `json:"payload"`
}

type createMessageResponse struct {
	ID      uuid.UUID `json:"id"`
	Created bool      `json:"created"`
}

// handleCreateMessage implements POST /v1/applications/{app_id}/messages.
// 202 means the message is durably accepted; delivery happens asynchronously
// (accept-then-queue, ADR-0002). created=false is an idempotent replay.
func handleCreateMessage(ing Ingestor, logger *slog.Logger) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		appID, err := uuid.Parse(chi.URLParam(r, "app_id"))
		if err != nil {
			writeError(w, http.StatusNotFound, CodeAppNotFound, "no application with this id")
			return
		}

		var idemKey *string
		if k := r.Header.Get("Idempotency-Key"); k != "" {
			if len(k) > maxIdemKeyLen {
				writeError(w, http.StatusBadRequest, CodeInvalidBody,
					"Idempotency-Key must be at most 255 characters")
				return
			}
			idemKey = &k
		}

		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		var req createMessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			var tooLarge *http.MaxBytesError
			if errors.As(err, &tooLarge) {
				writeError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
					"request body exceeds 256KB")
				return
			}
			writeError(w, http.StatusBadRequest, CodeInvalidBody, "body must be valid JSON")
			return
		}

		if !eventTypeRe.MatchString(req.EventType) {
			writeError(w, http.StatusBadRequest, CodeInvalidEventType,
				"event_type must match ^[a-z0-9_.]{1,64}$")
			return
		}
		if len(req.Payload) == 0 || string(req.Payload) == "null" {
			writeError(w, http.StatusBadRequest, CodeInvalidBody, "payload is required")
			return
		}

		msg, created, err := ing.Ingest(r.Context(), appID, req.EventType, req.Payload, idemKey)
		if err != nil {
			if errors.Is(err, ErrAppNotFound) {
				writeError(w, http.StatusNotFound, CodeAppNotFound, "no application with this id")
				return
			}
			logger.Error("ingest failed", "app_id", appID, "error", err)
			writeError(w, http.StatusInternalServerError, CodeInternal, "internal error")
			return
		}

		writeJSON(w, http.StatusAccepted, createMessageResponse{ID: msg.ID, Created: created})
	}
}
