# Contract: Evidence lifecycle, volumes and recovery

- **Status:** Proposed
- **Elaborates:** [ADR-0005](../adr/0005-evidence-library-and-retention.md), [ADR-0008](../adr/0008-native-deployment.md)
- **Invariants:** I-1, I-2, I-9, I-18, I-24

## 1. Addressing and states

Core address = `(volume_id, relative_key, sha256)`. Event and evidence IDs never change on moves. Readable names are sanitised against traversal and collisions. No absolute paths in domain references. Originals are never rewritten.

Physical states: `STAGED`, `AVAILABLE`, `MOVE_PENDING`, `EVICT_PENDING`, `EVICTED`, `UNAVAILABLE`, `MISSING`, `ERASE_PENDING`, `ERASED`. Logical authorisation and retention state is separate. A disconnected disk is `UNAVAILABLE`, not deleted. No committed reference silently points at missing data; the UI says why evidence cannot play.

## 2. Protocols

All steps are resumable and reconciled at start-up.

| Operation | Order |
|---|---|
| Ingest | stage → verify → publish durable file (`fsync`, atomic rename) → commit asset, receipt and processing outbox → acknowledge spool |
| Move | record intent → copy to target temp → verify hash → publish → transactionally switch locator and emit event → wait for reader safety → delete source |
| Evict | policy + pin/reader/work checks → durable intent, logically unavailable → delete idempotently → tombstone and completion |
| Erase | as [POLICY_AND_DELETION.md](POLICY_AND_DELETION.md) §6 |

Proxies and thumbnails are derived copies with their own lifecycle; they must not keep evicted or erased content alive.

## 3. Manifest

The database outbox is authoritative: ordered sequence, event ID, stable asset ID. The JSONL file is materialised from it with a resumable cursor and a snapshot-and-rebuild operation, so consumers can rebuild from snapshot plus changes. It survives crashes and volume changes, suppresses duplicates by event ID, contains no private sidecar content, and its paths are not authority.

## 4. Disk budget and retention

Budget spool, originals, derived files, database/WAL reserve, model cache, temporary files, backups and filesystem overhead, with warning and critical thresholds and a time-to-full estimate. Regenerable caches are trimmed before the database can run out. No automatic eviction without an owner-enabled policy.

Retention is explicit per data class and camera, with pins. Default pending a decision: keep originals, warn, never auto-delete. Sensitive temporary files and visitor data are short-lived. No implicit infinite retention for derived sensitive data.

## 5. Backup and restore

The SQLite database is backed up with the online backup API or `VACUUM INTO`, never by copying a live file, and each backup passes `PRAGMA integrity_check` and `foreign_key_check`. Separate policies for database/provenance, configuration/secrets, keys, enrolment, evidence and derived files, with owner-confirmed RPO/RTO and targets off the data disk. Backups are encrypted. A restore on a clean installation reconciles locators, manifest, unavailable assets and the revocation ledger **before** serving access. If originals are not backed up, the system says that a disk failure loses the footage permanently. A first restore drill happens in C1 and is repeated in C8. Buying a disk is not a precondition for C0 when the owner accepts a bounded loss budget.

## 6. Acceptance cases

Database disk-full and crash recovery; online backup under write load; crash at each ingest, move, eviction and manifest step; hash mismatch; missing volume; duplicate outbox events; playback and reprocessing during a move; pin versus eviction; quota and database reserve; restore after eviction and erasure; rebuild sidecars and manifest and compare with the database.
