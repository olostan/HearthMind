# ADR-0006: Release 1 scope replaces the narrow v0.1 target

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

`TECHNICAL_SPEC_V0_1.md` defines manual import, detection and a single-camera timeline, and defers Ring automation, VLM, audio, search, vector search, fusion and beliefs. The owner wants one release containing timeline, search, chat, identity, cross-camera episodes, routines and food/supplies.

## Considered options

- Successive usable slices (recommended to the owner).
- **One release with internal checkpoints** (chosen by the owner).

## Decision

Release 1 is defined by [IMPLEMENTATION_PLAN.md](../IMPLEMENTATION_PLAN.md). The v0.1 spec remains the specification for checkpoints C1–C2; its "Deferred" list no longer limits Release 1. Vector search is introduced on SQLite ([ADR-0002](0002-languages-and-process-architecture.md)). Where this ADR, once accepted, conflicts with the v0.1 spec or roadmap ordering, this ADR wins. Distributed workers, LoRA training, plugin SDK, MCP and Home Assistant stay out.

Checkpoints C0–C8 are dependency-gated as described in the plan. A capability that depends on a later checkpoint is reported as unsupported, not simulated. Privacy, retention, backup, recovery and deletion controls arrive with the first stage that needs them, not in C8. R1 is complete only when the declared capability gates pass or the owner explicitly revises scope. A camera-only supply inventory is not a promised result.

## Consequences

**Positive:** schema and contracts are designed for the real product.
**Negative:** nothing counts as released for a long time; integration risk is higher.
**Mitigation:** each checkpoint is deployed on the real box and used daily; the Ring archiver runs from the first week so no history is lost.

## Invariant impact
None weakened. I-7, I-24 and I-23 become immediately binding rather than future concerns.

## Privacy/security impact
Biometrics, audio and household state arrive in the first release, so their controls must too.

## Rollback / supersession
Any checkpoint can be declared a release later without design change.

## Validation
The release gate in the plan.
