# ADR-0009: Optional shared-compute coordination with resource-leased

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

The host running HearthMind may also run other projects that use the same GPUs and the same `llama.cpp` server. [resource-leased](https://github.com/olostan/resource-leased) is a small local daemon through which such programs take turns (NFR-16).

Properties that shape the design (from its README and API documentation):
- Leases are **cooperative**, not enforced.
- A lease lasts until release, owner exit or connection close. TTL is only an estimate.
- Priority orders the queue and **never preempts**.
- Composite resources (a model server requiring several GPUs) can be shared by callers using the same `use` value, and have an unload hook that runs before a member GPU goes to someone else.
- Leases are held in memory and are lost on daemon restart.
- A release does not free GPU memory.

## Considered options

- **HearthMind owns the GPUs:** simple, but fails or starves others on a shared host.
- **Mandatory dependency on a coordinator:** burdens dedicated hosts.
- **Optional coordinator behind an interface.**

## Decision

Detailed rules and tests: [JOB_AND_COMPUTE.md](../contracts/JOB_AND_COMPUTE.md). Coordination is scheduling, not GPU fencing.

The third option. `hearthd` and the workers use a `ComputeCoordinator` interface with two implementations: `none` (default, always grants) and `resource-leased`.

### Configuration
```yaml
compute:
  coordinator: resource-leased      # none | resource-leased
  url: http://127.0.0.1:17420
  owner: hearthmind
  resources: {perception: gpu1, model_server: llm}
  max_hold: 5m
  interactive_wait: 60s
  batch_wait: 30m
model_server:
  mode: external                    # managed | external
  url: http://127.0.0.1:8080
  roles: {chat: <preset>, describe: <vision preset>}
```
Resource and preset names are configuration, never code.

### Rules
1. **Lease before GPU use**, including every request to a shared model server that could load or run a GPU model, with `use` = the verified preset.
2. **Stream-bound leases** (`hold_connection`) over the loopback HTTP API; watch the stream throughout; never log tokens.
3. **Whoever uses the GPU holds the lease.** Use the granted device environment; never hardcode GPU indices.
4. **Priority:** `high` when a person is waiting, `low` otherwise. Bounded, cancellable units; `max_hold` is our own budget.
5. **Batch in bursts,** acquiring first and claiming only runnable jobs; release if there are none.
6. **Release only when work has drained** and memory is free.
7. **Fail closed.** Coordinator unreachable: no GPU. Lease lost: kill owned GPU children immediately. If server-side inference cannot be confirmed stopped, mark the resource unsafe until a verified drain or operator reconciliation.
8. **Busy is not failure.** Blocked jobs consume no attempts.
9. **Never** release another owner's lease, restart the coordinator or the shared server, or change their configuration.

**Limitation:** a coordinator restart forgets all leases while holders keep running. The current API cannot guarantee fenced exclusivity afterwards, and re-acquiring is not by itself safe.

### External model server
In `external` mode HearthMind does not install, configure or restart the server. It uses existing presets and fails a role clearly if the preset is missing or lacks the needed input type (a text-only model cannot serve `describe`; adding a vision preset is an operator action). It records the model identity the server reports in each model run.

Embeddings run inside HearthMind's own workers, on CPU by default, not on the shared server: requesting another model there can evict someone else's, and stored vectors must not change model silently.

### User experience
Chat shows "waiting for the GPU: busy with *owner*, estimated *N* min". Search, filters and timeline need no GPU and keep working. The System screen shows lease state and queue.

## Consequences

**Positive:** coexists with other projects; dedicated hosts need nothing extra.
**Negative:** chat latency and backlog depend on other tenants, and priority cannot interrupt them. Programs that ignore leases can still cause out-of-memory errors (classed `resource`, retried).

The coordinator changes nothing about persistence: only `hearthd` opens the SQLite database, and no transaction is held while acquiring or using a lease.

## Invariant impact
I-10, I-11, I-12.

## Privacy/security impact
A shared model server is a different trust boundary: prompts contain household text, and HearthMind does not control its logging or listen address. Loopback or a key alone is not enough for sensitive data: the server needs explicit trust enrolment with no content logging, forwarding or cross-tenant access, or it is not used for that data. Lease metadata (`owner`, `use`) must contain no household content.

## Rollback / supersession
Set `coordinator: none`. Other coordinators can implement the same interface.

## Validation
The cases in JOB_AND_COMPUTE §5 against a real `resource-leased` instance. Measure model reload time and the effect of burst length on chat latency.
