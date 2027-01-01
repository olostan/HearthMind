# Contract: Source ingest (C0 archiver, C1 ingest)

- **Status:** Proposed
- **Elaborates:** [ADR-0004](../adr/0004-ring-source-adapter.md), [ADR-0005](../adr/0005-evidence-library-and-retention.md)
- **Invariants:** I-1, I-2, I-6, I-10, I-11, I-14, I-23. [INVARIANTS.md](../INVARIANTS.md) outranks this document.

## 1. Source-neutral envelope

The core never depends on Ring object types or credentials. An adapter hands over a **bundle**: media plus an envelope (field names illustrative).

| Field | Meaning |
|---|---|
| `schema_version` | envelope contract version |
| `provider`, `source_namespace` | e.g. `ring`, opaque installation/account reference (never a credential) |
| `camera_id` | stable source camera ID |
| `event_id`, `event_kind` | provider event ID if one exists |
| `source_time`, `source_tz`, `time_uncertainty_ms` | what the source said, unmodified |
| `start_utc`, `end_utc` | canonical range, absent when unknown |
| `captured_at`, `downloaded_at` | when known |
| `media_sha256`, `media_bytes`, `media_format` | integrity |
| `extra` | provider metadata, classified SENSITIVE |

Rules:
- **Occurrence identity and content identity are separate.** Occurrence key = `(provider, source_namespace, camera_id, event_id)`. Without an event ID, the fallback is `(provider, source_namespace, camera_id, source_time, media_sha256)`, documented per adapter. Equal bytes never merge two distinct occurrences; blob deduplication must not erase per-occurrence lineage.
- New metadata or a second representation of one occurrence is recorded as a revision. Originals are never overwritten.
- Manual import may have unknown or ambiguous time. It is stored as unknown, not guessed. File modification time is not event time.

## 2. Durable handoff

Adapter ledger states per occurrence:

`DISCOVERED → DOWNLOADING → READY → ACKNOWLEDGED`, with `RETRY`, `BLOCKED` (auth, disk, policy) and `FAILED` (visible, never silently dropped). Each row keeps the occurrence key, attempts, last error class, integrity result and core receipt.

1. Download into a private staging directory on the destination filesystem.
2. Verify length and hash, write the envelope, `fsync` files.
3. Publish the whole bundle with one atomic directory rename into `ready/`, then `fsync` the parent. The core ignores everything else.
4. The core validates the bundle (schema, hash, size, no path escapes, no symlinks), stores the evidence durably, commits, and writes a **receipt**.
5. The adapter removes spool files only after it has the receipt. Re-delivering or re-acknowledging is harmless.

Camera names and provider IDs are never used as filesystem paths without sanitising.

The ledger is the adapter's own local file; the adapter never opens the core database. It exists before the Go core does. C1 imports the C0 spool/archive idempotently and verifies counts and hashes before anything is removed.

## 3. Discovery and reconciliation

- Push events are an optimisation. Periodic history scans with an overlap window are the source of completeness, with stable event keys, bounded request rate, jitter and backoff.
- Completed scans and outstanding downloads are tracked separately. A watermark advances only past entries that are accounted for (acknowledged, permanently unavailable, or explicitly excluded by policy); newer successes never skip an older failure.
- Late-arriving, expired and unavailable entries stay visible and are revised when recovered.
- The operator can see enumerated vs downloaded vs ingested vs processed, the discrepancies with reasons, and the last complete scan.
- Completeness is never claimed beyond what the provider enumerates. The first import records, per camera, the oldest provider-visible event and the requested and actual backfill ranges.

## 4. Preconditions for the first real clip

C0 is a production-data system. Before it downloads anything:

- explicit camera allowlist (empty by default) with per-camera `capture_only` or `capture_and_analyze`;
- credentials and spool readable only by the service user; no clip content in logs; no outbound upload;
- credential expiry and 2FA state reported; bounded request load;
- high and critical disk watermarks with reserved free space;
- restart and crash recovery tested;
- an explicit, recorded backup decision for the archived footage (which may be "none, single-disk loss accepted");
- operator status command and kill switch.

At critical disk usage the archiver stops and alerts; it never deletes originals to make room, and the report says that provider retention may expire before recovery. An API, if exposed beyond the local admin boundary, requires authentication. Manual import works without any provider credentials and uses the same receipts.

## 5. Acceptance cases

Interrupted download; envelope write failure; crash before and after publish; crash before and after receipt commit; duplicate delivery; identical bytes from two occurrences; lost push; pagination and late events; disk full; provider unavailable; camera not on the allowlist; corrupt media; path-escaping names; C0→C1 migration preserves hashes; manual import with unknown time. The two-week soak compares against **enumerated provider recordings**, not against real-world events: "no unexplained differences".
