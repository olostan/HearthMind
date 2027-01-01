# Contract: Policy, privacy and deletion

- **Status:** Proposed
- **Elaborates:** [ADR-0005](../adr/0005-evidence-library-and-retention.md), [ADR-0007](../adr/0007-local-models-and-text-only-cloud.md), [ADR-0008](../adr/0008-native-deployment.md), [ADR-0009](../adr/0009-optional-shared-compute-coordination.md)
- **Invariants:** I-1, I-9, I-14, I-15, I-23, I-24, I-25

## 1. Permissions

Independent dimensions: source/camera/zone; principal and role; subject and data class; operation; processor/provider/worker trust tier; retention and export.

Operations: capture/archive, analyse objects/actions, identity recognition and enrolment, audio extraction/transcription, semantic description/embedding, read/search, local shared-server dispatch, cloud dispatch, folder export, evaluation/training, retention/deletion.

- Household defaults plus explicit overrides; **deny wins**. Every input of a mixed-origin artifact is evaluated, and derived artifacts inherit the most restrictive source and subject policy unless an approved, audited transformation says otherwise. A permissive camera setting never bypasses a person or zone restriction.
- Enrolment is explicit opt-in. Audio and persistent visitor biometrics are off until approved. No automatic child or visitor enrolment or export. "72 hours" for visitor embeddings is an unconfirmed assumption, not permission.

## 2. Authority and enforcement

Operator YAML owns endpoints, resources and secret references. The database owns UI-editable policies and camera settings. YAML seeds defaults only when no record exists; a restart or installer re-run never overwrites a stored policy, and differences are reported. The effective non-secret configuration and policy version are hashed for provenance.

Permission is checked: before ingestion for a configured camera; before scheduling, claiming and input reads; before every model call or trust-boundary crossing; before accepting and publishing results; before query, indexing, media range, SSE, export, backup/training and external dispatch.

On policy change or revocation: block new work, cancel or stop affected work where possible, deny further access immediately, remove or restrict affected projections and queued results, and never publish a stale unauthorised result. Record the policy version used. Data already sent outside the boundary cannot be recalled, and the UI says so.

Workers have individual revocable tokens, attempt-scoped read capabilities, no database credentials and no full-library mount by default. Admin roles and worker identities are distinct.

## 3. Privacy controls in Release 1

- Per-camera switches and an effective-policy display (transparency page): what is processed, retained, exported and dispatched, and why.
- Pause states are named: **pause ingestion**, **archive only**, **pause analysis**. None implies that Ring stops recording. Ending a pause does not process the private interval automatically.
- Zone masks apply before permitted analysis, crops, thumbnails, sharing and export. A retained unmasked original is labelled and separately restricted.
- Unauthorised roles learn nothing from these screens.
- The enforcement exists before the first stage that processes real data; richer UI may come later.

## 4. Readable library as an export boundary

A filesystem reader bypasses application roles. Internal volume paths belong to the core. Sharing is an explicit read-only grant per camera and data class (direct ACL on authorised camera subtrees, or a materialised view); the default shares nothing. Sidecars are versioned and minimal: no identity, OCR, transcript, description, crop or routine data unless explicitly authorised. Manifest and path names are private too. Revocation blocks new reads, not copies already made.

## 5. Model servers and cloud

A shared server, including one on localhost, is a separate trust boundary. It is eligible only after explicit enrolment with a trust status and role/modality capability, with controlled access and no content logging, remote forwarding, prompt cache retention or other-tenant access for sensitive data. If that cannot be established, it is not used for that data. A dedicated server managed by HearthMind with service isolation is the default trusted-local option.

Cloud: text chat only, explicitly granted, off by default, with allow-listed payload fields. The user's question **and** tool facts are classified and minimised. Never media, frames, audio, embeddings, identities/biometrics, OCR/transcripts or restricted derived text, including inside free-form summaries. Pseudonyms reduce risk but are not anonymisation. If a safe payload cannot be built, refuse and answer locally. A local failure never falls back to cloud. Each dispatch records provider, model, policy version, field classes and an audit reference; raw content does not go to operational logs.

## 6. Forget and evict are different commands

| Command | Effect |
|---|---|
| **Evict original** | media bytes removed; tombstone kept; permitted derivatives remain under their own policy and are marked `evidence_unavailable` |
| **Erase evidence** | source copy and privacy-relevant descendants destroyed or recomputed; indexes and caches cleared; no reprocessing or re-download |
| **Forget identity** | enrolment, samples, embeddings, index entries and identity links removed; future matching prevented; affected history redacted, recomputed or quarantined. Videos containing the subject are not necessarily deleted, and the UI says so |
| **Remove training/eval data** | derived examples and adapters removed where feasible; residue disclosed |
| **Disable future processing** | scope-only change, independent of history |

Protocol: record a durable intent with opaque IDs, scope and version → deny logically at once → clean physically and idempotently → rebuild or invalidate dependants → mark complete. Audit records keep no forgotten content. Old revisions are not an access path. The revocation/deletion ledger is replayed before a restored backup serves or reprocesses anything, and blocks re-download of erased event IDs. Deleted rows must also leave the FTS and vector indexes, and free pages and WAL content must not retain them (`secure_delete`, checkpoint). Backup expiry and external copies are documented limits.

I-1 forbids mutating evidence, not authorised deletion. I-9 replay applies to evidence that still legitimately exists, subject to documented model nondeterminism.

## 7. Acceptance cases

Revoke during a running job or chat; policy change while a job waits; mask applied before the model call; mixed-source episode with one denied parent; direct media, SSE and search access; visitor expiry; embeddings after forget; deletion concurrent with reprocessing; restore of an older backup without resurrection; export, shared server and cloud denial; prompt injection; no private payload in logs. Deletion and identity controls exist before real identity enrolment, not in C8. All cases use synthetic fixtures.
