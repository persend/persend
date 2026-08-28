//go:build integration

package integration

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/persend/persend/internal/worker"
)

// TestIngestIdempotencyUnderConcurrency is the Week 1 proof: 20 goroutines
// POST the same message with the SAME Idempotency-Key at the same time.
// Every request must get 202 with the SAME message id, exactly one row may
// exist in the database, and exactly one delivery job may have been enqueued.
// This exercises both the race behaviour and the partial unique index.
func TestIngestIdempotencyUnderConcurrency(t *testing.T) {
	st := setupDB(t)
	riverClient := startRiver(t, st, worker.Config{InsertOnly: true})
	apiSrv := startAPI(t, st, riverClient)

	appID := createApp(t, st)
	createEndpoint(t, st, appID, "http://localhost:1/webhook", "whsec_bm90LXVzZWQtaW4tdGhpcy10ZXN0IQ==")

	const goroutines = 20
	const body = `{"event_type":"order.created","payload":{"order_id":42}}`

	type result struct {
		status int
		id     string
	}
	results := make([]result, goroutines)

	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start // maximize simultaneity
			status, decoded := postMessage(t, apiSrv.URL, appID, body, "stress-key")
			id, _ := decoded["id"].(string)
			results[i] = result{status: status, id: id}
		}(i)
	}
	close(start)
	wg.Wait()

	ids := map[string]bool{}
	for i, r := range results {
		if r.status != http.StatusAccepted {
			t.Errorf("request %d: status = %d, want 202", i, r.status)
		}
		ids[r.id] = true
	}
	if len(ids) != 1 {
		t.Fatalf("got %d distinct message ids across 20 concurrent requests, want exactly 1: %v", len(ids), ids)
	}

	var rowCount int
	if err := st.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM messages WHERE application_id = $1`, appID).Scan(&rowCount); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if rowCount != 1 {
		t.Fatalf("messages in db = %d, want exactly 1", rowCount)
	}

	var jobCount int
	if err := st.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM river_job WHERE kind = 'delivery'`).Scan(&jobCount); err != nil {
		t.Fatalf("count jobs: %v", err)
	}
	if jobCount != 1 {
		t.Fatalf("delivery jobs enqueued = %d, want exactly 1 (replays must not re-enqueue)", jobCount)
	}
}
