// Package receiver implements the test webhook receiver used by the local dev
// tool (cmd/receiver), integration tests, and the chaos script. It verifies
// Standard Webhooks signatures and injects faults driven by query params:
//
//	?status=500   always respond with this status
//	?delay=30s    sleep before responding
//	?flaky=2      fail the first 2 attempts of each webhook-id, then 200
package receiver

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/persend/persend/internal/sign"
)

// Receiver is a webhook sink with per-webhook-id counters.
type Receiver struct {
	secret string
	logger *slog.Logger

	mu   sync.Mutex
	hits map[string]int // attempts seen per webhook-id
	oks  map[string]int // 2xx responses returned per webhook-id
}

// New builds a Receiver verifying signatures against secret.
func New(secret string, logger *slog.Logger) *Receiver {
	return &Receiver{
		secret: secret,
		logger: logger,
		hits:   map[string]int{},
		oks:    map[string]int{},
	}
}

// Handler returns the HTTP handler: POST /webhook + GET /stats.
func (rc *Receiver) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /webhook", rc.handleWebhook)
	mux.HandleFunc("GET /stats", rc.handleStats)
	return mux
}

// Hits reports how many attempts were seen for a webhook-id.
func (rc *Receiver) Hits(id string) int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.hits[id]
}

// Delivered reports how many 2xx responses were returned for a webhook-id
// (>1 = duplicate delivery, expected occasionally under at-least-once).
func (rc *Receiver) Delivered(id string) int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.oks[id]
}

func (rc *Receiver) hit(id string) int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.hits[id]++
	return rc.hits[id]
}

func (rc *Receiver) ok(id string) {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	rc.oks[id]++
}

func (rc *Receiver) handleWebhook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read body", http.StatusBadRequest)
		return
	}

	id := r.Header.Get("webhook-id")
	seq := rc.hit(id)

	verifyErr := sign.Verify(rc.secret, id,
		r.Header.Get("webhook-timestamp"), body,
		r.Header.Get("webhook-signature"), sign.DefaultTolerance, time.Now())
	if verifyErr != nil {
		rc.logger.Error("BAD SIGNATURE", "webhook_id", id, "seq", seq, "error", verifyErr)
		http.Error(w, "bad signature", http.StatusUnauthorized)
		return
	}

	q := r.URL.Query()
	if d, err := time.ParseDuration(q.Get("delay")); err == nil && d > 0 {
		time.Sleep(d)
	}

	status := http.StatusOK
	switch {
	case q.Get("status") != "":
		if s, err := strconv.Atoi(q.Get("status")); err == nil {
			status = s
		}
	case q.Get("flaky") != "":
		if n, err := strconv.Atoi(q.Get("flaky")); err == nil && seq <= n {
			status = http.StatusInternalServerError
		}
	}

	rc.logger.Info("webhook received",
		"webhook_id", id, "seq", seq, "verdict", "signature ok", "responding", status)
	if status >= 200 && status < 300 {
		rc.ok(id)
	}
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"received":true,"seq":%d}`, seq)
}

func (rc *Receiver) handleStats(w http.ResponseWriter, _ *http.Request) {
	rc.mu.Lock()
	duplicates := map[string]int{}
	for id, n := range rc.oks {
		if n > 1 {
			duplicates[id] = n
		}
	}
	snapshot := map[string]any{
		"unique_ids":           len(rc.hits),
		"delivered_ids":        len(rc.oks),
		"duplicate_deliveries": duplicates,
		"attempts_by_id":       rc.hits,
	}
	rc.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(snapshot)
}
