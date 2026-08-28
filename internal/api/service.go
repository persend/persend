package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/persend/persend/internal/store"
	"github.com/persend/persend/internal/worker"
)

// ErrAppNotFound is returned by Ingest for an unknown application id.
var ErrAppNotFound = errors.New("application not found")

// Ingestor accepts a message and fans out its delivery jobs. The handler
// depends on this interface so validation and error mapping are unit-testable
// without a database.
type Ingestor interface {
	Ingest(ctx context.Context, appID uuid.UUID, eventType string, payload json.RawMessage, idemKey *string) (store.Message, bool, error)
}

// Service is the production Ingestor: message insert and per-endpoint job
// enqueue commit in ONE transaction (ADR-0001, ADR-0002). Crash anywhere and
// either everything committed or nothing did — no "event saved but job lost".
type Service struct {
	Store *store.Store
	River *river.Client[pgx.Tx]
}

// Ingest stores the message and, when it is new, enqueues one delivery job per
// subscribed endpoint. An idempotent replay (created=false) enqueues nothing.
func (s *Service) Ingest(ctx context.Context, appID uuid.UUID, eventType string, payload json.RawMessage, idemKey *string) (store.Message, bool, error) {
	exists, err := s.Store.AppExists(ctx, appID)
	if err != nil {
		return store.Message{}, false, err
	}
	if !exists {
		return store.Message{}, false, ErrAppNotFound
	}

	var (
		msg     store.Message
		created bool
	)
	err = pgx.BeginFunc(ctx, s.Store.Pool, func(tx pgx.Tx) error {
		var err error
		msg, created, err = s.Store.CreateMessage(ctx, tx, appID, eventType, payload, idemKey)
		if err != nil {
			return err
		}
		if !created {
			return nil // replay: jobs were enqueued when the message was first accepted
		}

		endpoints, err := s.Store.ListEndpointsForEvent(ctx, tx, appID, eventType)
		if err != nil {
			return err
		}
		for _, ep := range endpoints {
			if _, err := s.River.InsertTx(ctx, tx, worker.DeliveryArgs{
				MessageID:  msg.ID,
				EndpointID: ep.ID,
			}, nil); err != nil {
				return fmt.Errorf("enqueue delivery for endpoint %s: %w", ep.ID, err)
			}
		}
		return nil
	})
	if err != nil {
		return store.Message{}, false, err
	}
	return msg, created, nil
}
