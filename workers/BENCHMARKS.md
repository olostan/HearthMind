# CPU benchmarks (2026-12-24)

Host: Intel i9-10920X (24 threads), ONNX Runtime 1.32 CPU provider, 8 inference threads,
Python 3.14. The host was **shared** with other work (load average up to about 12), so
timings are indicative, not capacity guarantees. **No GPU measurement was made** (GPUs
were leased by another project); the `cuda` path is untested.

Reproduce: `uv run python bench/bench.py perceive|identify|speech|embed <data_dir>`
(one stage per process; RSS is that process's peak). Sample data is not committed:
CC0 photos from Wikimedia Commons, public-domain NASA portraits, and 8 + 8 utterances
from google/FLEURS validation (`en_us`, `uk_ua`; CC BY 4.0).

## Detection and tracking

20 s 1280x720 h264 clip made by panning over still photos (not real camera footage),
sampled at 5 FPS:

| Model | Licence | perceive wall | x real time | sampled frames/s | load | peak RSS |
|---|---|---|---|---|---|---|
| **RF-DETR nano** 384px (default) | Apache-2.0 | 7.2 s | 2.8 | 13.9 | 0.4 s | 482 MB |
| D-FINE small 640px (alternative) | Apache-2.0 | 11.8 s | 1.7 | 8.5 | 0.3 s | 483 MB |

`probe` (metadata + thumbnail) took 0.26 s. Per frame, inference alone: RF-DETR nano
about 56 ms, D-FINE small 79 ms, D-FINE nano 40 ms (dropped: missed most objects).
On 10 still photos RF-DETR nano and D-FINE small found comparable dogs, people and
vehicles; this is a smoke observation, not an accuracy measurement.

**Trap:** the RF-DETR ONNX export's `preprocessor_config.json` says `do_normalize: false`.
Without ImageNet normalization it misses most people and dogs. The code normalizes.

## Faces and appearance

| Item | Result |
|---|---|
| YuNet + SFace (MIT / Apache-2.0) | about 30 ms per image; faces found 4/4 portraits |
| SFace cosine, same person, different photos (2 pairs) | 0.56, 0.82 |
| SFace cosine, different people (4 pairs) | 0.02–0.03 |
| DINOv2-small (Apache-2.0) | about 52 ms per crop; load 0.2 s |
| DINOv2 cosine, same dog, mirrored/darkened/blurred | 0.96–0.97 (trivial case) |
| DINOv2 cosine, four clearly different dog breeds | -0.01 to 0.45 |
| Peak RSS (all three) | 474 MB |

Not measured: false accept/reject at household scale, night/IR footage, small or
off-angle faces, similar-looking pets, people in similar clothes. Appearance vectors
follow clothing and background; treat them as weak evidence and keep thresholds high.

## Speech (faster-whisper, int8, beam 5, VAD)

| Model | English WER | Ukrainian WER | x real time (en / uk) | load | peak RSS |
|---|---|---|---|---|---|
| **small** (default) | 12.8 % | 22.6 % | 4.2 / 4.4 | 0.8 s | 0.9 GB |
| large-v3-turbo | 12.1 % | 15.8 % | 1.1 / 1.4 | 2.1 s | 2.1 GB |

Language (en vs uk) was correct for 16/16 with both. 61 s English and 77 s Ukrainian of
clean read speech: home audio (distance, noise, overlap, children) will be much worse.
Turbo is recommended for Ukrainian when a GPU or spare CPU time exists
(`HM_SPEECH_MODEL=speech-whisper-turbo`).

## Text embeddings

40 short documents, 10 English/Ukrainian queries over 10 synthetic household
statements, including cross-language retrieval:

| Model | dim | top-1 | MRR | query | documents/s | load | peak RSS | files |
|---|---|---|---|---|---|---|---|---|
| **BGE-M3** fp32 (default, MIT) | 1024 | 9/10 | 0.95 | 38 ms | 37 | 1.6 s | 1.6 GB | 2.3 GB |
| multilingual-e5-small (MIT) | 384 | 8/10 | 0.87 | 5 ms | 227 | 1.2 s | 1.2 GB | 0.5 GB |

Ten queries cannot separate the models statistically. BGE-M3 is the default because it
needs no query/passage prefix, so the plain OpenAI request shape is enough; e5-small is
the small-host fallback (send `input_type: "passage"` for documents). Switching models
requires re-embedding: vectors from different models are not comparable.

## Pinned models and licences

`models.lock.json` pins repository, commit, file sizes and SHA-256. Upstream repository
licence statements were used (D-FINE's ONNX export repo has no licence tag; the
upstream `ustc-community` weights are Apache-2.0). Training-data terms of the weights
were not reviewed (notably face recognition); that and redistribution need an owner
licence review. Libraries of note: ring-doorbell (LGPL-3.0, used unmodified); PyAV
wheels bundle FFmpeg with x264 (GPL) — review before redistributing built environments.

## Known limitations

- COCO has no parcel class, so `package` is never emitted by these detectors.
- faster-whisper 1.2.1's audio decoder fails with PyAV 19; we decode audio ourselves.
- ONNX Runtime CPU only; `onnxruntime-gpu` is not in the lock and CUDA is unvalidated.
- Each GPU burst reloads models; CPU mode keeps one child with loaded models.
- A lease that is lost or a daemon restart is not GPU fencing (ADR-0009).
