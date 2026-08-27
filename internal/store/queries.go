package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// AppExists reports whether an application row exists.
func (s *Store) AppExists(ctx context.Context, appID uuid.UUID) (bool, error) {
	var exists bool
	err := s.Pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM applications WHERE id = $1)`, appID).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("app exists: %w", err)
	}
	return exists, nil
}

// CreateMessage inserts a message inside the caller's transaction. When an
// idempotency key is given and a message with the same (application, key)
// already exists, the existing row is returned with created=false — same id,
// no new row (partial unique index ux_messages_idem).
func (s *Store) CreateMessage(ctx context.Context, tx pgx.Tx, appID uuid.UUID, eventType string, payload []byte, idemKey *string) (Message, bool, error) {
	m := Message{ApplicationID: appID, EventType: eventType, Payload: payload, IdempotencyKey: idemKey}

	err := tx.QueryRow(ctx, `
		INSERT INTO messages (application_id, event_type, payload, idempotency_key)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (application_id, idempotency_key) WHERE idempotency_key IS NOT NULL
		DO NOTHING
		RETURNING id, created_at`,
		appID, eventType, payload, idemKey).Scan(&m.ID, &m.CreatedAt)
	if err == nil {
		return m, true, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Message{}, false, fmt.Errorf("insert message: %w", err)
	}

	// Conflict: fetch the existing message for this idempotency key.
	err = tx.QueryRow(ctx, `
		SELECT id, event_type, payload, created_at
		FROM messages
		WHERE application_id = $1 AND idempotency_key = $2`,
		appID, *idemKey).Scan(&m.ID, &m.EventType, &m.Payload, &m.CreatedAt)
	if err != nil {
		return Message{}, false, fmt.Errorf("select existing message: %w", err)
	}
	return m, false, nil
}

// GetMessage fetches a message by id.
func (s *Store) GetMessage(ctx context.Context, id uuid.UUID) (Message, error) {
	var m Message
	err := s.Pool.QueryRow(ctx, `
		SELECT id, application_id, event_type, payload, idempotency_key, created_at
		FROM messages WHERE id = $1`, id).
		Scan(&m.ID, &m.ApplicationID, &m.EventType, &m.Payload, &m.IdempotencyKey, &m.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, fmt.Errorf("get message: %w", err)
	}
	return m, nil
}

const endpointColumns = `id, application_id, url, secret, event_types, disabled,
	cb_state, cb_opened_at, consecutive_fails, created_at`

func scanEndpoint(row pgx.Row) (Endpoint, error) {
	var e Endpoint
	err := row.Scan(&e.ID, &e.ApplicationID, &e.URL, &e.Secret, &e.EventTypes, &e.Disabled,
		&e.CBState, &e.CBOpenedAt, &e.ConsecutiveFails, &e.CreatedAt)
	return e, err
}

// ListEndpointsForEvent returns the enabled endpoints of an application that
// subscribe to the event type (empty event_types = subscribe to everything).
// Runs inside the caller's transaction so fan-out enqueue sees the same snapshot.
func (s *Store) ListEndpointsForEvent(ctx context.Context, tx pgx.Tx, appID uuid.UUID, eventType string) ([]Endpoint, error) {
	rows, err := tx.Query(ctx, `
		SELECT `+endpointColumns+`
		FROM endpoints
		WHERE application_id = $1
		  AND NOT disabled
		  AND (event_types = '{}' OR $2 = ANY(event_types))
		ORDER BY created_at`, appID, eventType)
	if err != nil {
		return nil, fmt.Errorf("list endpoints: %w", err)
	}
	defer rows.Close()

	var eps []Endpoint
	for rows.Next() {
		e, err := scanEndpoint(rows)
		if err != nil {
			return nil, fmt.Errorf("scan endpoint: %w", err)
		}
		eps = append(eps, e)
	}
	return eps, rows.Err()
}

// GetEndpoint fetches an endpoint by id.
func (s *Store) GetEndpoint(ctx context.Context, id uuid.UUID) (Endpoint, error) {
	e, err := scanEndpoint(s.Pool.QueryRow(ctx,
		`SELECT `+endpointColumns+` FROM endpoints WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, ErrNotFound
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("get endpoint: %w", err)
	}
	return e, nil
}

// GetEndpointTx fetches an endpoint inside a transaction (delivery worker path;
// the per-endpoint advisory lock already serializes writers).
func (s *Store) GetEndpointTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (Endpoint, error) {
	e, err := scanEndpoint(tx.QueryRow(ctx,
		`SELECT `+endpointColumns+` FROM endpoints WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Endpoint{}, ErrNotFound
	}
	if err != nil {
		return Endpoint{}, fmt.Errorf("get endpoint: %w", err)
	}
	return e, nil
}

// TryLockEndpoint takes the transaction-scoped advisory lock that enforces
// per-endpoint delivery concurrency = 1 (ADR-0005). Released on tx end.
func (s *Store) TryLockEndpoint(ctx context.Context, tx pgx.Tx, id uuid.UUID) (bool, error) {
	var got bool
	err := tx.QueryRow(ctx,
		`SELECT pg_try_advisory_xact_lock(hashtext($1::text))`, id).Scan(&got)
	if err != nil {
		return false, fmt.Errorf("advisory lock: %w", err)
	}
	return got, nil
}

// InsertAttempt appends a delivery attempt row inside the caller's transaction.
func (s *Store) InsertAttempt(ctx context.Context, tx pgx.Tx, a Attempt) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO delivery_attempts
			(message_id, endpoint_id, attempt_no, status, http_status, response_ms, error)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		a.MessageID, a.EndpointID, a.AttemptNo, a.Status, a.HTTPStatus, a.ResponseMS, a.Error)
	if err != nil {
		return fmt.Errorf("insert attempt: %w", err)
	}
	return nil
}

// UpdateEndpointBreaker persists circuit-breaker state inside the caller's
// transaction (same tx as the attempt row, so state and history stay consistent).
func (s *Store) UpdateEndpointBreaker(ctx context.Context, tx pgx.Tx, id uuid.UUID, state string, openedAt *time.Time, consecutiveFails int) error {
	_, err := tx.Exec(ctx, `
		UPDATE endpoints
		SET cb_state = $2, cb_opened_at = $3, consecutive_fails = $4
		WHERE id = $1`,
		id, state, openedAt, consecutiveFails)
	if err != nil {
		return fmt.Errorf("update breaker: %w", err)
	}
	return nil
}
