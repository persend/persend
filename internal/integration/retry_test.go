//go:build integration

package integration

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/persend/persend/internal/worker"
)

func ingestOne(t *testing.T, apiURL string, appID uuid.UUID) uuid.UUID {
	t.Helper()
	status, decoded := postMessage(t, apiURL, appID,
		`{"event_type":"order.created","payload":{"n":1}}`, "")
	if status != http.StatusAccepted {
		t.Fatalf("ingest status = %d, want 202", status)
	}
	return uuid.MustParse(decoded["id"].(string))
}

// TestRetryFlakyEndpoint: an endpoint that fails twice then recovers must see
// exactly 3 attempts — failed, failed, success — with increasing timestamps.
func TestRetryFlakyEndpoint(t *testing.T) {
	st := setupDB(t)
	riverClient := startRiver(t, st, fastConfig())
	apiSrv := startAPI(t, st, riverClient)
	secret := newSecret(t)
	_, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	epID := createEndpoint(t, st, appID, recSrv.URL+"/webhook?flaky=2", secret)
	msgID := ingestOne(t, apiSrv.URL, appID)

	waitFor(t, 15*time.Second, "delivery to succeed after 2 failures", func() bool {
		rows := attempts(t, st, msgID, epID)
		return len(rows) == 3 && rows[2].Status == "success"
	})

	rows := attempts(t, st, msgID, epID)
	if len(rows) != 3 {
		t.Fatalf("attempts = %d, want exactly 3", len(rows))
	}
	wantStatuses := []string{"failed", "failed", "success"}
	for i, row := range rows {
		if row.Status != wantStatuses[i] {
			t.Errorf("attempt %d status = %s, want %s", i+1, row.Status, wantStatuses[i])
		}
		if row.AttemptNo != i+1 {
			t.Errorf("attempt %d attempt_no = %d, want %d", i+1, row.AttemptNo, i+1)
		}
		if i > 0 && !rows[i].AttemptedAt.After(rows[i-1].AttemptedAt) {
			t.Errorf("attempt %d timestamp %v not after attempt %d timestamp %v",
				i+1, rows[i].AttemptedAt, i, rows[i-1].AttemptedAt)
		}
	}
}

// TestNonRetryable404: a 4xx (other than 408/429) is an endpoint config
// problem — exactly one attempt, status failed, and no retries ever.
func TestNonRetryable404(t *testing.T) {
	st := setupDB(t)
	riverClient := startRiver(t, st, fastConfig())
	apiSrv := startAPI(t, st, riverClient)
	secret := newSecret(t)
	_, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	epID := createEndpoint(t, st, appID, recSrv.URL+"/webhook?status=404", secret)
	msgID := ingestOne(t, apiSrv.URL, appID)

	waitFor(t, 10*time.Second, "the single 404 attempt", func() bool {
		return len(attempts(t, st, msgID, epID)) == 1
	})

	// Give the pipeline room to (wrongly) retry, then confirm it did not.
	time.Sleep(700 * time.Millisecond)
	rows := attempts(t, st, msgID, epID)
	if len(rows) != 1 {
		t.Fatalf("attempts = %d, want exactly 1 (4xx must not retry)", len(rows))
	}
	if rows[0].Status != "failed" {
		t.Errorf("status = %s, want failed (terminal non-retryable)", rows[0].Status)
	}
	if rows[0].HTTPStatus == nil || *rows[0].HTTPStatus != http.StatusNotFound {
		t.Errorf("http_status = %v, want 404", rows[0].HTTPStatus)
	}
}

// TestExhaustionDLQAndRedrive: with MaxAttempts=3 against an endpoint that
// fails 3 times, the last attempt lands as 'exhausted' and shows up in the
// DLQ. A redrive (fresh job) then succeeds because the endpoint recovered,
// clearing it from the DLQ view.
func TestExhaustionDLQAndRedrive(t *testing.T) {
	st := setupDB(t)
	cfg := fastConfig()
	cfg.MaxAttempts = 3
	riverClient := startRiver(t, st, cfg)
	apiSrv := startAPI(t, st, riverClient)
	secret := newSecret(t)
	_, recSrv := startReceiver(t, secret)

	appID := createApp(t, st)
	// flaky=3: attempts 1-3 fail (exhausting the budget), attempt 4 — the
	// redrive — gets 200.
	epID := createEndpoint(t, st, appID, recSrv.URL+"/webhook?flaky=3", secret)
	msgID := ingestOne(t, apiSrv.URL, appID)

	waitFor(t, 15*time.Second, "delivery to exhaust", func() bool {
		rows := attempts(t, st, msgID, epID)
		return len(rows) == 3 && rows[2].Status == "exhausted"
	})

	items, err := st.ListExhausted(t.Context())
	if err != nil {
		t.Fatalf("dlq list: %v", err)
	}
	if len(items) != 1 || items[0].MessageID != msgID || items[0].EndpointID != epID {
		t.Fatalf("dlq = %+v, want exactly the exhausted delivery", items)
	}

	// Redrive: enqueue a fresh delivery job (what `persend dlq redrive` does).
	if _, err := riverClient.Insert(t.Context(),
		worker.DeliveryArgs{MessageID: msgID, EndpointID: epID}, nil); err != nil {
		t.Fatalf("redrive insert: %v", err)
	}

	waitFor(t, 10*time.Second, "redriven delivery to succeed", func() bool {
		rows := attempts(t, st, msgID, epID)
		return len(rows) == 4 && rows[3].Status == "success"
	})

	items, err = st.ListExhausted(t.Context())
	if err != nil {
		t.Fatalf("dlq list after redrive: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("dlq after successful redrive = %+v, want empty", items)
	}
}
