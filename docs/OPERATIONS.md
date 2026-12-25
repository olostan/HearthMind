# Operating HearthMind (Release 1, SQLite profile)

Native systemd install on one Linux host. No Docker and no database server.

## Install and upgrade

```sh
deploy/build.sh                                   # ordinary user: needs go, node
sudo UV="$(command -v uv)" build/deploy/install.sh --dry-run
sudo UV="$(command -v uv)" build/deploy/install.sh --fetch-models
```

The installer is safe to repeat. It never overwrites configuration, tokens or
evidence. `--fetch-models` downloads the pinned, checksum-verified files listed
in `workers/models.lock.json`; without it the workers have no models. Upgrading
is the same two commands; `hearthd` takes a verified database backup before it
migrates an existing schema.

After a model change, update `processors.*.model_rev` in
`/etc/hearthmind/hearthmind.yaml` (`hm-models revs` prints the values). Jobs are
only given to a worker that loaded the configured revision.

## Layout

| Path | Owner | Holds |
|---|---|---|
| `/etc/hearthmind` | root | configuration, worker token |
| `/var/lib/hearthmind` | `hearthmind` | database, evidence, deletion ledger |
| `/var/lib/hearthmind-spool` | group `hm-spool` | hand-over from source adapters |
| `/var/lib/hearthmind-ring` | `hm-ring` | Ring token and download ledger |
| `/var/lib/hearthmind-models` | root | model files |

Workers cannot read the database or the evidence directory; they receive one
job's input over the loopback API.

## First use

```sh
sudo -u hearthmind hearthd user set alice admin
sudo -u hearthmind hearthd camera add front "Front door" -provider ring -ref CAMERA_ID
sudo -u hearthmind hearthd camera allow front capture analysis
sudo -u hearthmind hearthd doctor
```

Every permission is off by default. `audio` controls transcription and derived
copies; playing an unmasked original still plays whatever sound was recorded. `identity` and `audio` need a deliberate
household decision; so does retention of real footage.

Ring (only after the owner approves camera ingestion):

```sh
sudo -u hm-ring /usr/local/lib/hearthmind/venv-ring/bin/hm-ring --config /etc/hearthmind/ring.toml login
sudo -u hm-ring /usr/local/lib/hearthmind/venv-ring/bin/hm-ring --config /etc/hearthmind/ring.toml cameras
sudoedit /etc/hearthmind/ring.toml                 # add camera ids to the allowlist
sudo systemctl enable --now hearthmind-ring
```

Type the Ring password only into that prompt.

Manual import copies files the `hearthmind` user can read:
`sudo -u hearthmind hearthd import SLUG /path/clip.mp4 -start 2027-01-05T08:30:00+01:00`.

## Remote access

`hearthd` listens on loopback. To listen on another address set `listen`,
`tls_cert` and `tls_key`; it refuses non-loopback plain HTTP. Use it over the
home LAN or VPN, never an open port forward.

## Backup and restore

```sh
sudo -u hearthmind hearthd backup /var/lib/hearthmind/backup/db-$(date +%F).db
```

This is a consistent, verified **database** snapshot only. Also copy, with your
own backup tool and encryption: the evidence volumes,
`/var/lib/hearthmind/revocations.jsonl` and `/etc/hearthmind`. Release 1 does
not encrypt or schedule backups.

Restore: stop the service, `hearthd restore FILE`, start it. Deletions made
after the snapshot are replayed from the ledger, so keep the newest ledger.
`hearthd verify` checks every original against its hash.

## Diagnosing

- `hearthd doctor`, the System page, `journalctl -u 'hearthmind*' -u hearthd`.
- `/healthz`, `/readyz`, and `/metrics` (loopback only).
- Clips stuck "pending": the worker is down, or its `model_rev` differs from the
  configuration.

## Pausing and stopping

Privacy page (or `PUT /api/v1/privacy/pause`) pauses ingest or analysis.
`hm-ring disable` stops Ring downloads. Stopping the three services loses no
accepted media.
