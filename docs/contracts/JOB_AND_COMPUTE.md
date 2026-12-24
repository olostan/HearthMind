# Contract: Jobs and compute

- **Status:** Proposed
- **Elaborates:** [ADR-0003](../adr/0003-job-protocol.md), [ADR-0009](../adr/0009-optional-shared-compute-coordination.md)
- **Invariants:** I-2, I-8, I-10, I-11

A **job lease** fences persistence. A **compute lease** (`resource-leased`) is cooperative scheduling. Neither implies the other. A status report is never a grant.

## 1. Jobs

States: `PENDING` (optionally with `blocked_reason`, `not_before`), `RUNNING`, `SUCCEEDED`, `PERMANENT_FAILURE`, `CANCELLED`. A retryable failure returns to `PENDING` after backoff.

- Claim atomically in one `BEGIN IMMEDIATE` transaction on the single writer, using the core's clock read inside it, capability filter, priority with age fairness; each claim increments `lease_generation`.
- Heartbeat, complete and fail verify worker identity, generation, state and unexpired lease in one transaction. Completion also verifies input revisions, current policy, result schema and staged artifacts. Cancellation bumps the generation.
- Idempotency key: canonical serialisation of processor and semantic version, exact input revisions, effective config and policy hash, model artifact revision, prompt version, and reprocessing generation; then hashed. Retrying is the same key; deliberate reprocessing is a new generation.
- Completion inserts outputs and provenance, publishes references, completes the job, and inserts follow-on jobs and outbox events in one transaction. A repeated identical completion returns the stored receipt; a conflicting one is rejected. SQL plus files is not claimed to be atomic.
- Expiry requeue checks generation, state, deadline and policy revision. `SQLITE_BUSY` is bounded contention, never an attempt or a failure. No transaction spans a network call, inference or media IO; signals follow commit.
- Blocked capability or resource consumes no attempt. Error classes: `transient`, `resource`, `bad_input`, `bug`; bounded backoff, then visible permanent failure that does not poison lower layers.
- Metrics: queue depth and age by stage and blocked reason, throughput, attempts, lease losses, resource wait.

## 2. Staged artifacts

Workers write only to an attempt-scoped staging directory (job ID + generation). The core validates, hashes and publishes immutable objects under core-chosen keys; a worker never chooses a final path. References become visible only with the accepted commit. The orphan sweeper removes files only after a grace period and only if no active attempt, receipt or committed row refers to them.

## 3. Compute coordinator

Optional interface: acquire(resource, use, priority, wait, ETA) → grant with environment/device mapping and a lifecycle stream; release; status. `none` is dedicated mode and still enforces local concurrency limits. No coordinator concepts in domain data.

For `resource-leased`:
- Stream-bound leases (`hold_connection`); parse every NDJSON line (queued, acquired, error, released) and watch the stream for the whole use. Lease tokens are never logged or shown. The daemon is not a security boundary.
- Acquire **before** loading a model, creating a GPU context or calling a GPU-backed shared server. Use the grant's `CUDA_VISIBLE_DEVICES` for the child process; verify the mapping against GPU UUIDs at setup; never hardcode indices.
- One grant per bounded unit of work or batch. No nested acquire of a conflicting or composite resource; for two resources use one composite or a fixed order, never waiting indefinitely while holding one.
- For a shared model server, hold the composite resource with the exact verified `use` preset, and verify the unload hook is configured. HearthMind does not restart or reconfigure that server.
- `max_hold` is enforced by us with bounded, cancellable units. Interactive work is `high`, background `low`; priority never preempts.
- **On lease loss:** kill owned GPU children at once, wait for them to exit and memory to clear, start no new GPU work, discard unpublished results of that unit as required.
- Release only after work has drained and memory is free.
- **Server-side work that cannot be confirmed stopped** (request cancelled or stream lost during a shared-server call) puts the resource into an explicit `unsafe` state: no new GPU dispatch until a verified drain or operator reconciliation. A daemon restart forgets all leases while holders keep running; the current API cannot guarantee fenced exclusivity, and re-acquiring is not by itself safe. Stronger guarantees would be proposed to `resource-leased`, not improvised here.
- Distinct outcomes: busy, unreachable, lease lost, invalid preset, unload failed, OOM, cancelled. Busy and unreachable are delays. OOM retries only after release, with a smaller batch or another allowed backend.

Ordering for batch work: acquire, then claim what is immediately runnable, release if nothing is. Do not hold scarce GPUs while waiting for jobs. CPU work claims independently.

## 4. Degraded and opportunistic operation

The core, browsing, structured and lexical search and corrections need no GPU. GPU work runs when granted. Model placement is configuration, not a GPU0/GPU1 rule; two 12 GB cards are not one 24 GB card unless the server and a composite grant support it. Embeddings from a different model identity form a new index generation. New evidence is archived even when analysis lags. Backlog objectives follow the measured service rate at the available lease share.

## 5. Acceptance cases

Against a real supported `resource-leased`: acquire, busy, progress, error, release; device environment; missing preset; holder crash; stream drop; daemon restart during a GPU child and during a server request; unload failure; competing owners; high priority behind a holder; job lease expiry independent of compute lease; no attempts consumed while blocked; stale generation rejected; cleanup of owned processes; `none` mode; CPU-only mode. Any shared-host GPU benchmark waits for at least the minimal lease client.
