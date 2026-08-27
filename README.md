# Persend

> Send once. Delivered, guaranteed.

Persend is a self-hostable, open-source webhook delivery platform — the delivery
guarantees of Stripe or Shopify webhooks, as a single Go binary backed by PostgreSQL.

**Status: 🚧 Month 1 complete — building in public.** Ingest → transactional
fan-out → signed delivery → retries with backoff+jitter → per-endpoint
isolation + circuit breaker → DLQ with redrive. All of it chaos-tested
(`kill -9` the worker mid-flight: zero loss, duplicates observed and
documented — see [failure modes](docs/failure-modes.md)).

## Guarantees (v1)

- ✅ **At-least-once delivery** — every accepted event is delivered or lands in the
  dead-letter queue. Nothing is silently lost. Duplicates are possible by design —
  consumers dedupe on `webhook-id` ([ADR-0002](docs/adr/0002-delivery-semantics.md)).
- ✅ **Idempotent ingest** — same `Idempotency-Key` → same message, exactly once,
  even under 20 concurrent duplicate requests (integration-tested).
- ✅ **Retries** with exponential backoff + full jitter: 8 attempts over ~7h45m,
  4xx fails fast, `Retry-After` honored ([ADR-0004](docs/adr/0004-retry-policy.md)).
- ✅ **Per-endpoint isolation** — one slow or dead endpoint never blocks others:
  per-endpoint circuit breakers + advisory-lock concurrency control
  ([ADR-0005](docs/adr/0005-isolation-circuit-breaker.md)).
- ✅ **HMAC-SHA256 signatures** per the [Standard Webhooks](https://www.standardwebhooks.com/)
  spec, with timestamp-based replay protection ([verify guide](docs/verify-signatures.md)).
- 🔶 **Replay from history** — DLQ redrive CLI shipped; replay API (any message,
  any time range) lands in Month 2.
- ⏳ Target: **p99 ingest < 50ms** (benchmarks will be published with full methodology).

## Architecture (v1)

Ingest API (Go) → PostgreSQL (source of truth + job queue via River) →
delivery workers → your endpoints.

Why Postgres-first and not Kafka? See
[ADR-0001](docs/adr/0001-language-and-queue-choice.md) — including the exact
metrics that would trigger a migration.

## Quickstart

```bash
git clone https://github.com/persend/persend && cd persend
go install github.com/pressly/goose/v3/cmd/goose@latest
go install github.com/riverqueue/river/cmd/river@latest
make docker-up        # postgres 17 in docker
make migrate-up       # app schema + river queue tables
make seed             # dev tenant/app/endpoint — prints ids + a ready curl
make receiver         # terminal 1: signature-verifying test receiver :9090
make run              # terminal 2: API + delivery workers :8080
# terminal 3: paste the curl that `make seed` printed → watch the receiver
# log a signed, verified delivery. POST it twice: same id, created:false.
```

`make test` (unit) · `make test-integration` (needs a `persend_test` database)
· `scripts/chaos-kill.sh` (kill the worker mid-flight, verify zero loss).

## Known limitations (v1, deliberate)

- **No authentication on the API yet** — management API + auth land in
  Month 2. Do not expose the ingest port publicly until then.
- Endpoint secrets are stored plaintext in Postgres (encrypt-at-rest is a v2
  ADR).
- Single binary runs API + workers together; the split is a v2 concern.

## What I'm deliberately NOT building in v1

Payload transformations, no-code connectors, strict-FIFO-by-default delivery,
and Kubernetes operators. Each "no" is (or will be) documented as an ADR.

## License

MIT
