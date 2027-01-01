# ADR-0008: Native systemd deployment with a setup script; containers later

- **Status:** Proposed
- **Date:** 2026-12-24
- **Owners:** HearthMind maintainers

## Context

Earlier documents assume Docker Compose. The first deployment is one Linux box with two GPUs, run by one operator.

## Considered options

- **Docker Compose:** reproducible on other machines; needs the NVIDIA container toolkit and an extra layer to debug.
- **Native systemd services with a setup script:** fewer parts and direct GPU access; reproducibility depends on the script.

## Decision

Native services, installed and upgraded by one script. Container images may be added later without changing the service contracts.

The script must:
- be safe to re-run (install, repair and upgrade are the same command);
- target one stated distribution release (first: Ubuntu 26.04 LTS) and refuse others clearly;
- install pinned versions: `hearthd` (which embeds SQLite; no database service is installed), Python environments from a `uv` lock file, `llama.cpp`, and models verified by checksum;
- check the GPU driver rather than replace it;
- in shared-host mode ([ADR-0009](0009-optional-shared-compute-coordination.md)), leave an existing model server and lease daemon untouched;
- create per-service users, directories, permissions and unit files;
- take a verified online backup of the database before migrations;
- support a dry run, and never delete evidence;
- never overwrite policies or settings stored in the database when re-run; report differences from YAML;
- set up the archiver, its secrets, private spool and status command first, so C0 can run before the full system;
- support CPU-only and dedicated hosts; GPU and coordinator steps are conditional.

Isolation comes from unit settings: separate users, `ProtectSystem=strict`, explicit `ReadWritePaths`, `NoNewPrivileges`, memory limits, and `IPAddressDeny=any` with `IPAddressAllow=localhost` for workers and the model server. A model download is a setup step, not something a running service does. Localhost is not by itself a trust boundary: services authenticate and the model server does not log household content.

`ring-adapter` has unrestricted outbound access: its cloud endpoints cannot be listed reliably by address. Restricting it by domain would need a filtering proxy, which is deferred.

A user-level install (`deploy/install-user.sh`, owner direction 2026-12-24) is
an alternative for a single-operator home machine. It needs no root and gives up
the separate users and unit sandboxing above: every service, and any other
program of that user, can read evidence, database and Ring token.

## Consequences

**Positive:** simpler GPU setup and debugging.
**Negative:** no one-command reproduction on other platforms; the script needs its own testing on a clean virtual machine.

## Invariant impact
None.

## Privacy/security impact
Per-service isolation is retained. The adapter's open egress is an accepted limitation.

## Rollback / supersession
Add container images; HTTP, job and file contracts are unchanged. On acceptance, update the Compose references in AGENTS.md, README, ARCHITECTURE, DEPLOYMENT, ROADMAP and the v0.1 acceptance criteria.

## Validation
Clean-VM install, re-run without policy changes, upgrade from the previous version with a pre-migration backup, and restore (GPU steps checked on the real box).
