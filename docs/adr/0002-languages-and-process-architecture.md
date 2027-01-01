# ADR-0002: Go core, Python workers, React web app

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

The system must run unattended for years on one home box, serve a desktop and mobile web app, push live updates, and drive GPU models. The ML ecosystem and the Ring library are Python.

## Decision drivers

- Stability of the long-running, state-owning process.
- Access to ML libraries.
- Few moving parts.
- Contracts that coding agents can implement and test independently.

## Considered options

### A. All Python
One language, fastest start. But the durable core (leases, revisions, streaming, concurrency) then depends on runtime discipline, and a heavy ML dependency tree sits close to the process that owns household state.

### B. Go core + Python workers
Static binary for state, API and scheduling; Python isolated in disposable processes. Costs two toolchains and an explicit contract between them.

### C. All Go (ONNX runtime, llama.cpp bindings)
Small deployment, but fights the ML ecosystem and would still need Python for Ring.

## Decision

**Option B.**

| Component | Technology | Owns |
|---|---|---|
| `hearthd` | Go | domain, the SQLite database (sole owner), job scheduling, projections, corrections, auth, policy, REST + SSE, serves web assets, chat orchestration |
| workers | Python (`uv`, Pydantic) | decode, detection, tracking, faces, speech, embeddings, VLM calls, evaluation |
| `ring-adapter` | Python | Ring auth, event listening, download. No database access |
| model server | `llama.cpp` server | vision-language and text generation |
| database | SQLite (WAL, FTS5), embedded in `hearthd` | system of record, queue, search |
| web | React + TypeScript + Vite, installable PWA | UI |

Rules:
- Workers and `ring-adapter` never open the database. They use the job protocol (ADR-0003), with individual revocable tokens, attempt-scoped input reads and no full-library mount.
- GPU acceleration is optional for correctness. Without a GPU or a model, evidence, timeline, structured and lexical search and corrections still work.
- OpenAPI describes the HTTP APIs; JSON Schema describes processor payloads. Types are generated for Go, Python and TypeScript.
- Go libraries: `database/sql` with `modernc.org/sqlite`, versioned embedded SQL migrations (`goose` or equivalent; `sqlc` optional), `oapi-codegen`, `log/slog`, Prometheus client. No ORM. (Resolves Q2 and Q3.)

### React, not Lit
Lit is smaller and standards-based (Home Assistant uses it). React is chosen for the breadth of accessible components, list virtualisation, data caching and agent familiarity that a timeline-and-chat app needs. Revisit only if the UI must embed inside Home Assistant.

### Live updates
Server-Sent Events. Events are written to an outbox table in the same transaction as the change, so clients resume with `Last-Event-ID`. SSE carries identifiers and types, authorised per subscriber; the client fetches content with normal authorised requests and resyncs when its cursor is too old ([contract](../contracts/OBSERVABILITY_AND_ASK.md)). HTTPS with HTTP/2 is required (HTTP/1.1 limits a browser to about six connections per origin). Chat answers stream over their own request.

### Access and notifications
No public exposure. Tailscale (or WireGuard plus a local CA) gives HTTPS, which service workers and Web Push require. Tailscale HTTPS certificates put the machine name in public certificate-transparency logs, so choose a neutral name. Push payloads contain no household content.

### Database: SQLite (owner direction, 2026-12-24)

The owner directs that SQLite is the only database backend ([amendment](https://github.com/olostan/HearthMind/pull/3#issuecomment-8049685409)). This replaces the earlier PostgreSQL proposal. No second backend and no portability layer.

- **Driver:** `modernc.org/sqlite` (CGO-free) behind `database/sql`. A C-based driver only if benchmarks or extension compatibility justify it. Pin and verify the SQLite version and compile options, FTS5 included. No server, listener, credentials or `sqlite3` executable at runtime.
- **Configuration:** a database **file path**, not a URL. The file is on the core host's local SSD/NVMe, never NFS/SMB.
- **Concurrency:** one writer connection using `BEGIN IMMEDIATE`, plus a bounded read pool. WAL, `foreign_keys=ON` on every connection, `synchronous=FULL`, bounded busy timeout. Transactions are short and never span network calls, inference or media IO. Long readers must not starve checkpoints.
- **Search:** FTS5 (`unicode61`, plus evaluated trigram/substring indexing, normalisation and aliases; Ukrainian and English benchmarked separately). Embeddings are typed, versioned BLOBs with model, generation, dimension, metric and normalisation; exact search over policy-filtered candidates first. `sqlite-vec` (pre-v1) or another rebuildable embedded index only if measurements require it. Search indexes are derived, scoped to authorised current revisions.
- **Backup:** SQLite online backup API or `VACUUM INTO`, never a copy of a live `.db` file; verified with integrity checks and restore tests.
- Media stays on the evidence filesystem, not in the database.

**Validation gate.** The choice is not validated until concurrent ingest, job claim/heartbeat/complete, projection/correction/outbox and timeline/search run on target hardware with backlog and reprocessing bursts on a growing database. Report throughput, p95/p99 write and read latency, busy retries, queue and backlog age, WAL/checkpoint behaviour, disk and memory. Exercise process kill, disk full, duplicate completion, stale generations, long readers, backup/restore and privacy invalidation, against targets derived from measured arrival rates. A reproducible, unresolvable limitation goes to the owner with evidence and alternatives; only then is a private containerised PostgreSQL reconsidered.

## Consequences

**Positive:** stable core; ML churn is contained; workers can later move to other machines.
**Negative:** two languages; schema generation must be kept honest in CI.

## Invariant impact
I-12, I-13, I-14, I-20.

## Privacy/security impact
Python ML dependencies run without database credentials or outbound network access.

## Rollback / supersession
Any worker can be replaced behind the job protocol. Replacing the core language is a rewrite.

## Validation
Contract tests in CI; 30-day unattended run with crash injection; measured idle memory of `hearthd`.
