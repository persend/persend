# ADR-0004: Retry policy — schedule, jitter, classification, exhaustion

- **Status:** Accepted
- **Date:** 2026-08-27

## Context

Failed deliveries must retry, but *how* matters: retry too eagerly and you
hammer a struggling endpoint (and burn attempts on permanent errors); retry
too politely and events arrive hours late. The policy needs to be fixed,
documented, and boring.

## Decision

### Schedule (8 attempts total)

| Attempt | Base delay | Cumulative (approx) |
|---|---|---|
| 1 | immediate | 0 |
| 2 | 5s | 5s |
| 3 | 30s | ~35s |
| 4 | 2m | ~2.5m |
| 5 | 10m | ~13m |
| 6 | 30m | ~43m |
| 7 | 2h | ~2h45m |
| 8 | 5h | ~7h45m |

### Full jitter

The actual delay is `random(0, base)`, not `base`. Reason: **thundering
herd**. If an endpoint is down for two minutes, hundreds of deliveries queue
up on the same schedule; with fixed delays they all fire at the same instant
the moment it recovers — and knock it over again. Full jitter spreads the
retry wave uniformly across the window. (Per the AWS Builders' Library
analysis, full jitter beats equal/decorrelated jitter for this workload
shape.)

### Classification

- **Retry:** transport errors (timeout, connection refused, DNS), `5xx`,
  `429` (respecting `Retry-After` when present, capped at 1h — honored via a
  snooze so a rate limit does not burn a retry attempt), `408`.
- **No retry:** any other `4xx` — that's an endpoint *configuration* problem
  (wrong URL, revoked auth), not a transient fault. Retrying a 404 eight
  times over 8 hours is a bug, not diligence. Also `3xx`: redirects are
  disabled on the delivery client; a receiver that redirects is misconfigured.

### Terminal states (per message × endpoint)

- `success` — a 2xx landed.
- `failed` — non-retryable failure; no retries scheduled.
- `exhausted` — all 8 attempts spent; this is the logical dead-letter queue.

### Redrive (DLQ)

`persend dlq redrive` enqueues a **fresh delivery cycle**: a new job whose
attempt numbering restarts at 1 with the full retry budget. A redrive is a
human decision to start over (the endpoint is presumably fixed), not a
continuation of the exhausted cycle — so continuing the old attempt counter
would be misleading. Attempt history keeps both cycles, ordered by
`attempted_at`; the status view reflects the latest outcome.

## Consequences

- (+) An endpoint outage under ~8 hours self-heals with zero operator action.
- (+) Permanent misconfigurations fail fast (1 attempt) and visibly.
- (−) `exhausted` events need an operator (or, later, an API) to redrive —
  intentional: after 8 attempts, silence is worse than a queue to look at.
- (−) A retryable failure's attempt row says `failed` while retries are still
  pending; only `success`/`exhausted` are unambiguous terminals in the view.
