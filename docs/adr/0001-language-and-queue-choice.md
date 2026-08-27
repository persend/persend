# ADR-0001: Language and queue choice — Go + PostgreSQL (River), not Kafka

- **Status:** Accepted
- **Date:** 2026-08-27

## Context

Persend needs a durable queue between event ingestion and delivery workers.
The obvious candidates: Kafka/Redpanda, Redis Streams, NATS JetStream, or
PostgreSQL itself as the queue.

I'm building solo, targeting ~5-10k events/sec ingest on cheap VMs, with
at-least-once delivery as the core guarantee.

## Decision

**Go** for the entire backend. **PostgreSQL as both the source of truth AND
the job queue**, using [River](https://riverqueue.com) (Postgres-backed job
queue for Go).

The deciding factor: **transactional enqueue**. The event row and its delivery
jobs commit in ONE transaction. No dual-write problem, no outbox pattern
needed, no "event saved but job lost" failure mode. With a separate broker,
I'd need an outbox + relay just to get this safety back.

Secondary factors: one less system to operate/monitor/back up; River does
~46k trivial jobs/sec on a laptop in its own benchmarks — far above my target;
`SKIP LOCKED` avoids worker contention.

## Alternatives considered

- **Kafka/Redpanda:** durable log + weeks of retention I don't need in v1;
  operational cost (another cluster) and the dual-write problem. Rejected
  *for now* — see migration triggers.
- **Redis Streams:** fast, but Redis as the source of durability makes me
  nervous for a "zero loss" product; adds a second stateful system.
- **NATS JetStream:** attractive, but same dual-write issue and one more
  system to run. Revisit if fan-out to many independent consumers is needed.
- **Node.js (BullMQ):** I know it well, but Go's concurrency model and single
  static binary fit a self-hostable infra product better.

## Migration triggers (when I'd move the delivery path off Postgres)

I will migrate the hot path to a dedicated broker when EITHER:

1. Sustained delivery-attempt rate stays in the low thousands/sec AND
   autovacuum can't keep up (dead-tuple ratio climbing, table bloat, lock
   waits on the jobs table), or
2. I need fan-out to multiple independent consumer groups (e.g. analytics
   pipeline reading the same stream).

Until a trigger fires, Postgres stays. Boring > clever.

## Consequences

- (+) Atomic event+job writes; one database to operate, back up, and restore.
- (+) Replay is trivial — everything is already in Postgres.
- (−) Queue throughput ceiling is lower than Kafka's; acceptable at v1 scale.
- (−) Jobs table needs autovacuum tuning under load — this becomes a
  documented, monitored known-limit rather than a surprise.
