# Implementation Plan — Release 1

Status: **Proposed** (2026-12-24). Inputs: [PRODUCT_DECISIONS.md](PRODUCT_DECISIONS.md), [ANALYSIS.md](ANALYSIS.md), ADRs 0002–0009. [INVARIANTS.md](INVARIANTS.md) still outranks everything here.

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
 PostgreSQL     python workers         llama.cpp server    evidence volumes
 +pgvector      perception (GPU1)      VLM + chat (GPU0)   hot NVMe / archive HDD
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
One `hearthmind.yaml` validated at start-up (unknown keys fail), with secrets from files or environment. Covers cameras, locations and topology, volumes, retention, per-camera privacy switches (`identity`, `audio`, `describe`, `cloud_text`), model roles, the optional compute coordinator, sampling rates, thresholds, quiet hours and locale. Privacy and camera settings are editable in the UI and stored versioned in the database; the effective configuration hash goes into every processor run.

## 3. Data model

Additions to [DOMAIN_MODEL.md](DOMAIN_MODEL.md) are marked ★.

| Group | Tables |
|---|---|
| Sources | households, locations, cameras, topology_edges, volumes |
| Evidence | media_assets, evidence_segments, tombstones★, coverage_gaps★, user_notes★, receipts★ |
| Processing | jobs, processor_definitions, processor_runs, model_definitions, prompt_definitions |
| Perception | tracks, observations, transcripts★, clip_descriptions★ |
| Identity | entities, entity_aliases★, person/pet/visitor profiles, identity_samples, identity_hypotheses |
| Meaning | episodes, episode_revisions, episode_evidence, actions, state_transitions, beliefs |
| Cognition | patterns, insights |
| Search | search_documents★ (text + vector + source revision), image_embeddings |
| Control | corrections, users, sessions, policies, audit_log, outbox_events, chat_sessions, chat_messages, push_subscriptions |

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

The model never writes SQL and never reads tables. `hearthd` runs a bounded tool loop over typed, read-only, role-filtered tools:

`resolve_time`, `resolve_entity`, `search_clips`, `list_episodes`, `get_episode`, `last_seen`, `presence_timeline`, `routine_stats`, `supply_estimate`, `explain`, `get_coverage`.

- Retrieval: structured filters first, then hybrid ranking (dense + trigram/keyword).
- Time phrases ("yesterday evening", «минулого вівторка») resolve in code using the household timezone.
- The answer is structured: statements, each labelled `observed`, `inferred`, `user_said` or `unknown`, with evidence ids. `hearthd` rejects ids that no tool returned.
- Every negative or "last seen" answer includes coverage: "no recording shows it; the garage camera was offline 14:00–16:00".
- Transcripts, OCR and descriptions are quoted to the model as untrusted data.
- "That was actually Olena" produces a **proposed correction** that the user confirms with a button.
- With no model available, search and filters still work.

Questions are answered within the session; conversation history is not household evidence.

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

One release; checkpoints are deployed and used, not shipped. Each work package ends with tests and docs.

### C0 — Spikes and the archiver (do first)
| WP | Content | Done when |
|---|---|---|
| 0.1 | Ring adapter writing clips + metadata to disk; 2FA, token refresh, reconciliation; **backfill of all history Ring still holds**, using the household's own account and subscription | Backfill complete and its earliest date recorded; 7 days with no missing clips against Ring history |
| 0.2 | Model bench with real clips, holding GPU leases where the host is shared: detector, VLM, speech (uk/en), embeddings, model reload time | Written results; role defaults and vision preset chosen |
| 0.3 | Measure clip volume, codecs, night quality, what each camera actually sees | Assumptions A1–A3 confirmed or corrected |
| 0.4 | Toolchain, CI, setup script and systemd units, schema generation | Script installs on a clean VM, re-runs safely, services pass health checks |

WP 0.1 comes first: every day without it is history that Ring will delete.

### C1 — Evidence core
| WP | Content | Done when |
|---|---|---|
| 1.1 | Migrations: sources, evidence, processing, control | Up/down on empty and snapshot DB |
| 1.2 | Drop-folder ingest, dedup, library, sidecars, manifest; backfill of C0 clips | Re-running ingest creates nothing new |
| 1.3 | Job queue + protocol, Go and Python clients | Crash and fencing tests pass |
| 1.4 | Local accounts (Argon2id, sessions, CSRF), roles, HTTPS over VPN, audit log | No unauthenticated data route |
| 1.5 | Coverage gaps and Ring health | Unplugging network creates a gap and an alert |
| 1.6 | `ComputeCoordinator`: `none` and `resource-leased` (Go and Python), leased GPU jobs; **needed before any GPU work on a shared host** | ADR-0009 contract tests pass; HearthMind runs unchanged with `none` |

### C2 — Timeline
| WP | Content | Done when |
|---|---|---|
| 2.1 | Perception worker: detect, track, keyframes | Golden-corpus baseline recorded |
| 2.2 | Proxies, range serving, player at timestamp | Plays on iPhone, Android, desktop |
| 2.3 | PWA shell, Timeline, System screens, SSE | A new clip appears without reload |

### C3 — Ask
| WP | Content | Done when |
|---|---|---|
| 3.1 | Model gateway, llama.cpp (managed or external), prompt registry | Provider swap by config |
| 3.2 | Descriptions and transcripts, per-camera switches | Invalid output never persisted |
| 3.3 | Embeddings, hybrid search, aliases | Bilingual retrieval set meets target |
| 3.4 | Chat tool loop, citations, coverage statements, chat UI | Golden questions: no uncited factual statement |

### C4 — Who
| WP | Content | Done when |
|---|---|---|
| 4.1 | Enrolment (people, pets), face and appearance hypotheses, visitor expiry | False-accept rate under owner-agreed limit |
| 4.2 | Review queue and all correction types with replay | Correction updates search, episodes, chat |
| 4.3 | Biometric deletion and export-safe logging | "Forget this person" verified end to end |

### C5 — Stories
| WP | Content | Done when |
|---|---|---|
| 5.1 | Topology editor, cross-camera association | Precision favoured: false merges under target |
| 5.2 | Episode reconstruction, revisions, split/merge UI | Grocery-arrival scenario works on real clips |

### C6 — State, routines, notifications
| WP | Content | Done when |
|---|---|---|
| 6.1 | Presence, last-seen, object location beliefs with expiry | Stale beliefs decay to unknown |
| 6.2 | Routine statistics that exclude coverage gaps; changes | Each pattern shows N, window, method |
| 6.3 | Insights, ranking, daily digest, Web Push | Dismissals suppress repeats |

### C7 — Food and supplies
| WP | Content | Done when |
|---|---|---|
| 7.1 | Receipt photo and "we bought / ran out" input (chat or form) as Evidence | Receipt lines reviewable and correctable |
| 7.2 | Supply beliefs from receipts, notes, arrivals; restock and meal suggestions | Output separates observed, user-said, inferred, unknown; no invented quantities |

### C8 — Release hardening
| WP | Content | Done when |
|---|---|---|
| 8.1 | Retention, pinning, eviction, **archive volume migration** to a large HDD | All hashes verified after move |
| 8.2 | Backup (database, config, enrolment) off the data disk; restore drill; upgrade with pre-migration backup | Restore on a clean machine succeeds |
| 8.3 | Reprocessing UI, model upgrade comparison | Old revisions remain inspectable |
| 8.4 | Security review, privacy tests, 30-day soak | Release gate below |

WP 8.2 should be done early in practice, as soon as C1 holds data worth keeping. 8.1 can be pulled forward whenever the disk arrives.

Parallel tracks once 1.3 is stable: web, perception, chat. C4 does not block C5 design, but C5 acceptance needs identity.

## 9. Quality

- **Golden corpus** outside Git: start labelling in C0 from real clips; corrections made in the UI can be exported into it. Include night, rain, multiple people, similar pets, Ukrainian and English speech, and about 50 bilingual questions with expected evidence.
- **Tests:** domain unit tests; integration tests against a real PostgreSQL instance; worker crash injection; contract tests between Go, Python and TypeScript; browser end-to-end on phone and desktop sizes; privacy tests.
- **Release gate:** 30 days unattended; no lost or duplicated clips; backlog drains daily; every chat statement cited or marked unknown; identity false-accept within limit; restore drill passed; denied data never reaches cloud adapters.

Numeric targets are set after C0 measurements; inventing them now would be false precision.

## 10. Stability checklist

Health checks and systemd restart policies; bounded memory per service; GPU out-of-memory classified as `resource` and retried with smaller batch; model server restart without job loss; disk-low guard; NTP required (timestamps matter); pinned versions and model checksums; structured logs with ids only; one-command diagnostics bundle without household content.

## 11. Risks

| # | Risk | Response |
|---|---|---|
| R1 | One large release stalls or integrates badly | Daily use of each checkpoint; C0–C3 are complete product on their own if re-scoped |
| R2 | Ring breaks or restricts the unofficial API | Isolated adapter, folder import, alert within 6 h; consider local cameras |
| R3 | 12 GB models too weak for Ukrainian chat or description | Bench in 0.2; larger model split across both GPUs for deep passes; opt-in cloud text |
| R4 | Faces rarely usable | Appearance + continuity + review queue; accept unknown |
| R5 | Food answers disappoint | Receipts and notes; drop camera-only inventory claims |
| R6 | Family discomfort | Per-camera switches, pause/privacy mode, "forget" action, visible indicator of what is processed |
| R7 | Backlog grows without bound | Priorities, skip rules for near-duplicate clips, measured throughput on System screen |
| R8 | Other tenants hold the GPUs for long periods, or ignore leases | Low-priority bursts, CPU fallback for light work, visible wait reason, `resource` retries |

## 12. Next step

Accept or amend ADRs 0002–0009, then start WP 0.1.
