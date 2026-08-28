// Package store is the PostgreSQL access layer: raw SQL over pgx v5, no ORM
// (see ADR-0003).
package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store wraps a pgx connection pool. All methods that take a pgx.Tx are meant
// to compose into a caller-owned transaction (transactional fan-out, ADR-0001).
type Store struct {
	Pool *pgxpool.Pool
}

// New opens a connection pool and verifies connectivity.
func New(ctx context.Context, databaseURL string) (*Store, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	// Delivery workers hold a connection for the duration of an HTTP attempt
	// (advisory-lock isolation, ADR-0005), so the pool must comfortably exceed
	// worker concurrency.
	if cfg.MaxConns < 20 {
		cfg.MaxConns = 20
	}
	cfg.HealthCheckPeriod = 30 * time.Second

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return &Store{Pool: pool}, nil
}

// Close releases the pool.
func (s *Store) Close() { s.Pool.Close() }

// Message is a row in the messages table.
type Message struct {
	ID             uuid.UUID
	ApplicationID  uuid.UUID
	EventType      string
	Payload        []byte
	IdempotencyKey *string
	CreatedAt      time.Time
}

// Endpoint is a row in the endpoints table, including circuit-breaker state.
type Endpoint struct {
	ID               uuid.UUID
	ApplicationID    uuid.UUID
	URL              string
	Secret           string
	EventTypes       []string
	Disabled         bool
	CBState          string
	CBOpenedAt       *time.Time
	ConsecutiveFails int
	CreatedAt        time.Time
}

// Attempt is a row in the append-only delivery_attempts table.
type Attempt struct {
	MessageID  uuid.UUID
	EndpointID uuid.UUID
	AttemptNo  int
	Status     string // success | failed | exhausted
	HTTPStatus *int
	ResponseMS *int
	Error      *string
}
