# Contract: Semantic lineage, revisions and correction

- **Status:** Proposed
- **Elaborates:** [ADR-0001](../adr/0001-identity-corrections-pets-visitors.md), [ADR-0003](../adr/0003-job-protocol.md), [ADR-0005](../adr/0005-evidence-library-and-retention.md)
- **Invariants:** I-2 to I-9, I-18, I-19, I-21, I-22

## 1. Lineage

| Kind | Examples | Nature |
|---|---|---|
| Evidence | media asset, segment, user note, receipt image, source event, coverage | what was received; a note proves what the user **said**, not that it is so |
| Model output | track, observation, transcript, OCR, description, candidate action | uncertain derived artifact; valid JSON or high confidence is not truth |
| Hypothesis | identity hypothesis | competing entities including unknown, calibrated score, provenance |
| Meaning | episode, action, state transition, belief, pattern, insight | revisioned interpretation |
| Authority | correction | authorised user event |

Corrected receipt lines and edited notes are new versions; originals are kept until policy deletion. No interpretation may create a source event.

- **Episodes** have a stable logical ID and immutable revisions with explicit split, merge and supersede links, evidence refs and ordered actions with time uncertainty. Cross-camera fusion prefers false splits to false merges and uses topology, travel time, clock uncertainty, identity, appearance and carried objects; closeness in time alone never merges.
- **Beliefs** are typed, time-aware projections (presence, last-seen, location, supply) with support, contradiction, confidence and staleness; separate valid time from computed time. Not a mutable key-value store. Changing current state erases no history.
- **Patterns and insights** carry method, window, eligibility, N, uncertainty, version and provenance. Notifications move candidate → shown → dismissed/expired; repeats are suppressed. Counts and statistics are computed, not generated. A receipt shows a purchase, not the remaining quantity.

## 2. Revision mechanics

1. Stable logical ID; immutable revision with input revision refs, producer and code version, model artifact checksum and quantisation, prompt version, decoding/config/policy versions, time, status and `supersedes`.
2. Current views select a coherent generation; pending recomputation is marked stale, never shown as a half-updated mix. Projections and search indexes are rebuilt by generation and swapped atomically.
3. A correction has author, time, typed target, **expected target revision**, new interpretation (which may be unknown, not-a-person, not-a-pet) and optional reason. A stale expectation is a conflict to resolve, not an overwrite. No model writes corrections.
4. Corrections, late evidence, model upgrades and policy changes propagate along the input→dependent graph: mark descendants stale so queries no longer treat them as current, recompute in bounded jobs, publish atomically. Results from work started before the change cannot resurface.
5. Policy deletion denies old content immediately; historical-revision access is not a loophole.
6. Reprocessing is by bounded subset, model generation, low confidence, date or camera; permissions and evidence availability are re-checked; candidates are compared with the baseline before they become current.

## 3. Attention

Keep the adaptive method of [PIPELINE.md](../PIPELINE.md): a baseline near 5 FPS; track changes, state changes, novelty and ambiguity select higher-resolution windows; the VLM receives ordered frames with explicit times; important or contradictory actions get a verification pass. Keyframes alone do not establish short actions or ordering. Windows and method are recorded. VLM narrative is never stored as an observation.

## 4. Acceptance cases

Similar pets; competing identities; two people moving at once; partial camera path; a label correction updates dependent episode, belief, search and routine; split and merge; out-of-order evidence against an existing inference; model upgrade; stale belief decays to unknown; no invented supply count; user note versus observed action; evicted evidence; negative claim across a gap; rebuild from preserved inputs.
