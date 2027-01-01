# Product Decisions (grilling record)

Recorded 2026-12-24 from an owner interview in the "grilling" style (rounds of decisions, each with a recommended answer).
These are product inputs to [IMPLEMENTATION_PLAN.md](IMPLEMENTATION_PLAN.md). Architectural consequences are in ADRs 0002–0009.

## Decisions

| # | Question | Owner decision | Consequence |
|---|---|---|---|
| D1 | Video source | **Ring** cameras, behind a source adapter | [ADR-0004](adr/0004-ring-source-adapter.md) |
| D2 | Target hardware | Reference profile: one Linux box with **two 12 GB-class GPUs** | Local VLM and chat from the first release; CPU-only stays a degraded profile |
| D3 | First release must do | Searchable timeline + chat, **and** who/when (people, pets), **and** cross-camera stories | [ADR-0006](adr/0006-release-1-scope.md) |
| D4 | Questions to be best at | What happened/when; where is/last seen; routines and changes; food and supplies | All four drive the schema and evaluation corpus |
| D5 | Ring ingestion | Unofficial auto-download **early**, with folder import as a fallback that always works. Risk accepted | Downloader is the first thing built |
| D6 | Cloud AI | **Text only, opt-in**, off by default. Video, frames, audio and faces never leave | [ADR-0007](adr/0007-local-models-and-text-only-cloud.md) |
| D7 | Users | Adults with per-person logins; admin and adult roles from day one | Child/guest roles deferred |
| D8 | Delivery | **One big release**, not successive slices (the recommendation was slices) | Internal checkpoints only; see risk R1 in the plan |
| D9 | Other local apps | **Readable folder tree with sidecars** | [ADR-0005](adr/0005-evidence-library-and-retention.md). HTTP change feed, MCP and Home Assistant are later |
| D10 | Retention | **Configurable**; a large, slower archive disk can be added after the system works, so long retention must be possible | Tiered, relocatable storage |
| D11 | Remote access | VPN (Tailscale/WireGuard) + Web Push that carries no content; SSE in the open app | [ADR-0002](adr/0002-languages-and-process-architecture.md) |
| D12 | Languages | Supported locales include **English and Ukrainian** (UI, chat, speech) | Multilingual models; Ukrainian evaluation set required |
| D13 | Deployment | A maintained setup script now; Docker may be added later | [ADR-0008](adr/0008-native-deployment.md) |
| D14 | Shared host | Other projects use the GPUs and `llama.cpp`; integrate optionally with `resource-leased` | [ADR-0009](adr/0009-optional-shared-compute-coordination.md), NFR-16 |
| D15 | Database | **SQLite as the only database backend** (supersedes the PostgreSQL proposal) | [ADR-0002](adr/0002-languages-and-process-architecture.md), validation gate |
| D16 | Project licence | **Apache-2.0** (2026-12-30); model weights and third-party code keep their own licences | [LICENSE](../LICENSE), [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md) |

Details of a particular home (hardware, cameras, disks) do not belong in this public repository. Keep them in the git-ignored `HOUSEHOLD.local.md`.

## Architectural recommendations (proposed, not owner decisions)

Contracts in [contracts/](contracts/) and ADRs 0002–0009 record recommendations from the architecture review. D1–D16 are the owner's decisions.

## Pending owner decisions

Work that depends on one of these is **BLOCKED FOR OWNER DECISION**; code may be built and tested on synthetic data with the recommended default, which is not consent.

| # | Decision | Recommended default (pending) | Blocks |
|---|---|---|---|
| P1 | Cameras/zones allowed to archive and analyse; identity, audio and visitor retention; meaning of pause; children and visitors; transparency | Opt-in, default deny; identity and audio off; no visitor persistence | First real clip (archive); analysis, identity, audio on real data |
| P2 | External folder access | Nothing shared until cameras and data classes are chosen | Folder sharing |
| P3 | Cloud consent granularity; whether an existing shared server is trusted for sensitive text or images | Narrow, visible grants; shared server untrusted until enrolled | Cloud dispatch; shared-server use on real data |
| P4 | Retention and quota per class, archive drive, evidence backup or accepted loss, RPO/RTO | Keep originals, warn, never auto-delete; single-disk risk stated | First real clip; eviction |
| P5 | Ring use on own account (experimental); redistribution of models and third-party code | Accept only after review | Real downloads; distributing the software |
| P6 | Digest content and time, quality thresholds, default models | Set after first measurements | Digest, model promotion |

## Assumptions not yet confirmed

The plan uses these defaults. Changing one is cheap before the related work package starts.

| # | Assumption | Matters for |
|---|---|---|
| A1 | At most 8 Ring cameras and a few hundred clips per day | Throughput, backlog |
| A2 | Ingestion requires a Ring subscription with motion recordings, and cameras whose clips the account can download unencrypted | Ingestion at all |
| A3 | Which cameras are indoors and whether any sees the kitchen or fridge is unknown | Feasibility of food/supplies |
| A4 | Unknown-visitor face embeddings are deleted after 72 hours | Privacy |
| A5 | Default retention until an archive disk is added: keep all originals, warn at 80 % of quota, never delete without the owner enabling an eviction policy | Disk |
| A6 | UI ships in English and Ukrainian | Web work |
| A7 | Project license is Apache-2.0 (confirmed, D16) | Dependency choices |

## Open for the next round

- Which rooms/cameras must never have descriptions, transcripts or identity processing?
- Is recording and transcribing speech acceptable to everyone at home, including guests? Transcription is **off per camera** until answered.
- How are children told that they are recognised, and do they get a say?
- What should a daily digest contain, and when should it arrive?
