# ADR-0004: Ring ingestion through an isolated unofficial adapter

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

Ring is the first source to support. Ring offers no official consumer download API. `ring-doorbell` is reverse-engineered. Ring's terms forbid reverse engineering of its software; whether that covers API clients is unclear. The owner accepts this risk. Resolves Q8.

## Decision

- A separate `ring-adapter` process uses the unmodified `ring-doorbell` library (LGPL-3.0).
- It signs in with the household's own Ring account and subscription; on first run it backfills the history Ring still holds.
- It listens for push events **and** periodically reconciles video history. Push is an optimisation; reconciliation is the guarantee.
- It writes `clip + metadata` into a **drop folder** atomically (temp name, then rename). `hearthd` ingests the drop folder. Manual exports and future adapters use the same contract.
- Deduplication: `(provider, provider_event_id)`, then content hash.
- It reports a watermark per camera. Missing periods, auth failures, offline cameras and download failures become `coverage_gaps`.
- Token stored in a restricted secret file; 2FA entered once through an operator command; expiry raises an alert.
- Conservative request rate with jitter and backoff. No attempt to bypass encryption or subscription limits.
- A kill switch disables it; everything else keeps working.

## Consequences

**Positive:** breakage is contained to one small replaceable process.
**Negative:** Ring can break it or act against the account at any time. Clips not downloaded before Ring's cloud retention expires are lost for good, so a silent failure is urgent: alert after 6 hours without successful reconciliation.

## Invariant impact
I-1, I-6, I-11, I-13.

## Privacy/security impact
The adapter is the only component that needs outbound Internet access by default. That access is not restricted by domain (see ADR-0008). It holds account credentials and cannot read the database or the evidence library.

## Rollback / supersession
Replace with an official API, a Frigate/RTSP adapter, or folder import.

## Validation
Two-week soak on the real account comparing history against ingested clips; revoke-token and network-loss drills.
