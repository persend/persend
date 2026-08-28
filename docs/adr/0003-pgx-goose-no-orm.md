# ADR-0003: pgx v5 with raw SQL + goose migrations — no ORM

- **Status:** Accepted
- **Date:** 2026-08-27

## Context

The store layer needs a Postgres driver, a query approach, and a migration
tool. The mainstream Go options: an ORM (GORM — my comfort zone from previous
work), a code generator (sqlc), or raw SQL over a driver (pgx). Migrations:
goose, golang-migrate, or ORM auto-migration.

## Decision

**pgx v5 with hand-written SQL**, and **goose** for migrations (plain SQL
files, embedded into the binary with `go:embed` so tests and tooling can
migrate programmatically).

Reasoning:

- **This is an infra product; SQL is the product.** Partial unique indexes
  for idempotency, `ON CONFLICT ... WHERE ... DO NOTHING`, advisory locks,
  `SKIP LOCKED` semantics underneath River, a `DISTINCT ON` status view —
  every core guarantee is a *specific* piece of SQL. An ORM's job is to hide
  exactly the things I need to control.
- **River requires pgx.** The job queue driver is `riverpgxv5`; transactional
  enqueue (`InsertTx`) composes with `pgx.Tx`. Using anything else for the
  store would mean two database access layers in one binary.
- **goose = plain SQL files.** Reviewable in a diff, no DSL, `-- +goose Up/
  Down` markers, and the same files run via CLI (dev) or embedded FS (tests).

## Alternatives considered

- **GORM:** I know it well, which is precisely why I know its failure mode
  here: the moment you need a partial index, a custom conflict target, or an
  advisory lock, you're writing raw SQL *through* GORM — all of the ceremony,
  none of the control. Auto-migration is also a non-starter for a product
  whose schema changes must be reviewable, ordered files.
- **sqlc:** genuinely attractive (typed queries, still raw SQL). Rejected for
  v1 only because the query surface is small (~15 queries) and one generator
  in the toolchain is one more thing to explain in a self-hosted product.
  Revisit when the query count grows past what hand-written scanning
  comfortably covers.
- **golang-migrate:** fine tool; goose won on plain-SQL ergonomics and the
  embedded-provider API used by the integration tests.

## Consequences

- (+) Every guarantee-critical query is visible, greppable, explainable.
- (+) One transaction type (`pgx.Tx`) shared by store and queue.
- (−) Hand-written `Scan` calls; a typo is a runtime error, not compile-time.
  Mitigated by integration tests hitting a real Postgres.
- (−) No lazy loading / relations sugar — not needed for this schema.
