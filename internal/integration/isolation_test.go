//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
)

// TestSlowEndpointDoesNotBlockOthers is the isolation proof: endpoint A hangs
// for 5s per request while endpoint B is fast. 10 messages fan out to both.
// All 10 deliveries to B must succeed within 3 seconds WHILE A is still stuck
// — no head-of-line blocking across endpoints.
func TestSlowEndpointDoesNotBlockOthers(t *testing.T) {
	st := setupDB(t)
	riverClient := startRiver(t, st, fastConfig())
	apiSrv := startAPI(t, st, riverClient)
	secret := newSecret(t)
	_, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	epA := createEndpoint(t, st, appID, recSrv.URL+"/webhook?delay=5s", secret)
	epB := createEndpoint(t, st, appID, recSrv.URL+"/webhook?delay=5ms", secret)

	for i := 0; i < 10; i++ {
		body := fmt.Sprintf(`{"event_type":"order.created","payload":{"n":%d}}`, i)
		if status, _ := postMessage(t, apiSrv.URL, appID, body, ""); status != http.StatusAccepted {
			t.Fatalf("ingest %d: status = %d", i, status)
		}
	}

	waitFor(t, 3*time.Second, "all 10 deliveries to fast endpoint B", func() bool {
		return countSuccesses(t, st, epB) == 10
	})

	// B is fully delivered inside 3s — A must still be hanging on its first
	// request (5s delay, per-endpoint concurrency 1).
	if got := countSuccesses(t, st, epA); got != 0 {
		t.Fatalf("slow endpoint A already has %d successes — it should still be in flight", got)
	}
}

// TestBreakerFullCycle drives the whole circuit: 5 consecutive failures trip
// it open (skips create NO attempt rows and burn NO retry attempts), the
// cooldown expires, the half-open probe hits a recovered receiver, and the
// circuit closes.
func TestBreakerFullCycle(t *testing.T) {
	st := setupDB(t)
	cfg := fastConfig() // breaker: threshold 5, cooldown 1.5s
	riverClient := startRiver(t, st, cfg)
	apiSrv := startAPI(t, st, riverClient)
	secret := newSecret(t)
	_, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	// flaky=5: attempts 1-5 fail (tripping the breaker at 5 consecutive
	// fails); the post-cooldown probe is attempt 6 → 200.
	epID := createEndpoint(t, st, appID, recSrv.URL+"/webhook?flaky=5", secret)

	status, decoded := postMessage(t, apiSrv.URL, appID,
		`{"event_type":"order.created","payload":{"n":1}}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("ingest status = %d", status)
	}
	msgID := uuid.MustParse(decoded["id"].(string))

	waitFor(t, 15*time.Second, "breaker to trip open after 5 fails", func() bool {
		state, _ := endpointBreaker(t, st, epID)
		return state == "open"
	})
	if got := len(attempts(t, st, msgID, epID)); got != 5 {
		t.Fatalf("attempts at trip = %d, want 5", got)
	}

	// While open, due jobs are SKIPPED: no new attempt rows appear.
	time.Sleep(400 * time.Millisecond)
	if got := len(attempts(t, st, msgID, epID)); got != 5 {
		t.Fatalf("attempts during open cooldown = %d, want still 5 (skip ≠ attempt)", got)
	}

	// Cooldown expires → half-open probe → receiver recovered → closed.
	waitFor(t, 20*time.Second, "probe to succeed and close the circuit", func() bool {
		rows := attempts(t, st, msgID, epID)
		state, fails := endpointBreaker(t, st, epID)
		return len(rows) == 6 && rows[5].Status == "success" &&
			state == "closed" && fails == 0
	})

	rows := attempts(t, st, msgID, epID)
	if rows[5].AttemptNo != 6 {
		t.Errorf("probe attempt_no = %d, want 6 (skips burned no attempts)", rows[5].AttemptNo)
	}
}
