# Project Analysis

Date: 2026-12-24. Scope: the whole repository (documentation only; there is no code yet), the owner's decisions in [PRODUCT_DECISIONS.md](PRODUCT_DECISIONS.md), and a web survey of the outside landscape.

## 1. What is strong

- **Semantic separation** (Evidence → Observation → Episode → Belief → Pattern → Insight) is the best asset of the project. It is what an "LLM looks at my cameras" product lacks.
- Invariants are concrete and testable: provenance, revisions, idempotency, privacy before dispatch.
- Honest uncertainty: unknown identity is valid, no invented quantities.
- Infrastructure restraint: one box, PostgreSQL, no brokers.
- Evaluation is planned before models are chosen.

## 2. Gaps and tensions

| # | Finding | Effect | Proposed resolution |
|---|---|---|---|
| G1 | v0.1 excludes chat, VLM and search; the owner wants all of them in the first release | Spec no longer matches intent | ADR-0006 |
| G2 | Ring is assumed, but there is no official consumer download API | Ingestion is the most fragile part | ADR-0004: isolated sidecar, folder fallback |
| G3 | Nothing models **what was not recorded**. Ring clips are motion-triggered, with cooldowns and outages | "Nobody came home" may be false | Interval coverage records; reconciliation proves acquisition, not observability ([contract](contracts/OBSERVABILITY_AND_ASK.md)) |
| G4 | Immutability (I-1) and configurable retention are not reconciled; deletion is disabled "until semantics exist" | Even a large disk fills | ADR-0005: immutable ≠ eternal; tombstoned eviction |
| G5 | No defence against **prompt injection**: OCR text, speech and captions reach the chat model | A sign or a visitor's sentence can steer answers | Treat all derived text as data; chat tools are read-only; writes need a UI confirmation |
| G6 | VLM prose has no home in the domain model (v0.1 bans it from observations) | It would drift into the fact tables | New derived artifact `ClipDescription`, never an input to beliefs without structured extraction and provenance |
| G7 | User statements ("we are out of milk", receipt photo) are not Evidence types | Food cannot work from cameras alone | `UserNote` and `Receipt` evidence |
| G8 | Lease-based jobs have no **fencing token** | A stalled worker can overwrite a newer attempt | ADR-0003 |
| G9 | Ukrainian is not considered anywhere. PostgreSQL ships no Ukrainian stemmer | Keyword search would be weak | Multilingual dense retrieval + trigram; entity aliases including inflected forms |
| G10 | No audio/recording consent model; children are subjects but not users | Social and possibly legal risk | Per-camera audio/identity switches, default off |
| G11 | Authentication (Q7) is open, but mobile access is now required | Blocks any real use | Local accounts + VPN from the first checkpoint |
| G12 | Backup of a single HDD holding years of family memory is unspecified | One disk failure loses evidence | Database and enrolment backups off the disk; restore drill is a release gate |
| G13 | M0–M10 roadmap orders identity and fusion long before the chat the owner wants to use | Late feedback | Re-ordered checkpoints in the plan |

### Architecture review findings

From the [review of PR #3](https://github.com/olostan/HearthMind/pull/3#issuecomment-8049226644).

| # | Finding | Resolution |
|---|---|---|
| B1 | C0 is already a real-data deployment without safety contracts | [SOURCE_INGEST](contracts/SOURCE_INGEST.md) §4, plan C0 |
| B2 | Coverage is not observability | [OBSERVABILITY_AND_ASK](contracts/OBSERVABILITY_AND_ASK.md) §1 |
| B3 | Privacy and deletion needed at the first relevant stage | [POLICY_AND_DELETION](contracts/POLICY_AND_DELETION.md) |
| B4 | `resource-leased` is cooperative, not GPU fencing | [JOB_AND_COMPUTE](contracts/JOB_AND_COMPUTE.md) §3 |
| B5 | Filesystem/database and correction recovery | [EVIDENCE_LIFECYCLE](contracts/EVIDENCE_LIFECYCLE.md), [SEMANTIC_REVISIONS](contracts/SEMANTIC_REVISIONS.md) |
| B6 | A returned evidence ID does not make a claim true | [OBSERVABILITY_AND_ASK](contracts/OBSERVABILITY_AND_ASK.md) §2 |

## 3. Landscape

**Frigate 0.18** (published September 2026) now has a tool-calling chat interface, semantic search, face recognition, GenAI review summaries and multiple model providers ([release notes](https://github.com/blakeblackshear/frigate/discussions/24252)). It records RTSP cameras and exposes HTTP and MQTT APIs.

- For Ring-only households it is not a substitute, because it is built around camera streams.
- "Chat with your cameras" is **not** a differentiator any more. HearthMind should not rebuild an NVR.
- HearthMind's distinct value is **long-term, revisable, evidence-backed memory**: corrections, cross-camera episodes, state, routines, "what changed", and honest unknowns.
- A later Frigate source adapter would let the same memory layer serve RTSP cameras.

Other projects (for example [DeepCamera](https://github.com/SharpAI/DeepCamera)) advertise local VLM analysis with agentic chat. The survey found no project centred on a provenance-preserving household world model; this was a short search, not an exhaustive one.

## 4. External facts the plan relies on

| Fact | Source | Confidence |
|---|---|---|
| `ring-doorbell` 0.11.2 (LGPL-3.0, Python ≥3.11) supports push event listening, history, recording download and 2FA | [PyPI](https://pypi.org/project/ring-doorbell/), [GitHub](https://github.com/python-ring-doorbell/python-ring-doorbell) | High |
| The library states that Ring offers no official API and that it is reverse-engineered | same | High |
| Ring's terms forbid reverse engineering and bypassing security of "the Software"; unofficial API clients are not named | [ring.com/terms](https://ring.com/terms) | High on text, **unclear on application** |
| Ring's partner API does not expose end-to-end encrypted devices | [Ring release notes](https://developer.amazon.com/docs/ring/release-notes.html) | Medium (from search summary) |
| Qwen3.5 small models (up to 9B) are Apache-2.0 and accept image and video | web search, secondary sources | Medium; verify model card and GGUF availability |
| RF-DETR (base), D-FINE, RT-DETR have Apache-2.0 code; Ultralytics YOLO is AGPL-3.0; some weights differ | secondary sources | Medium; check each checkpoint |
| InsightFace pretrained recognition packs are non-commercial; AuraFace is Apache-2.0 | [InsightFace licensing](https://www.insightface.ai/solutions/face-recognition-licensing), [AuraFace](https://huggingface.co/fal/AuraFace-v1) | Medium-high |
| BGE-M3 and Whisper large-v3-turbo are MIT; neither model card names Ukrainian explicitly | Hugging Face cards | Licence high; **Ukrainian quality must be measured** |
| PostgreSQL has no built-in Ukrainian Snowball stemmer | [docs](https://www.postgresql.org/docs/current/textsearch-dictionaries.html) | High |
| iOS delivers Web Push only to Home Screen web apps | [Apple](https://developer.apple.com/documentation/usernotifications/sending-web-push-notifications-in-web-apps-and-browsers) | High |

## 5. Honest feasibility

These are expectations before any measurement, not guarantees. History reconciliation can only account for what Ring still enumerates.

| Capability | Expectation |
|---|---|
| Timeline of people, vehicles, packages | Reliable with tuning |
| Clip descriptions and semantic search | Good; occasional invented detail, hence citations |
| Speech transcripts | Uncertain: distant, noisy doorbell audio; Ukrainian/English mixing |
| Face identity | Good only for frontal, close, lit views (doorbell); often unknown elsewhere |
| Pet identity | Weak to moderate, especially similar pets or night footage |
| Cross-camera episodes | Plausibly good when cameras are adjacent and one person moves; ambiguous with several people. Unmeasured |
| "Where is object X" | Only when the object was seen being moved in view |
| Routines and changes | Useful after several weeks of complete coverage |
| Food and supplies from cameras alone | **Poor.** Needs receipts and notes |
