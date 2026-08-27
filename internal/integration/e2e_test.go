//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestE2EHappyPath drives the full pipeline: seeded app + endpoint (pointing
// at the test receiver) → POST message → delivery worker POSTs a signed
// webhook → exactly one successful attempt is recorded. A replay with the
// same Idempotency-Key must not enqueue a new job.
func TestE2EHappyPath(t *testing.T) {
	st := setupDB(t)
	riverClient := startRiver(t, st, fastConfig())
	apiSrv := startAPI(t, st, riverClient)

	secret := newSecret(t)
	rec, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	// 10ms artificial latency so response_ms is measurably > 0.
	epID := createEndpoint(t, st, appID, recSrv.URL+"/webhook?delay=10ms", secret)

	status, decoded := postMessage(t, apiSrv.URL, appID,
		`{"event_type":"order.created","payload":{"order_id":42}}`, "e2e-key")
	if status != http.StatusAccepted {
		t.Fatalf("ingest status = %d, want 202", status)
	}
	if decoded["created"] != true {
		t.Fatalf("created = %v, want true", decoded["created"])
	}
	msgID := uuid.MustParse(decoded["id"].(string))

	waitFor(t, 10*time.Second, "successful delivery attempt", func() bool {
		rows := attempts(t, st, msgID, epID)
		return len(rows) == 1 && rows[0].Status == "success"
	})

	rows := attempts(t, st, msgID, epID)
	if len(rows) != 1 {
		t.Fatalf("attempts = %d, want exactly 1", len(rows))
	}
	a := rows[0]
	if a.HTTPStatus == nil || *a.HTTPStatus != http.StatusOK {
		t.Errorf("http_status = %v, want 200", a.HTTPStatus)
	}
	if a.ResponseMS == nil || *a.ResponseMS <= 0 {
		t.Errorf("response_ms = %v, want > 0", a.ResponseMS)
	}
	// The receiver verified the signature (a bad signature would have been a
	// 401 and the attempt would not be a success).
	if got := rec.Hits(msgID.String()); got != 1 {
		t.Errorf("receiver hits for %s = %d, want 1", msgID, got)
	}

	// Bonus: idempotent replay does not enqueue a new delivery job.
	jobsBefore := riverJobCount(t, st, msgID)
	status, decoded = postMessage(t, apiSrv.URL, appID,
		`{"event_type":"order.created","payload":{"order_id":42}}`, "e2e-key")
	if status != http.StatusAccepted || decoded["created"] != false {
		t.Fatalf("replay: status = %d created = %v, want 202/false", status, decoded["created"])
	}
	time.Sleep(500 * time.Millisecond)
	if got := riverJobCount(t, st, msgID); got != jobsBefore {
		t.Errorf("river jobs after replay = %d, want %d (no new enqueue)", got, jobsBefore)
	}
	if rows := attempts(t, st, msgID, epID); len(rows) != 1 {
		t.Errorf("attempts after replay = %d, want still 1", len(rows))
	}
}
