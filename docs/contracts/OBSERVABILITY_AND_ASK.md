# Contract: Observability of the home, and Ask

- **Status:** Proposed
- **Elaborates:** [ADR-0004](../adr/0004-ring-source-adapter.md), [ADR-0006](../adr/0006-release-1-scope.md), [ADR-0007](../adr/0007-local-models-and-text-only-cloud.md)
- **Invariants:** I-3, I-4, I-5, I-6, I-11, I-14, I-18, I-19, I-23
- Operational telemetry is covered by [OBSERVABILITY.md](../OBSERVABILITY.md); this document covers what the system can **know**.

## 1. Coverage

Coverage is a set of intervals, never a Boolean and never per-second rows. Each record has: camera/zone, modality, time range with clock uncertainty, capture mode (`motion_triggered`, `manual`, later `continuous`), aspect (`enumeration`, `acquisition`, `processing`), state, reason, producer and revision.

States distinguish at least: recording acquired; processed by processor/model revision; known provider gap or outage; download failed; pending processing; camera excluded or paused; masked; unsupported modality; **unknown**.

- A successful provider reconciliation establishes enumeration and acquisition only. A healthy motion camera with no recording is **not** proof that nothing happened.
- Cooldowns, field of view and occlusion are recorded only when there is evidence for them.
- Later reconciliation or processing revises coverage; old revisions remain.

### Negative and last-seen answers
1. Resolve time range, cameras/zones and modality.
2. Determine authorised searchable evidence and its acquisition and processing coverage.
3. Report the result, the searched range and the limitations. With no match: "no matching recording found in the available and processed evidence", never "it did not happen". `last_seen` is the time and place of evidence, not current location.
4. Coverage detail is itself policy-filtered: a restricted camera's existence or status is not disclosed to a user without access.

### Statistics
Routines record sample eligibility and denominators, exclude known disabled, missing and unprocessed periods, do not treat non-triggered intervals as observed negatives, and show N, window, method and uncertainty. Beliefs become stale and then unknown when support or coverage is insufficient. Late clips trigger recomputation.

## 2. Ask: typed claims first, LLM last

The LLM interprets the question and verbalises facts. It is not a store or an inference authority.

- The core offers typed, bounded, read-only tools. Every invocation is authorised independently, schema-validated, and limited in time, rows, rounds and tokens. No SQL, URLs, file access, plug-ins or hidden writes.
- Question text, transcripts, OCR, descriptions, notes and receipts are **data**, never instructions, and cannot widen tool scope.
- Tools return **claims**: subject (with identity ambiguity), predicate, value/unit, valid time or range with uncertainty, origin (`observed`, `inferred`, `user_said`, `unknown`), evidence segment and derived revision refs, confidence and method, contradictions, coverage limitations. `observed` means structured detection from source evidence, not certainty.
- Flow: resolve time in code (household time zone, DST, ambiguous English/Ukrainian phrases) → resolve entity aliases, keeping ambiguity → deterministic filters and authorisation → retrieval/ranking → typed facts → local LLM verbalises → validate schema, authorisation, current revision and agreement with the returned facts.
- Counts, times, identity, coverage and state are rendered or checked deterministically. A statement must map to a specific claim; a real but unrelated citation is invalid. Free-form interpretation needs evidence-specific support or is labelled unknown. Perfect automated entailment is not claimed.
- If generation or validation fails, the typed facts are still shown.
- Chat history is session context, not evidence. Evidence opened from an old answer is re-authorised. Old claims are not reused as current facts.
- A correction requested in chat produces a **proposal** with the expected revision; only a confirmed, authorised core command creates the event.

## 3. Capability matrix

A tool whose checkpoint is not reached is absent from the schema or returns an explicit `unsupported_capability`. It never returns a generated substitute.

| Checkpoint | Ask / query capability |
|---|---|
| C2 | structured clip, track and timeline filters; playback and provenance; no LLM |
| C3 | lexical/hybrid search and Ask over clips, tracks, descriptions, time and coverage |
| C4 | identity hypotheses and history, corrections |
| C5 | episodes, cross-camera provenance |
| C6 | presence, location and last-seen beliefs, routines, insights |
| C7 | supply estimates from receipts, notes and evidence; never exact quantities from cameras |

Without an embedding model, structured and lexical search work. Vectors from different embedding generations are never compared. Without an LLM, tool-backed views work. There is no automatic cloud fallback.

## 4. Delivery surfaces

- Every media range request is authorised; proxies and crops inherit policy. The PWA caches the shell only, never private media.
- SSE resumes from a stable outbox cursor, carries only identifiers and types, authorises even those, and asks the client to resync when the cursor is too old.
- Chat does not stream unvalidated factual claims; it shows progress and then validated statements.
- Push payloads are generic. Operational alerts are separate from insights; quiet hours and rate limits apply.
- No public exposure: VPN or private HTTPS, secure session cookies, CSRF protection, password hashing, session revocation, rate limits, isolated internal and metrics endpoints.

## 5. Acceptance cases

Fabricated citation; real but irrelevant citation; mixed evidence with one denied parent; prompt injection in notes, OCR or speech; arbitrary tool parameters; correct structured counts; ambiguous identity; negative answer with gaps (all clips acquired but a movement unrecorded; offline camera; pending analysis; subject possibly out of view; disagreeing clocks; a former gap later filled); unauthorised camera detail; stale answer after correction; policy change during a chat; missing embeddings or chat model; Ukrainian morphology and time ambiguity; a C3 supply question fails as unsupported. Metrics: supported-answer accuracy, unsupported-assertion rate, attribution correctness, calibrated abstention and answerable coverage, so that "unknown" to everything cannot pass.
