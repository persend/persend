package store

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// DLQItem is one exhausted delivery: retries ran out for this
// (message, endpoint) pair and it now sits in the logical dead-letter queue.
type DLQItem struct {
	MessageID   uuid.UUID
	EndpointID  uuid.UUID
	EndpointURL string
	EventType   string
	AttemptNo   int
	LastError   *string
	AttemptedAt time.Time
}

// ListExhausted returns deliveries whose latest attempt is 'exhausted'
// (v_delivery_status = latest attempt per message/endpoint pair).
func (s *Store) ListExhausted(ctx context.Context) ([]DLQItem, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT v.message_id, v.endpoint_id, e.url, m.event_type,
		       v.attempt_no, v.error, v.attempted_at
		FROM v_delivery_status v
		JOIN endpoints e ON e.id = v.endpoint_id
		JOIN messages  m ON m.id = v.message_id
		WHERE v.status = 'exhausted'
		ORDER BY v.attempted_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("list exhausted: %w", err)
	}
	defer rows.Close()

	var items []DLQItem
	for rows.Next() {
		var it DLQItem
		if err := rows.Scan(&it.MessageID, &it.EndpointID, &it.EndpointURL, &it.EventType,
			&it.AttemptNo, &it.LastError, &it.AttemptedAt); err != nil {
			return nil, fmt.Errorf("scan dlq item: %w", err)
		}
		items = append(items, it)
	}
	return items, rows.Err()
}
