package api

import (
	"encoding/json"
	"net/http"
)

// Error codes — the taxonomy is part of the API from day one.
const (
	CodeInvalidBody      = "invalid_body"
	CodeInvalidEventType = "invalid_event_type"
	CodePayloadTooLarge  = "payload_too_large"
	CodeAppNotFound      = "app_not_found"
	CodeInternal         = "internal"
)

type errorResponse struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, errorResponse{Error: errorDetail{Code: code, Message: message}})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
