# HearthMind workers

Perception workers and the loopback embedding service (`schemas/CONTRACT.md`).

```sh
uv sync
export HM_MODEL_DIR=/var/lib/hearthmind/models
uv run hm-models fetch            # selected runtime models, checksum verified (setup step only)
uv run hm-models revs             # name, model_rev, processor_version; then embed; then ocr
uv run hm-embed-server            # http://127.0.0.1:18091/v1/embeddings and /v1/ocr
HM_CORE_URL=http://127.0.0.1:8490 HM_WORKER_TOKEN_FILE=/etc/hearthmind/worker.token uv run hm-worker
uv run pytest && uv run ruff check .
```

| Variable | Default | Meaning |
|---|---|---|
| `HM_CORE_URL` | `http://127.0.0.1:8490` | core job API |
| `HM_WORKER_TOKEN_FILE` / `HM_WORKER_TOKEN` | required | per-worker bearer token |
| `HM_MODEL_DIR` | `/var/lib/hearthmind/models` | installed weights |
| `HM_MODEL_LOCK` | `models.lock.json` beside the source | pinned registry |
| `HM_DETECTOR_MODEL` / `HM_SPEECH_MODEL` / `HM_EMBED_MODEL` | `detector-rfdetr-nano` / `speech-whisper-small` / `embed-bge-m3` | model choice |
| `HM_PROCESSORS` | `probe,perceive,identify,transcribe` | what this worker claims |
| `HM_DEVICE` | `cpu` | `cuda` needs the `cuda` extra, see below |
| `HM_THREADS` | min(8, cores) | inference threads |
| `HM_COORDINATOR` | `none` | or `resource-leased` |
| `HM_COORDINATOR_URL` | `http://127.0.0.1:17420` | loopback HTTP or `unix:/path` |
| `HM_COORDINATOR_OWNER` | `hearthmind` | label shown to other tenants |
| `HM_GPU_RESOURCE` | `gpu1` | resource to lease when `HM_DEVICE=cuda` |
| `HM_GPU_WAIT_S` / `HM_MAX_HOLD_S` | 60 / 300 | queue wait; batch budget (not preemptive) |
| `HM_GPU_PARALLEL` | 1 | jobs side by side under one GPU lease; each needs about 3 GB of RAM and GPU memory. Lower `HM_THREADS` to match |
| `HM_GPU_BATCH_S` | 0 | start GPU batches at most this often, so models load less; results wait up to this long |
| `HM_JOB_TIMEOUT_S` | 1800 | child killed after this |
| `HM_IDLE_S` | 5 | poll interval |
| `HM_WORK_DIR` | system temp | per-job scratch (use a private tmpfs) |
| `HM_EMBED_HOST` / `HM_EMBED_PORT` | `127.0.0.1` / `18091` | loopback only |
| `HM_CHILD_STDERR` | unset | `1` shows library output while debugging |

## Processors

| Processor | Output |
|---|---|
| `probe@1` | metadata, thumbnail, proxy |
| `perceive@2` | tracks, keyframes, attention `segments`, geometric `interactions` (`near`, `carrying`) |
| `identify@1` | face, body and pet vectors |
| `transcribe@4` | English/Ukrainian speech, language chosen per stretch between pauses, with per-clip speaker labels, and `sounds` from a closed label set |

`interactions` are 2-D hypotheses: `near` is nearness in the image (only pairs involving a
person, cat or dog); `carrying` needs a small object moving with a person. Speaker labels
mean "same voice within this clip"; voice vectors never leave the process. A switch
of language inside a sentence with no pause is written in one of the two, so words in the
other may be lost or translated.

`POST /v1/ocr` (`image/jpeg` or `image/png`, at most 20 MB and 40 megapixels) reads
Ukrainian and English receipts. Upright or slightly tilted pages only: there is no
orientation or perspective correction.

## GPU

`onnxruntime-gpu` and `onnxruntime` install the same files, so the GPU wheel must be
installed last:

```sh
uv sync --extra cuda
uv pip install --reinstall --no-deps onnxruntime-gpu==1.32.0
```

Do not run a later plain `uv sync` in that environment without repeating the second step.
Speech (CTranslate2) additionally needs the system's CUDA 12 cuBLAS. If CUDA cannot
start, jobs fail with class `resource`; nothing falls back to the CPU silently.

Behaviour worth knowing:
- Processors run in a child process that receives no core token; it is SIGKILLed on
  cancel, lease loss or timeout, and exits before a GPU lease is released.
- Busy or unreachable coordinator releases the job (no attempt consumed). Without
  a lease the GPU is never used.
- A lease is cooperative scheduling, not fencing: a restarted daemon forgets holders.
