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

GPU inference is optional. `install.sh` needs a second install step it does not
perform (see `workers/README.md`). `install-user.sh` performs it when
`~/.config/hearthmind/worker.env` contains the line `HM_DEVICE=cuda`; put
`HM_COORDINATOR=resource-leased` and `HM_GPU_RESOURCE=gpu0` or `gpu1` there too,
then run the installer again. Model licences and attributions are in
`THIRD_PARTY_NOTICES.md`.

## User-level install (no root)

```sh
deploy/build.sh
build/deploy/install-user.sh --data /path/on/a/big/disk --fetch-models
```

It installs under `~/.local`, `~/.config/hearthmind` and systemd user units.
Use `hearthd ...` and `hm-ring ...` directly, without `sudo -u`; start Ring with
`systemctl --user enable --now hearthmind-ring`. Run `loginctl enable-linger`
if the services should run while you are logged out. Upgrade by running the same
two commands (`--data` is remembered).

**From a phone on the same Wi-Fi:** add `--lan`, then open
`https://COMPUTER-ADDRESS:8443`. The certificate is self-signed, so the browser
warns once. Anyone on that network can reach the sign-in page; worker routes and
metrics are not served there. Delete `lan.crt` and `lan.key` and run the
installer again if the computer's address changes.

**After the first account**, everything else can be done in the web app: the
Setup page walks through Ring, cameras, retention, backup, downloads and naming
people; System check shows what is wrong and how to fix it. A backup chosen
there applies only when the configuration file has no `backup.dir`.

**Ring from the web app:** an administrator signs in to Ring, chooses cameras and
starts downloads on the Setup page, where the number of days to fetch is also
chosen. Downloading repeats on its own only after
"Keep downloading" is switched on.

**Weaker isolation:** all services run as you, without the unit sandboxing, so
any program running as your user, or a compromised media or model library, can
read the footage and the Ring login. Use the system install if that matters.
To remove it: `systemctl --user disable --now hearthd hearthmind-worker hearthmind-embed hearthmind-ring`, then
delete the folders above and the data directory.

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

## Notifications

Set `push.enabled` and `push.contact` in the configuration, restart, then each
person turns notifications on in the app (this needs HTTPS). A push carries no
content: the browser vendor's push service learns only that something happened
and when.

## Optional cloud question routing

Off by default and not needed for any feature. It needs both the `cloud` block
(HTTPS only) and an administrator switching it on under Privacy. Only the
question text and fixed instructions are sent; the provider picks a tool and the
core answers locally. Known person, pet, camera and location names are replaced
by placeholders, and questions containing long digit runs, addresses or links
stay local. This replacement is best effort: a name HearthMind does not know, or
any other private detail typed into a question, is sent as written. Every
dispatch is listed under Privacy. Do not enable it without the household's
agreement.

## Backup and restore

Scheduled backups are off until configured. They are always encrypted.

```sh
sudo -u hearthmind hearthd backup-key /var/lib/hearthmind/backup.identity
```

Copy that file somewhere off this machine: without it no backup can be read, and
a disk failure also destroys the local copy. Then, with `/mnt/backup` on a
different disk:

```yaml
backup:
  dir: /mnt/backup/hearthmind
  recipients: ["age1..."]        # printed by backup-key
  at: "03:30"
  include_evidence: true         # originals too; otherwise a disk loss is permanent for footage
```

```sh
sudo systemctl edit hearthd      # [Service] ReadWritePaths=/mnt/backup/hearthmind
sudo -u hearthmind hearthd backup-run
sudo -u hearthmind hearthd backup-drill /var/lib/hearthmind/backup.identity
```

An archive holds a verified database snapshot, the deletion ledger,
`hearthmind.yaml` and the push key. Worker and Ring tokens are not included:
create them again. Originals are stored once each; evicted and erased ones are
removed at the next run, but older archives still list their metadata until they
expire (7 daily and 4 weekly by default).

Restore, with `hearthd` stopped:

```sh
sudo -u hearthmind hearthd restore-archive ARCHIVE IDENTITY
sudo -u hearthmind hearthd restore-evidence IDENTITY
sudo systemctl start hearthd     # replays later deletions before serving
sudo -u hearthmind hearthd verify
```

`hearthd backup FILE` still writes a plain database snapshot for local use.

## Retention

Originals are kept forever unless an administrator sets `retain_days` on a
camera; then older, unpinned originals are evicted and their history remains.
The System page forecasts when the disk fills.

## Diagnosing

- `hearthd doctor`, the System page, `journalctl -u 'hearthmind*' -u hearthd`.
- `/healthz`, `/readyz`, and `/metrics` (loopback only).
- Clips stuck "pending": the worker is down, or its `model_rev` differs from the
  configuration.

## Changing models

A new model or processor version applies to new work. To redo history, use
`POST /api/v1/reprocess` (or a clip's reprocess button). Earlier results are
kept and can be compared per clip. New results become current as they arrive,
so compare a candidate model with the evaluation harness before configuring it.

`sudo -u hearthmind hearthd diagnostics report.json` writes versions, counts
and states with no names, paths or recorded content.

## Pausing and stopping

Privacy page (or `PUT /api/v1/privacy/pause`) pauses ingest or analysis.
`hm-ring disable` stops Ring downloads. Stopping the three services loses no
accepted media.

## Descriptions on a shared model server

Descriptions need a vision-capable preset. With a llama.cpp router that people
also use, give HearthMind its own preset (same model plus `mmproj`), take the
router's lease, and limit descriptions to quiet hours. A router that keeps one
model loaded (`--models-max 1`) swaps models: the next text request waits for a
reload.

```yaml
compute: {coordinator: resource-leased, url: "http://127.0.0.1:17420", resources: {model_server: llm}}
model_server: {url: "http://127.0.0.1:8080", trusted: true, describe_preset: qwen4-vision, describe_hours: "01:00-07:00"}
```

Descriptions run one at a time by default. To run two, set `describe_parallel: 2`
under `model_server` and give the same preset `parallel = 2` in the model
server's preset file (the context size is divided between the slots). Calls that
overlap share one compute lease for at most `compute.max_hold`; after that the
lease is released so that others waiting for the GPU get a turn.

The lease only sees users who take it; requests sent straight to the router are
invisible to it. Descriptions also need the camera's `describe` permission.

## How recognition matches

A very strong match is used as a name without asking ("likely", never
"confirmed"): a face at `identity.likely_face`, or clothing and shape at
`identity.auto_body` (0.80) with `identity.auto_margin` (0.1) over the next
person. Such sightings are listed apart on the review page, teach recognition
nothing, and `auto_body: 2` switches the clothing rule off (ADR-0011).

Faces are compared across all days. Appearance (clothing and shape) is compared
only between clips started within `identity.body_hours` (default 6) of each
other, against what somebody named and against tracks recognised by face. An
appearance match is never itself a source for further matches. Suggestions are re-evaluated when somebody is named or a face
is recognised.

The review page shows one card per visit: sightings from one camera, at most ten
minutes apart, with the same suggestion or look, or carrying on from the same
spot in a clip. Two subjects on screen apart at once are never one visit. A visit
is a proposal and is not stored; tap a picture to leave it out before naming.

## After changing the appearance model

Update `processors.identify.model_rev`, restart, and identify existing clips
again from the Operations page. When those jobs have finished, run
`hearthd rematch` once, so that early results are compared against all labels.

## Leaving the GPUs to something else

| Command | What waits |
|---|---|
| `hearthd pause [3h]` | video descriptions and daily stories |
| `hearthd pause gpu [3h]` | all GPU work: also detection, recognition and transcripts |
| `hearthd resume` | ends either pause |

The default is 24 hours and no restart is needed. Recordings are still collected
and checked, and queued work is kept. Work already running finishes first, then
the leases are released. `pause gpu` also unloads the description model from the
model server. Questions asked in the app still load a model. This is not the
privacy pause, which stops analysis and cancels queued work.

## Two GPUs

Create `~/.config/hearthmind/worker-2.env` with `HM_GPU_RESOURCE=gpu0` (the other
card) and install again: a second worker shares the queue. Descriptions need
every card, so they wait while more than 150 other model jobs are queued.
