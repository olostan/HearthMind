# Benchmarks (2026-12-24)

Host: Intel i9-10920X (24 threads), ONNX Runtime 1.32 CPU provider, 8 inference threads,
Python 3.14. The host was **shared** with other work (load average up to about 12), so
timings are indicative, not capacity guarantees. GPU figures are in [GPU](#gpu-one-nvidia-card).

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

## GPU (one NVIDIA card)

`HM_DEVICE=cuda`, onnxruntime-gpu 1.32 (CUDA 13 wheels), CTranslate2 4.9.5 (CUDA 12),
under a resource-leased lease with the card otherwise empty. One run each, one stage per
process. "CPU" is the figure elsewhere in this file.

| Stage | CPU | GPU | peak host RSS on GPU |
|---|---|---|---|
| perceive, 20 s clip | 6.5 s (3.1x real time) | 2.1 s (9.5x) | 1.4 GB |
| speech small, en / uk | 3.4x / 3.8x | 13.8x / 17.7x | 2.3 GB |
| BGE-M3, documents/s; query | 37; 38 ms | 176; 7 ms | 1.3 GB |
| OCR, median per receipt | 0.21 s | 0.09 s | 1.8 GB |
| DINOv2 per crop (faces stay on CPU) | 49 ms | 62 ms (no gain) | 1.3 GB |
| speaker turns, 139 s audio | 3.2 s | 3.0 s | 1.6 GB |
| sound tags, 489 s audio | 2.6 s | 2.1 s | 1.2 GB |

Accuracy matched the CPU except: speech WER 13.5 % / 24.1 % (`int8_float16`, against
12.8 % / 22.6 % on CPU), OCR `uk_degraded` character accuracy 0.04 points lower, and sound hits 22
against 24 of 55. GPU memory use per stage was **not** measured.

## Speaker turns

`python bench/audio_bench.py turns <data_dir>`; pyannote segmentation-3.0 and WeSpeaker
ResNet34-LM on the FLEURS utterances.

| Case | Result |
|---|---|
| 12 clips, a male then a female utterance | two voices separated in 10; the other 2 merged |
| 16 single utterances | one voice in 16 |

Not measured: same-gender voices, overlap, children, distance, background noise. Home audio
will be clearly worse.

## Sounds

`python bench/audio_bench.py sounds <dir>`; CED-tiny on five CC0 clips per label from
FSD50K's evaluation split (whole-clip labels, so "hit" means the label was reported
anywhere in the clip). Thresholds were **not** tuned on these clips.

| Label | hits of 5 | Label | hits of 5 |
|---|---|---|---|
| knock | 4 | door | 3 |
| water | 4 | baby_cry | 2 |
| cat_meow | 3 | dog_bark | 2 |
| vehicle | 3 | doorbell, footsteps, glass_break | 1 each |
| | | alarm | 0 |

24 of 55 on CPU: **recall is weak**, and absence of a label says nothing. Unexpected labels
appeared 15 times (9 of them `vehicle`), once on the 5 speech-only clips. Several FSD
"Alarm" clips are horns, which the tagger reported as vehicle. Do not build alerts on
these labels without an evaluation on the household's own audio.

## OCR (synthetic receipts)

`python bench/ocr_bench.py <font.ttf>...`; PP-OCRv5 mobile detector and `eslav` recogniser,
10 receipts per cell, rendered with Lato. Real thermal paper photographed by phone is much
harder; treat this as an upper bound.

| Set | character accuracy | exact lines |
|---|---|---|
| Ukrainian clean | 99.5 % | 91.7 % |
| Ukrainian degraded | 96.2 % | 52.5 % |
| English clean | 100 % | 100 % |
| English degraded | 99.95 % | 99.2 % |

"Degraded" is tilt up to 3 degrees, blur, noise, low contrast and JPEG 55. Ukrainian errors
seen on clean renders: capital `І` read as `И`, `Й` as `И`. Median 0.21 s per receipt, peak
RSS 442 MB.

## Pinned models and licences

| Added model | Use | Licence |
|---|---|---|
| mispeech/ced-tiny | sounds | Apache-2.0 |
| onnx-community/pyannote-segmentation-3.0 | speaker segmentation | MIT |
| onnx-community/wespeaker-voxceleb-resnet34-LM | speaker vectors | **CC-BY-4.0, attribution required** (WeSpeaker; trained on VoxCeleb) |
| PaddlePaddle/PP-OCRv5_mobile_det_onnx | OCR detection | Apache-2.0 |
| PaddlePaddle/eslav_PP-OCRv5_mobile_rec_onnx | OCR recognition (uk, ru, be, en) | Apache-2.0 |


`models.lock.json` pins repository, commit, file sizes and SHA-256. Upstream repository
licence statements were used (D-FINE's ONNX export repo has no licence tag; the
upstream `ustc-community` weights are Apache-2.0). Training-data terms of the weights
were not reviewed (notably face recognition); that and redistribution need an owner
licence review. Libraries of note: ring-doorbell (LGPL-3.0, used unmodified); PyAV
wheels bundle FFmpeg with x264 (GPL) — review before redistributing built environments.

## Known limitations

- COCO has no parcel class, so `package` is never emitted by these detectors.
- faster-whisper 1.2.1's audio decoder fails with PyAV 19; we decode audio ourselves.
- `onnxruntime-gpu` is an optional extra that overlaps the CPU wheel (README, "GPU").
- Each GPU burst reloads models; CPU mode keeps one child with loaded models.
- A lease that is lost or a daemon restart is not GPU fencing (ADR-0009).

## Switching between English and Ukrainian

Word error rate on clips made by joining FLEURS utterances in alternating
languages (different speakers, pauses of 0.05 to 1 s), `speech-whisper-small`,
int8, CPU:

| Approach | WER |
|---|---|
| one language per clip (`transcribe@2`) | 54-67 % |
| faster-whisper `multilingual=True` | 56-73 % |
| language per stretch between pauses, volume evened first (`transcribe@3`) | 20-24 % |

The source recordings differ in loudness by up to 200 times; without evening the
volume the last row is about 40 %. Single-language clips stay near 18-20 %.
`transcribe@3` runs at about 3.5 times real time on these clips. A switch inside
a sentence with no pause was not measured.

`transcribe@3` skipped a stretch when the detector gave English and Ukrainian together
under 20 %, which silently lost short mixed sentences heard as Russian, Polish or
Portuguese. `transcribe@4` decodes both languages instead. On 23 short scripted
recordings from two household speakers (kept outside the repository), word error
went from 35 % to 33 %, and on the joined clips above it did not get worse. These are
small samples, and the recordings include mid-sentence switches.
