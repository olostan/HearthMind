# ADR-0005: Readable evidence library, tiered volumes and tombstoned retention

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

Other local apps must be able to read and index clips. Storage starts on NVMe and may later move to a large HDD. Retention is configurable. Resolves Q4 and part of Q15.

## Decision

Protocols: [EVIDENCE_LIFECYCLE.md](../contracts/EVIDENCE_LIFECYCLE.md). Access and deletion: [POLICY_AND_DELETION.md](../contracts/POLICY_AND_DELETION.md).

### Layout
```text
<volume>/library/<camera-slug>/2026/12/24/20261224T170410Z_<camera-slug>_<id8>.mp4
                                          20261224T170410Z_<camera-slug>_<id8>.json
<volume>/manifest/2026-12.jsonl
```
- Names use UTC. The database keeps `(volume_id, relative_key, sha256)`; nothing stores absolute paths.
- Originals are written once and then made read-only. They are never remuxed in place; browser-friendly copies are derived files.
- The **sidecar** (versioned schema) holds camera, times, duration, hash, source and coarse detection labels. It holds **no identities, transcripts or descriptions** unless the owner turns that on, because folder readers bypass application roles. Sidecars are regenerable.
- The **manifest** is materialised from a database outbox with sequence numbers, `added`, `updated`, `moved`, `evicted` records and a snapshot/rebuild operation, so an indexer can follow changes without scanning the disk.
- The library is an export boundary that bypasses application roles. Nothing is shared by default; the operator grants read-only access per camera and data class. Readers never write into the library.

### Volumes
`hot` (NVMe: the SQLite database file and WAL, derived files, recent originals) and `archive` (HDD). A mover records intent, copies, verifies the hash, switches the database locator, waits for reader safety, then removes the source; every step is resumable. A missing volume makes assets `unavailable`, not lost.

### Retention
- Policies per camera and data class. Default until the owner changes it: keep everything, warn at 80 %, stop downloading only when space is critically low and raise an alert.
- Clips can be **pinned** (manually, or by a starred episode).
- Eviction deletes media but keeps a **tombstone**: id, hash, times, reason, policy version. Derived records stay, marked `evidence_unavailable`. Evicting an original, erasing evidence, forgetting an identity and disabling future processing are distinct commands with a durable ledger that also survives backup restore.
- Immutability (I-1) means content is never edited. It does not forbid authorised, explicit deletion. Replay (I-9) applies to evidence that still legitimately exists.

## Consequences

**Positive:** any tool can browse the library; the disk can change without rewriting history.
**Negative:** human-readable paths reveal camera names and times to anyone with filesystem access; directory permissions matter.

## Invariant impact
I-1, I-2, I-9, I-14, I-18, I-23, I-24. No invariant is changed; the I-1/I-9 reading above is the proposed clarification.

## Privacy/security impact
Full-disk encryption recommended for both volumes. Share access is an explicit operator choice.

## Rollback / supersession
Layout is versioned; a migration tool rewrites keys and appends `moved` records.

## Validation
Move a volume and verify every hash; rebuild all sidecars from the database; run eviction and check tombstones and UI behaviour.
