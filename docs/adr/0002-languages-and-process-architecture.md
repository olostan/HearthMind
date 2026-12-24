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
| `hearthd` | Go | domain, PostgreSQL, job scheduling, projections, corrections, auth, policy, REST + SSE, serves web assets, chat orchestration |
| workers | Python (`uv`, Pydantic) | decode, detection, tracking, faces, speech, embeddings, VLM calls, evaluation |
| `ring-adapter` | Python | Ring auth, event listening, download. No database access |
| model server | `llama.cpp` server | vision-language and text generation |
| database | PostgreSQL + `pgvector` + `pg_trgm` | system of record, queue, search |
| web | React + TypeScript + Vite, installable PWA | UI |

Rules:
- Workers never connect to PostgreSQL. They use the job protocol (ADR-0003), with individual revocable tokens, attempt-scoped input reads and no full-library mount.
- GPU acceleration is optional for correctness. Without a GPU or a model, evidence, timeline, structured and lexical search and corrections still work.
- OpenAPI describes the HTTP APIs; JSON Schema describes processor payloads. Types are generated for Go, Python and TypeScript.
- Go libraries: `pgx`, `sqlc`, `goose`, `oapi-codegen`, `log/slog`, Prometheus client. No ORM. (Resolves Q2 and Q3.)

### React, not Lit
Lit is smaller and standards-based (Home Assistant uses it). React is chosen for the breadth of accessible components, list virtualisation, data caching and agent familiarity that a timeline-and-chat app needs. Revisit only if the UI must embed inside Home Assistant.

### Live updates
Server-Sent Events. Events are written to an outbox table in the same transaction as the change, so clients resume with `Last-Event-ID`. SSE carries identifiers and types, authorised per subscriber; the client fetches content with normal authorised requests and resyncs when its cursor is too old ([contract](../contracts/OBSERVABILITY_AND_ASK.md)). HTTPS with HTTP/2 is required (HTTP/1.1 limits a browser to about six connections per origin). Chat answers stream over their own request.

### Access and notifications
No public exposure. Tailscale (or WireGuard plus a local CA) gives HTTPS, which service workers and Web Push require. Tailscale HTTPS certificates put the machine name in public certificate-transparency logs, so choose a neutral name. Push payloads contain no household content.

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
