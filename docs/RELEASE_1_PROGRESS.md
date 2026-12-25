# Release 1 progress

Status of the implementation against [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md).
**Release 1 is not complete and not ready for release review.** Everything below
was exercised on synthetic or public test data only; no household data, camera
or microphone has been used.

## Checkpoints

"Built" means code plus automated tests. It does not mean the plan's exit
criterion is met.

| CP | Built | Not built or not shown |
|---|---|---|
| C0 foundation, archiving | Ring adapter (fake client only), manual import, spool and receipts, ledger, volumes, pause, per-camera permissions, native installer | never run against Ring; installer only dry-run; P1/P4/P5 undecided |
| C1 evidence core | idempotent ingest, leased jobs with fencing, coverage, auth and roles, backup/restore/verify, deletion ledger, kill-during-ingest test | disk-full and power-loss tests; kill tests for completion and deletion |
| C2 timeline | probe, detection/tracking, masked proxies, range playback, en/uk PWA | evidence time mapping unmeasured on real clips; iPhone/Safari and accessibility unchecked |
| C3 Ask | typed intents, core-written statements with citations, coverage limits, FTS plus embeddings, model gateway with trust and lease | no golden bilingual set; chat routing and clip descriptions never run against a real model (no vision preset installed) |
| C4 identity | enrolment by correction, unknown/likely/confirmed, forget, carry-over on reprocessing | thresholds uncalibrated; no false-accept/reject measurement; no UI to remove one sample |
| C5 episodes | conservative time/topology/identity clustering, revisions, split/merge | structured actions and temporal attention; precision unmeasured |
| C6 world state | last-seen beliefs, staleness, routines with eligible-day counts, insights, digest view | Web Push, quiet hours, per-type mute, scheduled digest |
| C7 supplies | notes, purchases, "ran out", no invented quantities | receipt photo and OCR |
| C8 hardening | operations guide, CI definition, load benchmark | security review, encrypted and scheduled backup, volume-move drill, model upgrade regression, 30-day soak |

Also absent: sound events and diarization.

## Stack decisions

- SQLite (modernc.org/sqlite) is the only database (owner direction).
- Go standard `net/http` and `database/sql`; hand-written queries, routes and
  metrics. The plan's sqlc, chi, OpenAPI generation and a Prometheus client were
  dropped: the surface is small and this avoids code generation and dependencies.
- Python 3.14 workers: PyAV, ONNX Runtime, faster-whisper. Model choices and CPU
  measurements: [workers/BENCHMARKS.md](../workers/BENCHMARKS.md).
- React/TypeScript PWA with TanStack Query; no UI kit.
- Wire contract: [schemas/CONTRACT.md](../schemas/CONTRACT.md).

## Measurements

SQLite load gate (`HM_LOAD=3000 go test ./internal/api -run SQLiteLoad -v`),
3000 seeded clips, 4 job workers plus concurrent reads, maintenance and online
backup for 20 s, NVMe, shared development host:

| Operation | p50 | p95 | p99 |
|---|---|---|---|
| job claim | 1.0 ms | 9.5 ms | 35 ms |
| job completion | 46 ms | 91 ms | 122 ms |
| timeline | 40 ms | 61 ms | 78 ms |
| search (lexical, no embeddings) | 47 ms | 80 ms | 97 ms |
| ask (no model) | 37 ms | 63 ms | 76 ms |
| backup and verify (23 MiB) | 0.6 s | 0.6 s | 0.6 s |

Acceptable for one household. Not covered: years of history, embedding vectors at
scale (search compares them exactly), slow disks, long-running readers.

## Open owner decisions and approvals

- P1 to P6 (privacy defaults, export access, server trust, retention and backup,
  licence, notification thresholds).
- Acceptance of the Proposed ADRs.
- Approval before real camera ingestion, identity or audio processing.
- Licence review of model weights and of the GPL x264 inside PyAV wheels before
  any redistribution.

## Needed from the environment

- GPU lease time to validate CUDA and benchmark local VLM and chat models.
- A vision-capable model preset on the local model server.
- A disposable VM or container for a clean-install test.

## Next

1. Clean-machine install test.
2. Bilingual golden set and identity calibration harness.
3. Notifications, receipts, backup encryption.
4. Security review, then the soak once real ingestion is approved.

## Build list to close the gaps

Owner direction (2026-12-24): build everything the design describes. Synthetic
data only until the approvals above are given. Out of scope per ADR-0006:
distributed workers, LoRA training, plugins, MCP, Home Assistant.

| Ref | Item | State |
|---|---|---|
| B1 | Web Push, quiet hours, per-type mute, daily digest, operational alerts | to do |
| B2 | Encrypted scheduled backup, retention and eviction policy, disk forecast, restore drill | to do |
| B3 | Receipts: photo, OCR, line review, supply beliefs | to do |
| B4 | Attention windows, interactions, sound events, speaker turns, structured actions with verification | to do |
| B5 | Typed Ask tools, chat history, opt-in cloud text gateway | to do |
| B6 | Entity and belief history, visitor promotion, episode and belief corrections, person restrictions, transparency | to do |
| B7 | Reprocessing and model comparison, model registry, diagnostics bundle, metrics | to do |
| B8 | Golden corpus format, evaluation and threshold calibration harness | to do |
| B9 | Web screens for B1 to B7, accessibility pass | to do |
| B10 | Security review, failure tests (disk full, kill during completion and deletion) | to do |
