# Roadmap

Building in public — weekly updates. ✅ = shipped and tested.

## Month 1 — the delivery core ✅

- ✅ **Week 1 — Schema + ingest:** full schema (tenants → applications →
  endpoints, messages, append-only delivery_attempts), goose migrations,
  pgx store layer, `POST /v1/applications/{id}/messages` with
  `Idempotency-Key` (proven under 20 concurrent duplicates).
- ✅ **Week 2 — Delivery pipeline:** River job queue with transactional
  fan-out (message + jobs commit in ONE transaction), delivery worker,
  HMAC-SHA256 signing per Standard Webhooks, fault-injecting test receiver,
  end-to-end happy-path test.
- ✅ **Week 3 — Retry state machine:** backoff schedule with full jitter
  (8 attempts / ~7h45m), retryable-vs-permanent classification, exhaustion →
  logical DLQ, `persend dlq list` + `persend dlq redrive`.
- ✅ **Week 4 — Isolation + chaos:** per-endpoint circuit breaker
  (5 fails → open, doubling cooldown, single-probe half-open), advisory-lock
  per-endpoint concurrency, head-of-line-blocking test, `kill -9` chaos
  script — zero loss, duplicates observed and documented.

## Month 2 — operate it like a product

1. Management API + authentication (tenants/apps/endpoints CRUD, API keys)
2. Replay API — re-deliver any message or time range
3. Prometheus metrics + OpenTelemetry traces
4. Live deployment + public status page
5. Benchmarks with published methodology (k6): the p99 < 50ms claim
6. Differentiators: SSRF-safe egress, signing-key rotation

## Later / v2

- Encrypt endpoint secrets at rest
- API/worker process split, horizontal workers
- Per-endpoint rate limits & fairness beyond concurrency=1
- Broker migration triggers per ADR-0001 (only if the metrics say so)
