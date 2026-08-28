# ADR-0002: Accept-then-queue + at-least-once delivery semantics

- **Status:** Accepted
- **Date:** 2026-08-27

## Context

When a producer POSTs an event to the ingest API, Persend could either deliver
the webhook inline (inside the HTTP request) or persist it and deliver
asynchronously. And whatever we do, we have to be honest about the delivery
guarantee: at-most-once, at-least-once, or "exactly-once".

## Decision

**Accept-then-queue.** The ingest request does exactly one thing: durably
commit the message (and its delivery jobs — same transaction, ADR-0001) and
return `202 Accepted`. No delivery HTTP call ever happens inside an ingest
request.

Why no inline delivery:

- Durability first. A `202` means "this event can no longer be lost". If we
  delivered inline, a slow or dead endpoint would make *ingest* slow or fail —
  the producer's latency would be hostage to the consumer's health.
- Retries need a queue anyway. The first attempt is not special; treating it
  as "job #1 in the queue" gives one code path instead of two.
- Fan-out: one event may go to N endpoints. Inline delivery to N endpoints in
  one request is unbounded latency.

**At-least-once, stated plainly:** every accepted message is delivered to each
subscribed endpoint *at least* once, or ends up visibly in the dead-letter
queue. Duplicates are possible; loss is not.

Where duplicates come from: crash windows. If the worker dies between "the
endpoint returned 200" and "the attempt row committed", recovery re-delivers.
We choose the duplicate over the loss, every time. Consumers deduplicate on
the `webhook-id` header, which is stable across redeliveries of the same
message.

**Why we do not promise exactly-once:** between two independent systems joined
by HTTP, exactly-once delivery is not implementable by the sender alone. There
is always a window where the response was lost but the endpoint did process
the request — the sender cannot distinguish "not delivered" from "delivered,
ack lost". Exactly-once *processing* is achievable, but only with consumer
cooperation (dedupe on `webhook-id`). Promising more than that would be
marketing, not engineering.

## Consequences

- (+) Ingest latency is a pure DB write — p99 target stays honest.
- (+) One delivery code path (queue) instead of inline + queue.
- (−) Every API doc and consumer guide MUST carry idempotency guidance:
  "handle duplicate `webhook-id`s idempotently". This is a standing
  documentation requirement, not a one-off.
- (−) Producers get `202` (accepted), never "delivered" — delivery status is
  observable via attempts/DLQ, not the ingest response.
