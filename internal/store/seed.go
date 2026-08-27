package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// SeedResult carries the ids created (or found) by EnsureSeed.
type SeedResult struct {
	TenantID      uuid.UUID
	ApplicationID uuid.UUID
	EndpointID    uuid.UUID
	Secret        string
}

// EnsureSeed creates the dev tenant/application/endpoint if they don't exist
// yet. Idempotent: running it again returns the same rows. This is the
// stand-in "signup" until the management API ships (Month 2).
func (s *Store) EnsureSeed(ctx context.Context, endpointURL, secret string) (SeedResult, error) {
	var res SeedResult
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if err := upsertByName(ctx, tx,
			`SELECT id FROM tenants WHERE name = $1`,
			`INSERT INTO tenants (name) VALUES ($1) RETURNING id`,
			"dev-tenant", &res.TenantID); err != nil {
			return fmt.Errorf("seed tenant: %w", err)
		}

		err := tx.QueryRow(ctx,
			`SELECT id FROM applications WHERE tenant_id = $1 AND name = $2`,
			res.TenantID, "dev-app").Scan(&res.ApplicationID)
		if err == pgx.ErrNoRows {
			err = tx.QueryRow(ctx,
				`INSERT INTO applications (tenant_id, name) VALUES ($1, $2) RETURNING id`,
				res.TenantID, "dev-app").Scan(&res.ApplicationID)
		}
		if err != nil {
			return fmt.Errorf("seed application: %w", err)
		}

		err = tx.QueryRow(ctx,
			`SELECT id, secret FROM endpoints WHERE application_id = $1 AND url = $2`,
			res.ApplicationID, endpointURL).Scan(&res.EndpointID, &res.Secret)
		if err == pgx.ErrNoRows {
			res.Secret = secret
			err = tx.QueryRow(ctx,
				`INSERT INTO endpoints (application_id, url, secret) VALUES ($1, $2, $3) RETURNING id`,
				res.ApplicationID, endpointURL, secret).Scan(&res.EndpointID)
		}
		if err != nil {
			return fmt.Errorf("seed endpoint: %w", err)
		}
		return nil
	})
	return res, err
}

func upsertByName(ctx context.Context, tx pgx.Tx, selectSQL, insertSQL, name string, id *uuid.UUID) error {
	err := tx.QueryRow(ctx, selectSQL, name).Scan(id)
	if err == pgx.ErrNoRows {
		err = tx.QueryRow(ctx, insertSQL, name).Scan(id)
	}
	return err
}
