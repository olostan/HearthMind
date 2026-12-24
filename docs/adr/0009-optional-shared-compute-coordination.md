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
1. **Lease before GPU use**, including every request to the shared model server that could load or run a GPU model. Lease the model server resource with `use` = the preset name.
2. **Stream-bound leases** (`hold_connection`) over the loopback HTTP API, so a crash releases them. Service users cannot open another user's mode-0600 Unix socket.
3. **Whoever uses the GPU holds the lease:** the worker for perception, speech and face jobs; the model gateway for server calls.
4. **Priority:** `high` when a person is waiting, `low` for all background work. Never hold longer than `max_hold`; release between units so others can get in.
5. **Batch in bursts.** A GPU lease can unload the shared server's models, and reloading is expensive. Group queued jobs of one kind into one lease instead of leasing per clip, and prefer CPU for work that is light enough.
6. **Free memory before release:** GPU work runs in a child process that exits, or unloads its models first.
7. **Fail closed.** If the coordinator is configured but unreachable, do not use the GPU. A closed lease stream means stop at the next unit boundary and re-acquire.
8. **Busy is not failure.** Waiting jobs stay `PENDING` with a blocked reason and consume no retry attempts (ADR-0003). The claim scheduler does not hand out GPU jobs the worker cannot lease.
9. **Never** release another owner's lease, restart the coordinator, or change its configuration.

### External model server
In `external` mode HearthMind does not install, configure or restart the server. It uses existing presets and fails a role clearly if the preset is missing or lacks the needed input type (a text-only model cannot serve `describe`; adding a vision preset is an operator action). It records the model identity the server reports in each model run.

Embeddings run inside HearthMind's own workers, on CPU by default, not on the shared server: requesting another model there can evict someone else's, and stored vectors must not change model silently.

### User experience
Chat shows "waiting for the GPU: busy with *owner*, estimated *N* min". Search, filters and timeline need no GPU and keep working. The System screen shows lease state and queue.

## Consequences

**Positive:** coexists with other projects; dedicated hosts need nothing extra.
**Negative:** chat latency and backlog depend on other tenants, and priority cannot interrupt them. Programs that ignore leases can still cause out-of-memory errors (classed `resource`, retried).

## Invariant impact
I-10, I-11, I-12.

## Privacy/security impact
A shared model server is a different trust boundary: prompts contain household text, and HearthMind does not control its logging or listen address. The operator must bind it to loopback or protect it with a key; setup warns otherwise. Lease metadata (`owner`, `use`) must contain no household content.

## Rollback / supersession
Set `coordinator: none`. Other coordinators can implement the same interface.

## Validation
Contract tests against a real `resource-leased` instance: busy, queue, priority, daemon restart mid-job, unreachable daemon, crash while holding. Measure model reload time and the effect of burst length on chat latency.
