# Persend

> Send once. Delivered, guaranteed.

Persend is a self-hostable, open-source webhook delivery platform — the delivery
guarantees of Stripe or Shopify webhooks, as a single Go binary backed by PostgreSQL.

**Status: 🚧 Week 0 — building in public.**

## Planned guarantees (v1)

- **At-least-once delivery** — every accepted event is delivered or lands in the
  dead-letter queue. Nothing is silently lost.
- **Per-endpoint isolation** — one slow or dead endpoint never blocks others
  (per-endpoint circuit breakers + multi-tenant fairness).
- **Retries** with exponential backoff + jitter.
- **HMAC-SHA256 signatures** per the [Standard Webhooks](https://www.standardwebhooks.com/)
  spec, with timestamp-based replay protection.
- **Replay from history** — re-deliver any message, any time range.
- Target: **p99 ingest < 50ms** (benchmarks will be published with full methodology).

## Architecture (v1)

Ingest API (Go) → PostgreSQL (source of truth + job queue via River) →
delivery workers → your endpoints.

Why Postgres-first and not Kafka? See
[ADR-0001](docs/adr/0001-language-and-queue-choice.md) — including the exact
metrics that would trigger a migration.

## What I'm deliberately NOT building in v1

Payload transformations, no-code connectors, strict-FIFO-by-default delivery,
and Kubernetes operators. Each "no" is (or will be) documented as an ADR.

## License

MIT
