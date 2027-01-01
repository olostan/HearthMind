# Release 1 progress

Status of the implementation against [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md).
**Release 1 is not complete and not ready for release review.** The checkpoint
table records what was shown with synthetic or public test data. The system has
since been installed and run on real recordings with the owner's approval; that
use is not yet reflected in the table and is not a formal evaluation.

## Checkpoints

"Built" means code plus automated tests on synthetic or public data. It does not
mean the plan's exit criterion is met.

| CP | Built | Not shown or missing |
|---|---|---|
| C0 foundation, archiving | Ring adapter (fake client only), manual import, spool and receipts, ledger, volumes and volume move, pause, per-camera permissions, native installer | never run against Ring; installer run on a clean Ubuntu 26.04 VM (install, re-run, reboot), upgrade from an older version untested; user-level install run on the target host; P1/P4/P5 undecided |
| C1 evidence core | idempotent ingest, leased jobs with fencing, coverage, auth and roles, backup/restore/verify, deletion ledger, kill-during-ingest, recovery from interrupted completion and erasure | no power-loss test; disk-full is simulated by a file size limit; interrupted completion and erasure are simulated states, not killed processes |
| C2 timeline | probe, detection and tracking, masked proxies, range playback, en/uk PWA | time mapping unmeasured on real clips; iPhone/Safari unchecked; accessibility has automated checks only, no screen reader |
| C3 Ask | typed tools, core-written statements with citations, coverage limits, chat history, FTS plus embeddings, model gateway, opt-in cloud routing | chat routing, clip descriptions and action verification never run against a real model (no vision preset); golden set is synthetic and tiny |
| C4 identity | enrolment by correction, unknown/likely/confirmed, forget, restrictions, sample removal, visitor promotion, calibration tool | thresholds uncalibrated; no household false-accept or false-reject measurement |
| C5 episodes | time, topology and identity clustering, revisions, split and merge, attention windows, interactions, claimed actions | precision unmeasured on real footage |
| C6 world state | last-seen and stated locations, staleness, routines, insights, digest, Web Push with quiet hours and mute | push delivery through a real push service untested; notifications have no read state |
| C7 supplies | notes, purchases, "ran out", receipt photo and OCR with line review, repeat-purchase hint | OCR measured on rendered receipts only |
| C8 hardening | operations guide, CI, load test, security self-review, encrypted scheduled backup and drill, retention, reprocessing and comparison, metrics, diagnostics | 30-day soak; independent security review; model upgrade regression on real data |

Known weak results: sound recognition found 24 of 55 test clips and no alarms;
speaker
labels are untested for same-gender or overlapping voices. English and Ukrainian
are chosen per stretch between pauses; a switch inside a sentence without a pause
is untested.

## Deviations from the plan

- `/storage` and `/settings` have no endpoints of their own: storage is part of
  `/system`, settings are the privacy and preference endpoints.
- Reprocessed results become current as they arrive. Old results are kept for
  comparison; a candidate model is meant to be scored with `eval/` before it is
  configured. The semantic-revision contract asks for comparison first.
- Episode corrections are split and merge only.
- Cloud routing is implemented but off. Using it needs the owner's approval of
  what it sends (see [OPERATIONS.md](OPERATIONS.md)).
- Out of scope per ADR-0006: distributed workers, LoRA training, plugins, MCP,
  Home Assistant.

## Audio is supplementary (owner direction, 2026-12-24)

Transcripts add context to what the cameras see; they are not a primary source.
A reasonably fast model with adequate accuracy is enough, and perfect accuracy
is not a goal. Keep `speech-whisper-small` as the default: it needs no GPU and
no further change. Camera microphones are expected to do worse than the close
recordings behind [the benchmarks](../workers/BENCHMARKS.md), which has not been
measured.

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
| job claim | 1.0 ms | 4 ms | 19 ms |
| job completion | 31 ms | 53 ms | 70 ms |
| timeline | 45 ms | 61 ms | 72 ms |
| search (lexical, no embeddings) | 50 ms | 76 ms | 94 ms |
| ask (no model, stores history) | 86 ms | 109 ms | 124 ms |
| backup and verify | 0.5 s | 0.5 s | 0.5 s |

Acceptable for one household. Not covered: years of history, embedding vectors at
scale (search compares them exactly), slow disks, long-running readers.

## Open owner decisions and approvals

- P1 to P6 (privacy defaults, export access, server trust, retention and backup,
  notification thresholds).
- Acceptance of the Proposed ADRs.
- Approval before real camera ingestion, identity or audio processing.
- Licence review of model weights and of the GPL x264 inside PyAV wheels before
  any redistribution.

## Needed from the environment

- A vision-capable model preset on the local model server.

## Next

1. Upgrade and restore test on a clean machine.
2. Run descriptions and routing against a local model; measure.
3. After approval: real clips, threshold calibration, then the 30-day soak.
