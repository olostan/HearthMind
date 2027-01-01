# Deployment and Hardware

> **Proposed Release 1 profile (not yet accepted):** Docker Compose (§1, §4) is superseded for Release 1 by native systemd ([ADR-0008](adr/0008-native-deployment.md)); §1 hardware is the CPU/degraded baseline; backups follow [EVIDENCE_LIFECYCLE](contracts/EVIDENCE_LIFECYCLE.md) §5.

## 1. Initial target

Reference first deployment:

- Linux host;
- AMD Ryzen 5 PRO 5650GE-class 6C/12T CPU;
- 16 GB RAM minimum;
- 32 GB recommended;
- integrated GPU;
- NVMe SSD;
- always-on;
- Docker Compose.

Real-time processing is not required.

## 2. Suggested host responsibilities

The first host may run:
- the SQLite database file (embedded; no database service);
- API/core;
- ingestion;
- scheduler;
- ML worker;
- local model server;
- web UI;
- evidence storage.

## 3. OS

Recommended:
- Debian stable or Ubuntu LTS server;
- no desktop environment required;
- SSH/private overlay-network administration.

## 4. Containerization

Use Docker Engine + Compose initially.

Goals:
- reproducible service versions;
- bounded resources;
- simple upgrades;
- clear mounts/secrets.

Do not require Kubernetes for a single household node.

## 5. Storage

Separate:
- database;
- immutable evidence;
- derived cache;
- model files;
- backups.

Original media growth will likely dominate storage.

Configure retention before assuming unlimited history.

Where practical, separate storage domains should also support separate permissions, mounts, and backup policies so a compromise of one component does not automatically expose every class of data.

## 6. Hardware acceleration

Use opportunistically:
- VAAPI for AMD video decode where supported;
- Vulkan/local model acceleration where beneficial;
- benchmark CPU vs iGPU per model.

Do not make v0.1 correctness depend on a specific accelerator.

## 7. Expected processing character

Motion-triggered clips already contain elevated semantic density. A one-hour cumulative footage workload may require roughly one to several hours of deep processing on reference hardware depending on model choice and activity complexity.

The product explicitly tolerates backlog.

## 8. Future worker model

Potential future nodes:
- NVIDIA/CUDA vision/VLM worker;
- Mac/MLX heavy inference/training worker;
- newer AMD APU worker;
- optional cloud model.

Scale by routing independent jobs/layers to appropriate workers, not by splitting one model across weak Ethernet-connected machines.

Future attached workers should:
- be optional accelerators, not authorities;
- register capabilities and trust tier explicitly;
- use encrypted transport and revocable credentials;
- receive only the minimum evidence/context required for the claimed job;
- be removable without losing durable state or job history.

## 9. Networking

Default:
- LAN/private overlay only;
- no public service exposure;
- authenticated TLS/API when crossing trust boundaries.

## 10. Backups

At minimum:
- SQLite online backup (never a copy of a live database file);
- configuration/policy backup;
- identity enrollment metadata backup if desired.

Evidence backup policy is user-defined due to size.

Backup guidance should distinguish:
- configuration/secrets recovery;
- database/provenance recovery;
- evidence recovery;
- biometric/enrollment recovery.

Not every class of data should necessarily share one backup target or one retention policy.

## 11. Upgrade strategy

Measure before buying hardware.

Use telemetry to determine whether bottleneck is:
- decode;
- detector;
- VLM;
- transcription;
- storage;
- database;
- training.

Then add hardware optimized for that bottleneck.
