# Failure modes — observed, not theorized

Every entry here is something we actually made happen (chaos scripts, fault
injection), what the system did, and why that behaviour is correct (or what we
changed). Format: **scenario → observation → verdict**.

## 1. Worker killed between delivery and record → duplicate delivery

- **Scenario** (`scripts/chaos-kill.sh`, run 2026-08-27): 50 messages posted,
  the worker process `kill -9`'d ~1s in (mid-delivery), then restarted.
- **Observation:** all 50 messages reached a terminal state after recovery —
  zero loss, zero orphan jobs. 20 jobs were sitting in `running` state when
  the process died; River's stuck-job rescuer reclaimed them after the rescue
  window and they were re-worked. The receiver's per-`webhook-id` counters
  showed **2 messages delivered twice**.
- **Why duplicates happen:** the kill window sits between "endpoint returned
  200" and "attempt row committed". The transaction rolled back, so the
  system's record says *not delivered* — recovery must re-deliver. The sender
  cannot distinguish "delivered, ack lost" from "not delivered"; choosing
  redelivery over loss is the entire meaning of at-least-once (ADR-0002).
- **Verdict:** NOT a bug — this is the at-least-once contract doing its job.
  Consequence for consumers: **dedupe on `webhook-id`**, which is stable
  across redeliveries. This observation is why the docs say so.
- **Operational note:** crashed-worker jobs wait out River's
  `RescueStuckJobsAfter` window (default 1h; `PERSEND_FAST=1` drops it to 30s
  for local runs) before redelivery — recovery is bounded, not instant.
