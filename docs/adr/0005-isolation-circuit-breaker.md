# ADR-0005: Per-endpoint isolation + circuit breaker

- **Status:** Accepted
- **Date:** 2026-08-27

## Context

One slow or dead endpoint must never delay deliveries to healthy endpoints
(head-of-line blocking), and a clearly-down endpoint shouldn't eat a full
15s timeout per due job. Persend needs per-endpoint isolation and a circuit
breaker, with state that survives worker restarts.

## Decision

### Per-endpoint concurrency = 1, via Postgres advisory locks

Before attempting a delivery, the worker takes
`pg_try_advisory_xact_lock(hashtext(endpoint_id::text))` inside the attempt's
transaction. Lock busy → the job snoozes 5–15s (jittered) and another job (for
a different endpoint) takes the worker slot. The lock releases automatically
on commit/rollback — a crashed worker can never leak it.

Trade-off considered: **per-endpoint River queues** would give real fairness
knobs, but queues in River are static configuration — creating/destroying one
per endpoint row means dynamic queue management, rebalancing MaxWorkers, and
cleanup on endpoint delete. Advisory locks get 90% of the isolation for none
of that machinery. Revisit if per-endpoint throughput (not isolation) becomes
the bottleneck.

### Circuit breaker (state on the endpoint row: `cb_state`, `cb_opened_at`, `consecutive_fails`)

- **Trip:** `consecutive_fails ≥ 5` → `open`, stamped `cb_opened_at`.
- **Cooldown:** 30s, doubling on every re-trip (the fail counter keeps
  growing past the threshold, and cooldown is derived from it), capped at 10m.
- **Half-open:** after cooldown expiry, exactly **one** probe attempt is
  allowed — single-probe is enforced by the same advisory lock (only the lock
  holder can probe; everyone else is snoozed). Probe success → `closed`,
  fails reset. Probe failure → `open` again with a fresh `cb_opened_at` and a
  doubled cooldown.
- The `half_open` value in `cb_state` is transient: the probe's transaction
  commits the post-probe state, so a crashed probe rolls back to `open` with
  an expired cooldown and simply probes again. Self-healing, no wedge.

### The subtle point: a breaker skip is NOT a delivery attempt

When the circuit is open, due jobs are **snoozed** (River's `JobSnooze`, which
does not increment the job's attempt count) and **no attempt row is written**.
If skips burned attempts, a 10-minute outage would silently exhaust a
delivery's entire 8-attempt budget without a single HTTP request being made —
the message would land in the DLQ having never actually been retried against
a live endpoint. Skips cost nothing; only real HTTP attempts count.

## Consequences

- (+) Head-of-line blocking solved (proven by integration test: a 5s-slow
  endpoint doesn't delay a healthy one).
- (+) Dead endpoints cost one probe per cooldown window instead of a timeout
  per job; breaker state survives restarts because it lives on the row.
- (−) Per-endpoint throughput is capped at ~1/RTT by design in v1; fine for
  correctness-first, revisit for throughput.
- (−) Lock-contention snoozes add up to seconds of extra latency for bursts
  to a single endpoint — acceptable; correctness and isolation come first.
