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

The third option.

- Claim with `SELECT … FOR UPDATE SKIP LOCKED`, filtered by capability, ordered by priority then age.
- Each claim increments `lease_generation` (the **fencing token**). `heartbeat`, `complete` and `fail` must present it; stale generations are rejected.
- `complete` carries structured results; `hearthd` validates them against the processor schema and writes outputs and job state in **one transaction**.
- Idempotency key: `processor@version : input_revision_ids : config_hash : model_revision`, unique.
- Files produced by workers go to a staging directory; `hearthd` hashes and renames them into the derived store before commit; orphans are swept.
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
