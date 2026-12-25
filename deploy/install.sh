#!/usr/bin/env bash
# Install or upgrade HearthMind natively from a tree made by build.sh.
# Safe to repeat: it never overwrites configuration, tokens or evidence, and it
# never enables capture, analysis or any camera.
#
# Usage: sudo deploy/install.sh [--dry-run] [--fetch-models] [--from DIR]
#   --fetch-models  download the pinned model files (contacts huggingface.co)
#   --dry-run       print what would be done, change nothing
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
dry=0
fetch=0
while [ $# -gt 0 ]; do
  case $1 in
    --dry-run) dry=1 ;;
    --fetch-models) fetch=1 ;;
    --from) src=$(cd "$2" && pwd); shift ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done

lib=/usr/local/lib/hearthmind
etc=/etc/hearthmind
data=/var/lib/hearthmind
spool=/var/lib/hearthmind-spool
models=/var/lib/hearthmind-models
uv=${UV:-$(command -v uv || true)}

run() { if [ $dry = 1 ]; then printf 'would run:'; printf ' %q' "$@"; printf '\n'; else "$@"; fi; }
die() { echo "install: $*" >&2; exit 1; }

for f in hearthd web/index.html workers/uv.lock adapters/ring/uv.lock deploy/systemd/hearthd.service; do
  [ -e "$src/$f" ] || die "$src/$f is missing; run deploy/build.sh first and pass --from"
done
[ -n "$uv" ] || die "uv not found; set UV=/path/to/uv"
[ $dry = 1 ] || [ "$(id -u)" = 0 ] || die "run as root (or use --dry-run)"

# Accounts: the core owns evidence and the database; workers and the Ring
# adapter get neither. Only core and adapter share the spool.
getent group hm-spool >/dev/null || run groupadd --system hm-spool
for u in hearthmind hm-worker hm-ring; do
  getent passwd "$u" >/dev/null ||
    run useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$u"
done
run usermod -aG hm-spool hearthmind
run usermod -aG hm-spool hm-ring

run install -d -m 0755 "$lib" "$etc" "$models"
run install -d -m 0750 -o hearthmind -g hearthmind "$data"
run install -d -m 2770 -o hearthmind -g hm-spool "$spool" "$spool/staging" "$spool/ready" \
  "$spool/receipts" "$spool/scans" "$spool/rejected"
run install -d -m 0700 -o hm-ring -g hm-ring /var/lib/hearthmind-ring

run install -m 0755 "$src/hearthd" /usr/local/bin/hearthd
run rm -rf "$lib/web" "$lib/src"
run cp -r "$src/web" "$lib/web"
run install -d -m 0755 "$lib/src/adapters"
run cp -r "$src/workers" "$lib/src/workers"
run cp -r "$src/adapters/ring" "$lib/src/adapters/ring"
run chmod -R u=rwX,go=rX "$lib/web" "$lib/src"

# Locked Python environments, with an interpreter every service user can read.
for p in workers:workers adapters/ring:ring; do
  run env UV_PROJECT_ENVIRONMENT="$lib/venv-${p#*:}" UV_PYTHON_INSTALL_DIR="$lib/python" \
    "$uv" sync --project "$lib/src/${p%:*}" --frozen --no-dev --no-editable
done

lock="$lib/src/workers/models.lock.json"
if [ $fetch = 1 ]; then
  run env HM_MODEL_DIR="$models" HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" fetch
  run chmod -R u=rwX,go=rX "$models"
fi

if [ ! -e "$etc/hearthmind.yaml" ]; then
  run install -m 0640 -o root -g hearthmind "$src/deploy/config/hearthmind.example.yaml" "$etc/hearthmind.yaml"
  # Jobs are only handed to workers that loaded exactly this model revision.
  if [ $dry = 0 ]; then
    {
      echo "processors:"
      HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" revs |
        awk -F'\t' '$1 != "embed" && $1 != "ocr" { printf "  %s: {version: \"%s\", model_rev: \"%s\"}\n", $1, $3, $2 }'
      HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" revs |
        awk -F'\t' '$1 == "embed" { printf "embedding: {url: \"http://127.0.0.1:18091\", model: \"%s\"}\n", $2 }'
    } >>"$etc/hearthmind.yaml"
  fi
fi
[ -e "$etc/ring.toml" ] ||
  run install -m 0640 -o root -g hm-ring "$src/deploy/config/ring.example.toml" "$etc/ring.toml"

run runuser -u hearthmind -- /usr/local/bin/hearthd -config "$etc/hearthmind.yaml" init

if [ ! -s "$etc/worker.token" ] && [ $dry = 0 ]; then
  token=$(runuser -u hearthmind -- /usr/local/bin/hearthd -config "$etc/hearthmind.yaml" worker token main)
  install -m 0640 -o root -g hm-worker /dev/null "$etc/worker.token"
  printf '%s\n' "$token" >"$etc/worker.token"
fi

# The web setup page reaches the Ring service over loopback with this secret.
if [ $dry = 0 ]; then
  if [ ! -s "$etc/ring-control.token" ]; then
    install -m 0640 -o root -g hm-spool /dev/null "$etc/ring-control.token"
    head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$etc/ring-control.token"
  fi
  grep -q '^control_token_file' "$etc/ring.toml" ||
    printf 'control_token_file = "%s"\n' "$etc/ring-control.token" >>"$etc/ring.toml"
  grep -q '^model_catalog:' "$etc/hearthmind.yaml" ||
    printf 'model_catalog: {lock: "%s", dir: "%s"}\n' "$lock" "$models" >>"$etc/hearthmind.yaml"
  grep -q '^ring_control:' "$etc/hearthmind.yaml" ||
    printf 'ring_control: {url: "http://127.0.0.1:18092", token_file: "%s"}\n' "$etc/ring-control.token" >>"$etc/hearthmind.yaml"
fi

for unit in "$src"/deploy/systemd/*.service; do
  run install -m 0644 "$unit" /etc/systemd/system/
done
run systemctl daemon-reload
# The Ring service contacts Ring only after someone signs in and asks for a download.
run systemctl enable hearthd.service hearthmind-embed.service hearthmind-worker.service hearthmind-ring.service
run systemctl restart hearthd.service hearthmind-embed.service hearthmind-worker.service hearthmind-ring.service

cat <<MSG

Installed. Next steps:
  sudo -u hearthmind hearthd user set YOURNAME admin
  sudo -u hearthmind hearthd doctor
  open http://127.0.0.1:8490 (remote access needs TLS: see docs/OPERATIONS.md)
Capture and analysis stay off until you enable them per camera.
MSG
