//go:build integration

// Package integration holds tests that need a real PostgreSQL
// (TEST_DATABASE_URL). Run via `make test-integration`.
package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"github.com/persend/persend/internal/api"
	"github.com/persend/persend/internal/breaker"
	"github.com/persend/persend/internal/receiver"
	"github.com/persend/persend/internal/sign"
	"github.com/persend/persend/internal/store"
	"github.com/persend/persend/internal/worker"
	"github.com/persend/persend/migrations"
)

const testDatabaseURL = "postgres://persend:persend@localhost:5432/persend_test?sslmode=disable"

func databaseURL(t *testing.T) string {
	t.Helper()
	if v := os.Getenv("TEST_DATABASE_URL"); v != "" {
		return v
	}
	return testDatabaseURL
}

var migrateOnce sync.Once

// setupDB migrates the test database (once per process) and truncates all
// tables so each test starts clean.
func setupDB(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	url := databaseURL(t)

	st, err := store.New(ctx, url)
	if err != nil {
		t.Fatalf("connect test database (is docker-compose postgres up, with persend_test created?): %v", err)
	}
	t.Cleanup(st.Close)

	migrateOnce.Do(func() {
		db, err := sql.Open("pgx", url)
		if err != nil {
			t.Fatalf("open sql db: %v", err)
		}
		defer db.Close()
		provider, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS)
		if err != nil {
			t.Fatalf("goose provider: %v", err)
		}
		if _, err := provider.Up(ctx); err != nil {
			t.Fatalf("goose up: %v", err)
		}
		migrator, err := rivermigrate.New(riverpgxv5.New(st.Pool), nil)
		if err != nil {
			t.Fatalf("river migrator: %v", err)
		}
		if _, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
			t.Fatalf("river migrate: %v", err)
		}
	})

	for _, q := range []string{
		`TRUNCATE delivery_attempts, messages, endpoints, applications, tenants CASCADE`,
		`TRUNCATE river_job`,
	} {
		if _, err := st.Pool.Exec(ctx, q); err != nil {
			t.Fatalf("truncate: %v", err)
		}
	}
	return st
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fastConfig shrinks all pipeline timings so retry/breaker cycles run in
// milliseconds instead of hours.
func fastConfig() worker.Config {
	return worker.Config{
		RetryScale:        0.002, // 5s → 10ms, ..., 30m → 3.6s
		FetchPollInterval: 100 * time.Millisecond,
		LockSnoozeMin:     30 * time.Millisecond,
		LockSnoozeJitter:  50 * time.Millisecond,
		Breaker: breaker.Config{
			Threshold:    5,
			BaseCooldown: 1500 * time.Millisecond,
			MaxCooldown:  4 * time.Second,
		},
	}
}

// startRiver builds and starts a River client working the delivery queue.
func startRiver(t *testing.T, st *store.Store, cfg worker.Config) *river.Client[pgx.Tx] {
	t.Helper()
	client, err := worker.NewRiverClient(st.Pool, st, discardLogger(), cfg)
	if err != nil {
		t.Fatalf("river client: %v", err)
	}
	if !cfg.InsertOnly {
		if err := client.Start(context.Background()); err != nil {
			t.Fatalf("river start: %v", err)
		}
		t.Cleanup(func() {
			stopCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := client.Stop(stopCtx); err != nil {
				t.Logf("river stop: %v", err)
			}
		})
	}
	return client
}

// startAPI serves the real router + service over httptest.
func startAPI(t *testing.T, st *store.Store, rc *river.Client[pgx.Tx]) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(api.NewRouter(discardLogger(), &api.Service{Store: st, River: rc}))
	t.Cleanup(srv.Close)
	return srv
}

// startReceiver serves a fault-injectable webhook sink; endpoint URLs append
// query params (?flaky=2 etc.) to its /webhook path.
func startReceiver(t *testing.T, secret string) (*receiver.Receiver, *httptest.Server) {
	t.Helper()
	rc := receiver.New(secret, discardLogger())
	srv := httptest.NewServer(rc.Handler())
	t.Cleanup(srv.Close)
	return rc, srv
}

func newSecret(t *testing.T) string {
	t.Helper()
	s, err := sign.GenerateSecret()
	if err != nil {
		t.Fatalf("generate secret: %v", err)
	}
	return s
}

// createApp inserts a tenant + application and returns the application id.
func createApp(t *testing.T, st *store.Store) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	var tenantID, appID uuid.UUID
	if err := st.Pool.QueryRow(ctx,
		`INSERT INTO tenants (name) VALUES ('t-test') RETURNING id`).Scan(&tenantID); err != nil {
		t.Fatalf("insert tenant: %v", err)
	}
	if err := st.Pool.QueryRow(ctx,
		`INSERT INTO applications (tenant_id, name) VALUES ($1, 'app-test') RETURNING id`,
		tenantID).Scan(&appID); err != nil {
		t.Fatalf("insert application: %v", err)
	}
	return appID
}

// createEndpoint inserts an endpoint subscribed to all events.
func createEndpoint(t *testing.T, st *store.Store, appID uuid.UUID, url, secret string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := st.Pool.QueryRow(context.Background(),
		`INSERT INTO endpoints (application_id, url, secret) VALUES ($1, $2, $3) RETURNING id`,
		appID, url, secret).Scan(&id); err != nil {
		t.Fatalf("insert endpoint: %v", err)
	}
	return id
}

// postMessage POSTs to the ingest API and returns (status, decoded body).
func postMessage(t *testing.T, apiURL string, appID uuid.UUID, body string, idemKey string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost,
		apiURL+"/v1/applications/"+appID.String()+"/messages", bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if idemKey != "" {
		req.Header.Set("Idempotency-Key", idemKey)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("post message: %v", err)
	}
	defer resp.Body.Close()
	var decoded map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return resp.StatusCode, decoded
}

type attemptRow struct {
	AttemptNo   int
	Status      string
	HTTPStatus  *int
	ResponseMS  *int
	Error       *string
	AttemptedAt time.Time
}

// attempts returns the delivery_attempts rows for a (message, endpoint) pair
// in attempted order.
func attempts(t *testing.T, st *store.Store, msgID, epID uuid.UUID) []attemptRow {
	t.Helper()
	rows, err := st.Pool.Query(context.Background(), `
		SELECT attempt_no, status, http_status, response_ms, error, attempted_at
		FROM delivery_attempts
		WHERE message_id = $1 AND endpoint_id = $2
		ORDER BY attempted_at, id`, msgID, epID)
	if err != nil {
		t.Fatalf("query attempts: %v", err)
	}
	defer rows.Close()
	var out []attemptRow
	for rows.Next() {
		var a attemptRow
		if err := rows.Scan(&a.AttemptNo, &a.Status, &a.HTTPStatus, &a.ResponseMS, &a.Error, &a.AttemptedAt); err != nil {
			t.Fatalf("scan attempt: %v", err)
		}
		out = append(out, a)
	}
	return out
}

// countSuccesses counts success attempts recorded for an endpoint.
func countSuccesses(t *testing.T, st *store.Store, epID uuid.UUID) int {
	t.Helper()
	var n int
	if err := st.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM delivery_attempts WHERE endpoint_id = $1 AND status = 'success'`,
		epID).Scan(&n); err != nil {
		t.Fatalf("count successes: %v", err)
	}
	return n
}

// riverJobCount counts delivery jobs enqueued for a message.
func riverJobCount(t *testing.T, st *store.Store, msgID uuid.UUID) int {
	t.Helper()
	var n int
	if err := st.Pool.QueryRow(context.Background(),
		`SELECT count(*) FROM river_job WHERE kind = 'delivery' AND args->>'message_id' = $1`,
		msgID.String()).Scan(&n); err != nil {
		t.Fatalf("count river jobs: %v", err)
	}
	return n
}

// endpointBreaker reads (cb_state, consecutive_fails) for an endpoint.
func endpointBreaker(t *testing.T, st *store.Store, epID uuid.UUID) (string, int) {
	t.Helper()
	var state string
	var fails int
	if err := st.Pool.QueryRow(context.Background(),
		`SELECT cb_state, consecutive_fails FROM endpoints WHERE id = $1`,
		epID).Scan(&state, &fails); err != nil {
		t.Fatalf("read breaker state: %v", err)
	}
	return state, fails
}

// waitFor polls cond every 50ms until it's true or the timeout expires.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}
