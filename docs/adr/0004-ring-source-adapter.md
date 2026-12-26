# ADR-0004: Ring ingestion through an isolated unofficial adapter

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

**Addition (2026-12-24, owner direction):** the adapter serves a loopback control
interface, protected by a shared secret, so an administrator can sign in to Ring,
choose cameras and start downloads from the web app. The Ring password passes
through the core to the adapter and is not stored or logged; the token stays with
the adapter.

## Context

Ring is the first source to support. Ring offers no official consumer download API. `ring-doorbell` is reverse-engineered. Ring's terms forbid reverse engineering of its software; whether that covers API clients is unclear. The owner accepts this risk. Resolves Q8.

## Decision

Handoff, ledger and preconditions: [SOURCE_INGEST.md](../contracts/SOURCE_INGEST.md). Coverage semantics: [OBSERVABILITY_AND_ASK.md](../contracts/OBSERVABILITY_AND_ASK.md). The integration is experimental, limited to the household's own account, subscription and provider-visible history; no legal or continuity guarantee follows from the library existing.

- A separate `ring-adapter` process uses the unmodified `ring-doorbell` library (LGPL-3.0).
- It signs in with the household's own Ring account and subscription. Only cameras on an explicit allowlist are archived, each marked capture-only or capture-and-analyze. On first run it backfills the history Ring still exposes for them and records the actual range.
- It listens for push events **and** periodically reconciles video history with an overlap window. Push is an optimisation; reconciliation accounts for what the provider enumerates, not for everything that happened.
- It publishes a complete bundle (media and envelope) with one atomic rename into the drop folder and removes it only after a durable receipt. Manual import and future adapters use the same contract.
- Occurrence identity is `(provider, account, camera, event)`; content hashes deduplicate storage only and never merge distinct events.
- It keeps a durable per-event ledger. A watermark never skips unresolved events. Auth failures, offline cameras and download failures become coverage records with reasons.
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
Two-week soak with no unexplained difference between enumerated provider recordings and ingested clips; revoke-token, network-loss, disk-full and crash drills; the cases in SOURCE_INGEST §5.
