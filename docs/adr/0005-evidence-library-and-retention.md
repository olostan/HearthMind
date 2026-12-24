# ADR-0005: Readable evidence library, tiered volumes and tombstoned retention

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

Other local apps must be able to read and index clips. Storage starts on NVMe and may later move to a large HDD. Retention is configurable. Resolves Q4 and part of Q15.

## Decision

### Layout
```text
<volume>/library/<camera-slug>/2026/12/24/20261224T170410Z_<camera-slug>_<id8>.mp4
                                          20261224T170410Z_<camera-slug>_<id8>.json
<volume>/manifest/2026-12.jsonl
```
- Names use UTC. The database keeps `(volume_id, relative_key, sha256)`; nothing stores absolute paths.
- Originals are written once and then made read-only. They are never remuxed in place; browser-friendly copies are derived files.
- The **sidecar** (versioned schema) holds camera, times, duration, hash, source and coarse detection labels. It holds **no identities, transcripts or descriptions** unless the owner turns that on, because folder readers bypass application roles. Sidecars are regenerable.
- The **manifest** is append-only with `added`, `updated`, `moved`, `evicted` records, so an indexer can follow changes without scanning the disk.
- Other apps get a read-only group or read-only share. They must not write into the library.

### Volumes
`hot` (NVMe: database, derived files, recent originals) and `archive` (HDD). A mover job copies, verifies the hash, updates the database, then removes the source. A missing volume makes assets `unavailable`, not lost.

### Retention
- Policies per camera and data class. Default until the owner changes it: keep everything, warn at 80 %, stop downloading only when space is critically low and raise an alert.
- Clips can be **pinned** (manually, or by a starred episode).
- Eviction deletes media but keeps a **tombstone**: id, hash, times, reason, policy version. Derived records stay, marked `evidence_unavailable`. "Delete and forget" is a separate action that also invalidates derived records and recomputes projections.
- Immutability (I-1) means content is never edited. It does not mean it is kept forever.

## Consequences

**Positive:** any tool can browse the library; the disk can change without rewriting history.
**Negative:** human-readable paths reveal camera names and times to anyone with filesystem access; directory permissions matter.

## Invariant impact
I-1, I-2, I-9, I-18, I-24.

## Privacy/security impact
Full-disk encryption recommended for both volumes. Share access is an explicit operator choice.

## Rollback / supersession
Layout is versioned; a migration tool rewrites keys and appends `moved` records.

## Validation
Move a volume and verify every hash; rebuild all sidecars from the database; run eviction and check tombstones and UI behaviour.
