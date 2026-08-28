// Package worker delivers webhooks: it works River jobs from the delivery
// queue, POSTs signed payloads to endpoints, records every attempt, and
// enforces per-endpoint isolation and circuit breaking (ADR-0004, ADR-0005).
package worker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"

	"github.com/persend/persend/internal/breaker"
	"github.com/persend/persend/internal/retry"
	"github.com/persend/persend/internal/sign"
	"github.com/persend/persend/internal/store"
)

// QueueDelivery is the River queue name for delivery jobs.
const QueueDelivery = "delivery"

// DeliveryArgs identifies one delivery: this message to this endpoint.
type DeliveryArgs struct {
	MessageID  uuid.UUID `json:"message_id"`
	EndpointID uuid.UUID `json:"endpoint_id"`
}

// Kind implements river.JobArgs.
func (DeliveryArgs) Kind() string { return "delivery" }

// InsertOpts routes delivery jobs to their queue. MaxAttempts intentionally
// stays on the client config so tests can shrink it.
func (DeliveryArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueDelivery}
}

// NewHTTPClient builds the delivery HTTP client: 15s total timeout, redirects
// disabled (webhook receivers don't redirect — a 3xx is a misconfigured
// endpoint, classified as a permanent failure), connections reused via the
// default transport.
func NewHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// envelope is the JSON body delivered to endpoints.
type envelope struct {
	ID        string          `json:"id"`
	EventType string          `json:"event_type"`
	Timestamp string          `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

// DeliveryWorker works delivery jobs.
type DeliveryWorker struct {
	river.WorkerDefaults[DeliveryArgs]

	Store   *store.Store
	Client  *http.Client
	Breaker breaker.Config
	Logger  *slog.Logger

	// Lock-contention backoff: snooze LockSnoozeMin + random(0, LockSnoozeJitter)
	// when another delivery to the same endpoint holds the advisory lock.
	// Production default 5s + 10s (ADR-0005); tests shrink it.
	LockSnoozeMin    time.Duration
	LockSnoozeJitter time.Duration
}

// Work performs one delivery attempt. The whole attempt runs inside a single
// transaction holding the per-endpoint advisory lock, so per-endpoint
// concurrency is exactly 1 and the attempt row + breaker state commit
// atomically. Breaker skips and lock contention snooze the job — River's
// JobSnooze does not increment the attempt count, so a skip never burns a
// retry attempt (ADR-0005).
func (w *DeliveryWorker) Work(ctx context.Context, job *river.Job[DeliveryArgs]) error {
	now := time.Now()

	tx, err := w.Store.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after commit

	locked, err := w.Store.TryLockEndpoint(ctx, tx, job.Args.EndpointID)
	if err != nil {
		return err
	}
	if !locked {
		// Another delivery to this endpoint is in flight; per-endpoint
		// concurrency = 1. Back off (jittered).
		return river.JobSnooze(w.LockSnoozeMin + rand.N(w.LockSnoozeJitter))
	}

	ep, err := w.Store.GetEndpointTx(ctx, tx, job.Args.EndpointID)
	if err != nil {
		return river.JobCancel(fmt.Errorf("endpoint %s: %w", job.Args.EndpointID, err))
	}
	if ep.Disabled {
		return river.JobCancel(fmt.Errorf("endpoint %s is disabled", ep.ID))
	}

	state := breaker.State{Status: ep.CBState, OpenedAt: ep.CBOpenedAt, ConsecutiveFails: ep.ConsecutiveFails}
	decision := w.Breaker.Decide(state, now)
	if decision.Action == breaker.Skip {
		wait := max(time.Until(decision.Until), time.Second) + rand.N(2*time.Second)
		w.Logger.Info("breaker open, skipping delivery",
			"endpoint_id", ep.ID, "message_id", job.Args.MessageID, "retry_in", wait)
		return river.JobSnooze(wait)
	}
	if decision.Action == breaker.Probe {
		state = breaker.Probing(state)
	}

	msg, err := w.Store.GetMessage(ctx, job.Args.MessageID)
	if err != nil {
		return river.JobCancel(fmt.Errorf("message %s: %w", job.Args.MessageID, err))
	}

	status, retryAfter, elapsed, attemptErr := w.attempt(ctx, msg, ep, now)
	outcome := retry.Classify(status, attemptErr)

	// Record the attempt and the new breaker state in the same transaction.
	rowStatus := "failed"
	exhausted := false
	switch outcome {
	case retry.Success:
		rowStatus = "success"
	case retry.Retry:
		if job.Attempt >= job.MaxAttempts {
			rowStatus = "exhausted" // final attempt: logical DLQ
			exhausted = true
		}
	}

	attempt := store.Attempt{
		MessageID:  msg.ID,
		EndpointID: ep.ID,
		AttemptNo:  job.Attempt,
		Status:     rowStatus,
	}
	if status > 0 {
		attempt.HTTPStatus = &status
	}
	ms := int(elapsed.Milliseconds())
	attempt.ResponseMS = &ms
	if attemptErr != nil {
		s := attemptErr.Error()
		attempt.Error = &s
	} else if outcome != retry.Success {
		s := fmt.Sprintf("http %d", status)
		attempt.Error = &s
	}
	if err := w.Store.InsertAttempt(ctx, tx, attempt); err != nil {
		return err
	}

	newState := w.Breaker.Record(state, outcome == retry.Success, now)
	if err := w.Store.UpdateEndpointBreaker(ctx, tx, ep.ID, newState.Status, newState.OpenedAt, newState.ConsecutiveFails); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit attempt: %w", err)
	}

	w.Logger.Info("delivery attempt",
		"message_id", msg.ID, "endpoint_id", ep.ID, "attempt", job.Attempt,
		"status", rowStatus, "http_status", status, "response_ms", ms)

	switch outcome {
	case retry.Success:
		return nil
	case retry.Fail:
		// Permanent (non-retryable) failure: endpoint config problem, not a
		// transient fault. The attempt row is the record; complete the job.
		return nil
	default:
		failure := attemptErr
		if failure == nil {
			failure = fmt.Errorf("http %d", status)
		}
		if exhausted {
			return fmt.Errorf("delivery exhausted after %d attempts: %w", job.Attempt, failure)
		}
		// 429 with Retry-After: honor the server's hint (capped) via snooze so
		// a rate limit doesn't burn retry attempts (ADR-0004).
		if status == http.StatusTooManyRequests {
			if d, ok := retry.ParseRetryAfter(retryAfter, now); ok {
				return river.JobSnooze(max(d, time.Second))
			}
		}
		return fmt.Errorf("delivery failed (attempt %d): %w", job.Attempt, failure)
	}
}

// attempt performs the signed HTTP POST and returns the response status (0 if
// the request never completed), the Retry-After header, elapsed time, and any
// transport error.
func (w *DeliveryWorker) attempt(ctx context.Context, msg store.Message, ep store.Endpoint, ts time.Time) (int, string, time.Duration, error) {
	body, err := json.Marshal(envelope{
		ID:        msg.ID.String(),
		EventType: msg.EventType,
		Timestamp: ts.UTC().Format(time.RFC3339),
		Data:      msg.Payload,
	})
	if err != nil {
		return 0, "", 0, fmt.Errorf("marshal envelope: %w", err)
	}

	sigHeader, err := sign.SignatureHeader(ep.Secret, msg.ID.String(), ts, body)
	if err != nil {
		return 0, "", 0, fmt.Errorf("sign payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.URL, bytes.NewReader(body))
	if err != nil {
		return 0, "", 0, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "persend/0.1")
	req.Header.Set("webhook-id", msg.ID.String())
	req.Header.Set("webhook-timestamp", strconv.FormatInt(ts.Unix(), 10))
	req.Header.Set("webhook-signature", sigHeader)

	start := time.Now()
	resp, err := w.Client.Do(req)
	elapsed := time.Since(start)
	if err != nil {
		return 0, "", elapsed, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, resp.Header.Get("Retry-After"), elapsed, nil
}
