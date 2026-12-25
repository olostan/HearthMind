# Ring adapter and manual import

Writes the spool described in `schemas/CONTRACT.md` section 1. It has no database
access and never deletes originals. Only `run`, `login` and `cameras` contact Ring,
with your own account and subscription; the API is unofficial (ADR-0004).

```toml
# ring.toml  (HM_RING_CONFIG)
spool_dir = "/var/lib/hearthmind/spool"
state_dir = "/var/lib/hearthmind-ring"   # token (0600), ledger, kill switch
cameras = []                             # Ring camera ids; EMPTY downloads NOTHING
# poll_interval_s = 300
# overlap_hours = 24
# request_interval_s = 2.0
# min_free_bytes = 21474836480
# max_downloads_per_cycle = 500
# download_days = 3
```

```sh
uv run hm-ring --config ring.toml login      # prompts for password and 2FA code
uv run hm-ring --config ring.toml cameras    # ids to put in the allowlist
uv run hm-ring --config ring.toml run [--once]
uv run hm-ring --config ring.toml serve      # web setup; downloads on request (needs control_token_file)
uv run hm-ring --config ring.toml status
uv run hm-ring --config ring.toml disable | enable
uv run hm-import --spool /var/lib/hearthmind/spool --camera <slug> [--start ISO+offset | --use-mtime] PATH...
```

Switching automatic downloads on fetches new recordings only; choosing the
number of days again asks for older ones too. Only recordings from the last `download_days` (default 3, set on the Setup page;
0 means all) are listed and fetched, newest first, with cameras taking turns.
`max_downloads_per_cycle` caps one batch. Widening the window walks further back.
Later runs rescan an overlap window.
Unresolved downloads stay in the ledger until they succeed. A scan report states
what Ring enumerated, never that nothing happened. Clips are fetched through the
signed playback link, without Ring credentials, and held in memory once. The
library's recording endpoint returns 404 for many camera models.
