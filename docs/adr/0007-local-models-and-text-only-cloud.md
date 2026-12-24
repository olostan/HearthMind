# ADR-0007: Local model serving, with opt-in text-only cloud chat

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

The reference profile has two 12 GB-class GPUs. English and Ukrainian. The owner allows only text to leave, and only when switched on. Partly resolves Q5, Q6, Q9.

## Decision

- All perception, identity, speech, embedding and vision-language inference is local.
- A model gateway in `hearthd` exposes roles (`describe`, `chat`, `extract`, `embed_text`, `embed_image`, `transcribe`). Configuration maps each role to a provider. Model names appear only in configuration and the model registry.
- Initial placement for a **dedicated** host, **to be confirmed by benchmark**. On a shared host, [ADR-0009](0009-optional-shared-compute-coordination.md) applies instead: GPUs are leased, and an existing model server may be used.

| GPU | Workload |
|---|---|
| GPU 0 | vision-language + chat model in `llama.cpp` (candidates: Qwen3.5-9B quantised, Gemma 4 12B) |
| GPU 1 | detector, face, speech, text and image embeddings |

- Candidates: detector RF-DETR or D-FINE; tracker ByteTrack; face YuNet + AuraFace; speech `faster-whisper` large-v3-turbo; text embeddings BGE-M3; image embeddings multilingual SigLIP 2; pet appearance DINOv2. Each needs a licence check of the exact weights.
- Model picks are benchmark candidates, not product dependencies. The registry records exact model and weight checksum, quantisation, modalities, tokenizer/embedding dimension and normalisation, prompt version, licence and runtime.
- A promotion needs a held-out golden corpus result, including a Ukrainian subset, with thresholds fixed after the first measurements and before tuning.
- Keep adaptive temporal resampling and verification passes; keyframes alone are not temporal evidence.
- A shared or external model server is used only after explicit trust enrolment ([POLICY_AND_DELETION.md](../contracts/POLICY_AND_DELETION.md) §5).
- Chat has priority on the language model: one server slot is reserved, and batch description jobs yield.

### Optional cloud chat
Off by default. When explicitly granted, only the `chat` role may use it, and only through the privacy gateway, which classifies and minimises the question and the facts:
- payload = the user's question + structured facts returned by tools;
- never media, frames, audio, embeddings, identity or biometric data, **transcripts, OCR text or other restricted derived text**, including inside summaries;
- if a safe payload cannot be built, the answer is produced locally; local failure never triggers cloud fallback;
- enrolled names replaced by per-request pseudonyms (also inside the question);
- cameras marked local-only contribute nothing;
- the UI can show exactly what was sent; each dispatch is audited.

Pseudonyms reduce exposure but do not remove it: routines and times still describe a household. The settings screen must say so.

## Consequences

**Positive:** works with no Internet; models are swappable.
**Negative:** local chat quality, especially Ukrainian, may be modest.

## Invariant impact
I-12, I-13, I-14, I-15, I-23.

## Rollback / supersession
Configuration only.

## Validation
Privacy tests proving denied data cannot reach a cloud adapter; bilingual golden questions; VRAM and throughput benchmarks.
