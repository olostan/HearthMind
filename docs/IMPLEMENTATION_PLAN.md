# Implementation Plan — Release 1

Status: **Proposed** (2026-12-24). Inputs: [PRODUCT_DECISIONS.md](PRODUCT_DECISIONS.md), [ANALYSIS.md](ANALYSIS.md), ADRs 0002–0009. [INVARIANTS.md](INVARIANTS.md) still outranks everything here.

This is the overview. The normative (proposed) behaviour is in the contracts: [source ingest](contracts/SOURCE_INGEST.md), [evidence lifecycle](contracts/EVIDENCE_LIFECYCLE.md), [policy and deletion](contracts/POLICY_AND_DELETION.md), [jobs and compute](contracts/JOB_AND_COMPUTE.md), [semantic revisions](contracts/SEMANTIC_REVISIONS.md), [observability and Ask](contracts/OBSERVABILITY_AND_ASK.md). Stages touching real data may depend on [pending owner decisions](PRODUCT_DECISIONS.md#pending-owner-decisions).

## 1. Definition of Release 1

On the reference box, adults can, in English or Ukrainian, from desktop or phone:

1. browse a timeline of Ring clips and episodes, with playback at the cited moment;
2. search and chat: *what happened, when, where was it last seen, what changed, what are we low on*;
3. see people and pets named when confident, **unknown** otherwise, and correct mistakes;
4. get quiet notifications and a daily digest;
5. trust that every claim links to evidence, or says it cannot know.

## 2. Architecture

```text
 Ring cloud ──► ring-adapter ──► drop folder ◄── manual import
                                     │
 ┌───────────────────────────────────▼──────────────────────────────────┐
 │ hearthd (Go)                                                          │
 │ ingest │ scheduler │ domain + revisions │ projections │ policy gateway│
 │ REST + SSE │ auth │ chat orchestrator │ model gateway │ web assets    │
 └───┬───────────────┬──────────────────────┬───────────────────┬───────┘
     │               │ job protocol         │                   │
  SQLite        python workers         llama.cpp server    evidence volumes
  +FTS5          perception (GPU1)      VLM + chat (GPU0)   hot NVMe / archive HDD
                identity, speech,                          library + manifest
                embeddings                                        │
                                                        other local apps (read-only)
 PWA (React) ◄── HTTPS over LAN / Tailscale
```

Deployment: native systemd services installed and upgraded by one re-runnable setup script ([ADR-0008](adr/0008-native-deployment.md)); containers may come later. Only `ring-adapter` has outbound Internet by default; Web Push and optional cloud chat are explicit additions.

**Shared host (optional, [ADR-0009](adr/0009-optional-shared-compute-coordination.md)):** the diagram shows a dedicated box. When other projects use the GPUs, HearthMind leases them through `resource-leased` and can use an already running `llama.cpp` router instead of its own. GPU work then happens in bursts, and chat may have to wait.

### Repository layout
```text
cmd/hearthd/            internal/{ingest,jobs,domain,projection,policy,chat,models,compute,api,auth,notify,retention}
db/{migrations,queries} schemas/{api,processors,sidecar}
workers/                adapters/ring/          web/
eval/                   deploy/{setup,systemd}  docs/
```

### Configuration
One `hearthmind.yaml` validated at start-up (unknown keys fail), with secrets from files or environment. Covers cameras, locations and topology, volumes, retention, per-camera privacy switches (`identity`, `audio`, `describe`, `cloud_text`), model roles, the optional compute coordinator, sampling rates, thresholds, quiet hours and locale. Operator YAML owns endpoints, resources and secret references; privacy and camera settings are UI-editable, stored versioned in the database, seeded from YAML only when absent and never overwritten by a restart or installer re-run. The effective non-secret configuration and policy version hash goes into every processor run.

## 3. Data model

Additions to [DOMAIN_MODEL.md](DOMAIN_MODEL.md) are marked ★.

| Group | Tables |
|---|---|
| Sources | households, locations, cameras, topology_edges, volumes |
| Evidence | media_assets, evidence_segments, tombstones★, coverage_records★, deletion_ledger★, user_notes★, receipts★ |
| Processing | jobs, processor_definitions, processor_runs, model_definitions, prompt_definitions |
| Perception | tracks, observations, transcripts★, clip_descriptions★ |
| Identity | entities, entity_aliases★, person/pet/visitor profiles, identity_samples, identity_hypotheses |
| Meaning | episodes, episode_revisions, episode_evidence, actions, state_transitions, beliefs |
| Cognition | patterns, insights |
| Search | search_documents★ (text + vector + source revision), image_embeddings |
| Control | corrections, users, sessions, policies, audit_log, outbox_events, chat_sessions, chat_messages, push_subscriptions |

The only database is SQLite ([ADR-0002](adr/0002-languages-and-process-architecture.md)); its path is configuration. Vectors are versioned BLOBs; text search is FTS5.

Rules: revisions are rows, never updates in place; "current" is a view. Vectors record model revision so re-embedding is a new generation. `search_documents` and `beliefs` are projections and can be dropped and rebuilt.

## 4. Pipeline

| Stage | Processor | Output |
|---|---|---|
| Ingest | hash, probe, store, sidecar | media_asset |
| Proxy | thumbnail, preview, browser-playable copy if the codec needs it | derived files |
| Perceive | ~5 FPS detect + track | tracks, observations |
| Attend | score windows, pick keyframes | evidence_segments |
| Listen (if enabled) | speech + sound events | transcripts |
| Identify (if enabled) | face, body, pet appearance | identity_hypotheses |
| Describe | VLM over keyframes, schema-validated JSON | clip_descriptions, candidate actions |
| Index | multilingual embeddings | search_documents |
| Episode | group clips by time, topology, identity, appearance, carried objects | episode revisions |
| Project | deterministic state machines | state_transitions, beliefs |
| Cognize (nightly) | SQL/statistics | patterns, candidate insights |

Two passes keep the system responsive: **fast** (ingest → detect → timeline, target minutes) and **deep** (everything else, may lag hours).

## 5. Search and chat

The model never writes SQL and never reads tables. `hearthd` runs a bounded loop over typed, read-only tools, authorised per call: `resolve_time`, `resolve_entity`, `search_clips`, `list_episodes`, `get_episode`, `last_seen`, `presence_timeline`, `routine_stats`, `supply_estimate`, `explain`, `get_coverage`. Tools appear only when their checkpoint is reached ([capability matrix](contracts/OBSERVABILITY_AND_ASK.md)).

- Structured filters first, then hybrid ranking. Time phrases resolve in code in the household time zone.
- Tools return typed claims with origin, uncertainty, evidence/revision refs and coverage. The model verbalises them; counts, times, identity and coverage are checked or rendered deterministically. A citation must support its specific claim.
- Negative and last-seen answers state the searched range and its limits.
- Untrusted text is data. A chat correction is only a proposal until confirmed.
- Without a model, search, filters and typed views still work. There is no automatic cloud fallback.

## 6. API

```text
/api/v1  auth · cameras · assets · assets/{id}/media (range requests) · timeline
         episodes · entities · entities/{id}/history · search · chat/sessions
         corrections · review-queue · insights · coverage · jobs · processors
         settings · privacy · storage · events (SSE)
/internal/v1  jobs/claim · jobs/{id}/heartbeat · complete · fail · workers
/healthz /readyz /metrics
```
Media is served only through authorised endpoints. Roles are enforced in the query layer, so search and chat cannot leak what a screen would hide.

## 7. Web app

| Screen | Phone | Desktop |
|---|---|---|
| Today (digest, attention needed) | card stack | two columns |
| Timeline | vertical feed, filter sheet | camera swimlanes + detail pane |
| Ask | full-screen chat, citations open a player sheet | chat beside evidence player |
| Review (who is this? wrong label?) | swipe queue | keyboard-driven grid |
| People & pets | list → history | list + history |
| Evidence/episode | player, moments, "why?" | plus provenance tree |
| System (backlog, storage, Ring health, privacy, models) | summary | full |

Bottom navigation on phones, side rail on desktop. Installable PWA; offline shows the shell only and caches no video. English and Ukrainian strings from the start. WCAG 2.2 AA as the target.

Notifications: in-app via SSE; Web Push with generic text ("HearthMind has something new"). Ranked and rate-limited, with quiet hours and per-type mute. **Operational alerts** (Ring auth broken, disk low, backup failed) are separate and not muted by insight preferences.

## 8. Work plan

One release. Checkpoints are deployed and used, not shipped. Each work package ends with tests and docs.

### Dependencies

```text
C0 safe archiver ──► C1 evidence core ──► C2 timeline ──► C3 Ask ──► C4 identity ──► C5 episodes ──► C6 state ──► C7 supplies ──► C8 final soak
   (lease spike)        (full compute)
```
After the C1 job protocol is stable, web, perception and chat work can proceed in parallel, and later stages can be designed early; a stage's **gate** still needs its predecessors, and no stage may assume a later capability. Privacy, retention, backup, recovery and deletion are introduced where first needed; C8 repeats and soaks them.

| Stage | Required before use on real data | Gate |
|---|---|---|
| C0 | minimum private native setup, camera allowlist, retention/quota/backup decision (P1, P4, P5), spool ledger with receipts and recovery, isolated credentials, operator status and alerts, lease client before any shared-GPU benchmark | restart and crash recovery; backfill accounted against enumerated history; hash inventory; no silent loss; no unapproved camera |
| C1 | ingest consistency, job protocol, coverage, policy enforcement, local auth, basic backup and restore, compute integration | crash injection across database and files; duplicate events and attempts; access tests; lease contract; C0 import with equal hashes |
| C2 | policy-aware perception, authorised proxies and range serving, PWA | evidence time mapping; two languages; no unauthenticated data route; degraded retrieval |
| C3 | model registry and trust policy, masks before processing, description/transcript policy, typed tools and citations, retrieval | bilingual answerability, attribution and unsupported assertions; coverage; privacy and injection; missing model |
| C4 | explicit enrolment and visitor defaults (P1), forget/removal, corrections and invalidation, review | per-class false accept/reject and unknown; forget verified end to end including indexes and replay |
| C5 | temporal attention, structured actions, revisioned cross-camera fusion, split/merge | precision first; ambiguity; provenance; downstream correction |
| C6 | typed time-aware projections, coverage-aware statistics | stale → unknown; late contradiction; patterns show N and method; notification safety |
| C7 | receipts, notes, corrections; honest scope | purchase versus consumption; no invented quantities |
| C8 | all of the above already in use | volume move and repeated restore; model upgrade regression; security review; 30-day representative soak |

### Work packages

| WP | Content | Done when |
|---|---|---|
| **0.1** | Safe archiver per [SOURCE_INGEST](contracts/SOURCE_INGEST.md) §4, 2FA, token refresh, reconciliation, backfill of provider-visible history for allowlisted cameras; manual import | No unexplained differences against enumerated provider recordings; range recorded |
| **0.2** | Lease client spike (before any shared-GPU run); bench on authorised clips: decode, detector, tracker, VLM temporal correctness, speech (uk/en), embeddings, reload and lease wait | Written results with exact model identities; thresholds set before tuning |
| **0.3** | Measure volume, codecs, night quality, what cameras see | A1–A3 confirmed or corrected |
| **0.4** | Toolchain, CI, setup script and units, schema generation | Clean install, safe re-run, health checks |
| **1.1** | SQLite schema and migrations, connection policy | Up/down on empty and snapshot database; pragmas and FTS5 verified at start-up |
| **1.2** | Staged ingest, library, sidecars, manifest, C0 import | Re-ingest creates nothing; counts and hashes match |
| **1.3** | Job queue, fencing, staged artifacts, clients | Crash and fencing tests |
| **1.4** | Accounts (Argon2id), sessions, CSRF, roles, worker tokens, audit; HTTPS over VPN | No unauthenticated data route |
| **1.5** | Coverage records and source health; policy engine | Outage gives a gap and alert; deny-by-default tests |
| **1.6** | Compute coordinator `none` and `resource-leased`; needed before shared-host GPU deployment | [JOB_AND_COMPUTE](contracts/JOB_AND_COMPUTE.md) §5 |
| **1.7** | Online backup and first restore drill; deletion ledger | Integrity-checked restore to a clean installation |
| **1.8** | SQLite load and failure validation ([gate](adr/0002-languages-and-process-architecture.md#database-sqlite-owner-direction-2026-12-24)), repeated once search and projections exist | Report with latency, backlog and WAL figures against stated targets |
| **2.1** | Perception: detect, track, attention windows | Golden-corpus baseline |
| **2.2** | Proxies, authorised range serving, player at timestamp | Plays on phone and desktop |
| **2.3** | PWA shell, Timeline, System, SSE | New clip appears without reload |
| **3.1** | Model gateway, registry, trust enrolment, prompts | Provider swap by config |
| **3.2** | Descriptions and transcripts under policy; verification pass | Invalid output never persisted |
| **3.3** | Embeddings (generation-aware), hybrid search, aliases | Bilingual retrieval target |
| **3.4** | Typed tools, claims, coverage statements, chat UI | Attribution and unsupported-assertion gates |
| **4.1** | Enrolment, hypotheses, visitor expiry | False accept/reject under agreed limits |
| **4.2** | Review queue, all correction types, invalidation | Correction updates search, episodes, chat |
| **4.3** | Forget/erase identity, safe logs; transparency, pause, masks UI | Forget verified end to end |
| **5.1** | Topology and cross-camera association | False merges under target |
| **5.2** | Episodes, revisions, split/merge | Grocery-arrival scenario |
| **6.1** | Presence, last-seen, location beliefs | Stale decays to unknown |
| **6.2** | Coverage-aware routine statistics | N, window, method shown |
| **6.3** | Insights, digest, Web Push | Dismissals suppress repeats |
| **7.1** | Receipts and "bought / ran out" input as evidence | Reviewable and correctable |
| **7.2** | Supply beliefs and suggestions | Observed, user-said, inferred and unknown separated |
| **8.1** | Retention, pins, eviction, archive-volume migration (pulled forward when the disk arrives) | Hashes verified |
| **8.2** | Repeat restore on a clean machine; upgrade with pre-migration backup | Succeeds |
| **8.3** | Reprocessing and model comparison UI | Old revisions inspectable |
| **8.4** | Security review, privacy tests, soak | Release gate |

### Capabilities and degraded operation

| Condition | Still works | Unavailable, shown as such |
|---|---|---|
| No GPU granted | archive, timeline, structured/lexical search, corrections, light CPU work | GPU perception backlog, VLM, local chat |
| No LLM | tool-backed typed views and search | prose answers, descriptions |
| No embedding model | structured and lexical search | semantic ranking |
| Source outage | everything already held; coverage shows the gap | new recordings |
| Checkpoint not reached | earlier capabilities | explicit `unsupported_capability` |

Policy/configuration authority and pause semantics: [POLICY_AND_DELETION](contracts/POLICY_AND_DELETION.md).

## 9. Quality

- **Corpus:** private, owner-authorised, outside Git; synthetic fixtures for contract tests and public CI. Separate tuning, fixed held-out and recent-drift sets. Day/night/weather, several people, similar pets, known/unknown visitors, short interactions, ambiguous objects, gaps and outages, false detections, cross-camera sequences, uk/en speech if authorised, bilingual questions and aliases. Correction-derived examples need permission, review and deduplication, and are removed when their source is.
- **Benchmarks:** each stage end to end on the actual hardware, in dedicated, shared and degraded profiles: decode and detector rate, adaptive windows, VLM prompt limits, speech, embeddings, memory, reload and lease wait, lag versus arrival rate.
- **Registry:** exact model and weight checksum, quantisation, modalities, tokenizer/embedding dimension and normalisation, prompt version, licence, runtime. Compare upgrades side by side; never change stored vectors or authority silently. ADR-0007 picks remain candidates.
- **Semantic metrics:** attribution correctness, unsupported-assertion rate, temporal ordering, calibrated abstention and answerable coverage, bilingual quality, per-person/pet-class false accept/reject and unknown, cross-camera false merge/split, contradiction and staleness, correction propagation, false anomalies, insight noise.
- **Database gate:** the [SQLite validation gate](adr/0002-languages-and-process-architecture.md#database-sqlite-owner-direction-2026-12-24) must pass before the choice is called validated, and again at C8.
- **Zero-tolerance:** privacy, security, deletion and corruption invariants are pass/fail, not averages.
- Numeric targets are set after C0 measurements and before optimising against the held-out set, with owner confirmation.
- **Release gate:** 30 days unattended; no unexplained differences against enumerated provider recordings; no lost or duplicated evidence; backlog age within the objective for the available lease share; every factual statement supported or marked unknown; identity error rates within limits; restore drill passed; denied data never crosses a boundary.

## 10. Stability checklist

Health checks and systemd restart policies; bounded memory per service; GPU out-of-memory classified as `resource` and retried with smaller batch; model server restart without job loss; disk-low guard; NTP required (timestamps matter); pinned versions and model checksums; structured logs with ids only; one-command diagnostics bundle without household content.

## 11. Risks

| # | Risk | Response |
|---|---|---|
| R1 | One large release stalls or integrates badly | Daily use of each checkpoint; the owner may explicitly re-scope |
| R2 | Ring breaks or restricts the unofficial API | Isolated adapter, folder import, alert within 6 h; consider local cameras |
| R3 | 12 GB models too weak for Ukrainian chat or description | Bench in 0.2; larger model split across both GPUs for deep passes; opt-in cloud text |
| R4 | Faces rarely usable | Appearance + continuity + review queue; accept unknown |
| R5 | Food answers disappoint | Receipts and notes; drop camera-only inventory claims |
| R6 | Family discomfort | Per-camera switches, pause/privacy mode, "forget" action, visible indicator of what is processed |
| R7 | Backlog grows without bound | Priorities, skip rules for near-duplicate clips, measured throughput on System screen |
| R8 | Other tenants hold the GPUs for long periods, or ignore leases | Low-priority bursts, CPU fallback for light work, visible wait reason, `resource` retries |

## 12. Next step

Lead-architect re-review of these contracts, then accept or amend ADRs 0002–0009 and resolve P1–P6. Synthetic-data implementation need not wait; real data does.
