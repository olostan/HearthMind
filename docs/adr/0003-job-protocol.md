# ADR-0003: PostgreSQL job queue with an HTTP worker protocol

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

Jobs must be durable, idempotent and retryable, consumed by Python, and later by remote workers.

## Considered options

- **River:** a mature Go/PostgreSQL queue, but its Python client only inserts jobs; it cannot run workers.
- **External broker (Redis, NATS, Temporal):** more infrastructure without a measured need.
- **Own `jobs` table, claimed through `hearthd` over HTTP.**

## Decision

The third option. Full rules: [JOB_AND_COMPUTE.md](../contracts/JOB_AND_COMPUTE.md). A job lease fences persistence and is unrelated to a GPU lease.

- Claim with `SELECT … FOR UPDATE SKIP LOCKED`, filtered by capability, ordered by priority then age.
- Each claim increments `lease_generation` (the **fencing token**). `heartbeat`, `complete` and `fail` must present it; the server checks worker, generation, state and unexpired lease using database time. Stale attempts are rejected.
- `complete` carries structured results; `hearthd` validates them against the processor schema and writes outputs, provenance, follow-on jobs, outbox events and job state in **one transaction**, after re-checking input revisions and current policy. A repeated identical completion returns the stored receipt.
- Idempotency key: hash of the canonical form of processor version, input revisions, config and policy hash, model artifact revision, prompt version and reprocessing generation; unique.
- Files produced by workers go to an attempt-scoped staging directory; `hearthd` hashes and publishes them under keys it chooses. The database and filesystem are reconciled, not assumed atomic; the sweeper never removes files referenced by an active attempt or a committed row.
- Errors are classed `transient`, `resource`, `bad_input`, `bug`. Backoff with a cap; then `PERMANENT_FAILURE`, visible in the UI.
- Disabled or unavailable model backends leave jobs `PENDING` (blocked), without consuming attempts.
- Priorities: interactive > new clips > deep analysis > backfill > reprocess > evaluation.

## Consequences

**Positive:** one place for invariants; remote workers need no database access.
**Negative:** we own queue code; it needs thorough crash tests.

## Invariant impact
I-2, I-8, I-10, I-11.

## Privacy/security impact
Workers get per-worker tokens and only the inputs of the claimed job.

## Rollback / supersession
The protocol can sit on River or another engine later without changing workers.

## Validation
Kill workers and `hearthd` at random points; assert no duplicate or partial outputs; test stale-generation rejection.
