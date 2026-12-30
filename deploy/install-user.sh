#!/usr/bin/env bash
# Install or upgrade HearthMind for the current user, without root, from a tree
# made by build.sh. Safe to repeat: it never overwrites configuration, tokens or
# evidence, and it never enables capture, analysis or any camera.
#
# Weaker isolation than install.sh: every service runs as you, so any of your
# programs can read the footage and the Ring login (ADR-0008).
#
# Usage: deploy/install-user.sh [--dry-run] [--fetch-models] [--from DIR] [--data DIR] [--lan]
#   --lan           also serve HTTPS on the home network (port 8443), for phones
#   --data DIR      where evidence, database and models live; used by the first
#                   install only (default ~/.local/share/hearthmind)
set -euo pipefail

src=$(cd "$(dirname "$0")/.." && pwd)
dry=0
fetch=0
lan=0
base=
while [ $# -gt 0 ]; do
  case $1 in
    --dry-run) dry=1 ;;
    --fetch-models) fetch=1 ;;
    --from) src=$(cd "$2" && pwd); shift ;;
    --data) base=$2; shift ;;
    --lan) lan=1 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done

die() { echo "install: $*" >&2; exit 1; }
run() { if [ $dry = 1 ]; then printf 'would run:'; printf ' %q' "$@"; printf '\n'; else "$@"; fi; }

[ "$(id -u)" != 0 ] || die "run as your own user, not root"

lib=$HOME/.local/lib/hearthmind
bin=$HOME/.local/bin
etc=${XDG_CONFIG_HOME:-$HOME/.config}/hearthmind
units=${XDG_CONFIG_HOME:-$HOME/.config}/systemd/user
ring_state=${XDG_STATE_HOME:-$HOME/.local/state}/hearthmind-ring

# A later run keeps the data location of the first one.
if [ -s "$etc/data-dir" ]; then
  previous=$(cat "$etc/data-dir")
  [ -z "$base" ] || [ "$base" = "$previous" ] || die "already installed with data in $previous"
  base=$previous
fi
base=${base:-${XDG_DATA_HOME:-$HOME/.local/share}/hearthmind}
for p in "$base" "$HOME" "$etc"; do
  [[ $p =~ ^/[A-Za-z0-9._/-]+$ ]] || die "path must be absolute, without spaces or special characters: $p"
done
data=$base/data
spool=$base/spool
models=$base/models
uv=${UV:-$(command -v uv || true)}

for f in hearthd web/index.html workers/uv.lock adapters/ring/uv.lock deploy/systemd/hearthd.service; do
  [ -e "$src/$f" ] || die "$src/$f is missing; run deploy/build.sh first and pass --from"
done
[ -n "$uv" ] || die "uv not found; set UV=/path/to/uv"

umask 077
run mkdir -p "$lib/src/adapters" "$bin" "$etc" "$units" "$data" "$models" "$ring_state" \
  "$spool/staging" "$spool/ready" "$spool/receipts" "$spool/scans" "$spool/rejected"
run chmod 700 "$etc" "$base" "$data" "$spool" "$ring_state"
[ $dry = 1 ] || printf '%s\n' "$base" >"$etc/data-dir"

run install -m 0755 "$src/hearthd" "$lib/hearthd"
run rm -rf "$lib/web" "$lib/src/workers" "$lib/src/adapters/ring"
run cp -r "$src/web" "$lib/web"
run cp -r "$src/workers" "$lib/src/workers"
run cp -r "$src/adapters/ring" "$lib/src/adapters/ring"

for p in workers:workers adapters/ring:ring; do
  run env UV_PROJECT_ENVIRONMENT="$lib/venv-${p#*:}" UV_PYTHON_INSTALL_DIR="$lib/python" \
    "$uv" sync --project "$lib/src/${p%:*}" --frozen --no-dev --no-editable
done

# A worker configured for the GPU needs the CUDA wheels again after every sync. The GPU
# ONNX Runtime shares files with the CPU one, so it must be installed last.
if grep -qs '^HM_DEVICE=cuda$' "$etc/worker.env"; then
  run env UV_PROJECT_ENVIRONMENT="$lib/venv-workers" UV_PYTHON_INSTALL_DIR="$lib/python" \
    "$uv" sync --project "$lib/src/workers" --frozen --no-dev --no-editable --extra cuda
  ort=1.32.0
  [ $dry = 1 ] || ort=$("$lib/venv-workers/bin/python" -I -c \
    'from importlib.metadata import version; print(version("onnxruntime-gpu"))')
  run "$uv" pip install --python "$lib/venv-workers/bin/python" --reinstall --no-deps \
    "onnxruntime-gpu==$ort"
fi

lock="$lib/src/workers/models.lock.json"
if [ $fetch = 1 ]; then
  run env HM_MODEL_DIR="$models" HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" fetch
fi

# Commands that find this installation's configuration by themselves.
if [ $dry = 0 ]; then
  cat >"$bin/hearthd" <<WRAP
#!/bin/sh
export HEARTHMIND_CONFIG="\${HEARTHMIND_CONFIG:-$etc/hearthmind.yaml}"
exec "$lib/hearthd" "\$@"
WRAP
  cat >"$bin/hm-ring" <<WRAP
#!/bin/sh
exec "$lib/venv-ring/bin/hm-ring" --config "$etc/ring.toml" "\$@"
WRAP
  chmod 700 "$bin/hearthd" "$bin/hm-ring"
fi

if [ $dry = 0 ] && [ ! -e "$etc/hearthmind.yaml" ]; then
  zone=$(timedatectl show -p Timezone --value 2>/dev/null || true)
  {
    sed -e "s|^timezone: UTC |timezone: ${zone:-UTC} |" \
      -e "s|^web_dir: .*|web_dir: $lib/web|" \
      -e "s|^data_dir: .*|data_dir: $data|" \
      -e "s|^spool_dir: .*|spool_dir: $spool|" "$src/deploy/config/hearthmind.example.yaml"
    # Jobs are only handed to workers that loaded exactly this model revision.
    echo "processors:"
    HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" revs |
      awk -F'\t' '$1 != "embed" && $1 != "ocr" { printf "  %s: {version: \"%s\", model_rev: \"%s\"}\n", $1, $3, $2 }'
    HM_MODEL_LOCK="$lock" "$lib/venv-workers/bin/hm-models" revs |
      awk -F'\t' '$1 == "embed" { printf "embedding: {url: \"http://127.0.0.1:18091\", model: \"%s\"}\n", $2 }'
  } >"$etc/hearthmind.yaml.new"
  mv "$etc/hearthmind.yaml.new" "$etc/hearthmind.yaml"
fi
if [ $dry = 0 ] && [ ! -e "$etc/ring.toml" ]; then
  sed -e "s|^spool_dir = .*|spool_dir = \"$spool\"|" -e "s|^state_dir = .*|state_dir = \"$ring_state\"|" \
    "$src/deploy/config/ring.example.toml" >"$etc/ring.toml"
fi

run "$bin/hearthd" init
if [ $dry = 0 ] && [ ! -s "$etc/worker.token" ]; then
  "$bin/hearthd" worker token main >"$etc/worker.token"
fi

# The web setup page reaches the Ring service over loopback with this secret.
if [ $dry = 0 ]; then
  [ -s "$etc/ring-control.token" ] || head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n' >"$etc/ring-control.token"
  grep -q '^control_token_file' "$etc/ring.toml" ||
    printf 'control_token_file = "%s"\n' "$etc/ring-control.token" >>"$etc/ring.toml"
  grep -q '^model_catalog:' "$etc/hearthmind.yaml" ||
    printf 'model_catalog: {lock: "%s", dir: "%s"}\n' "$lock" "$models" >>"$etc/hearthmind.yaml"
  grep -q '^ring_control:' "$etc/hearthmind.yaml" ||
    printf 'ring_control: {url: "http://127.0.0.1:18092", token_file: "%s"}\n' "$etc/ring-control.token" >>"$etc/hearthmind.yaml"
  if [ $lan = 1 ]; then
    "$bin/hearthd" lan-cert "$etc" >/dev/null
    grep -q '^lan:' "$etc/hearthmind.yaml" ||
      printf 'lan: {listen: "0.0.0.0:8443", tls_cert: "%s", tls_key: "%s"}\n' "$etc/lan.crt" "$etc/lan.key" >>"$etc/hearthmind.yaml"
  fi
fi

# User units are the system units without accounts and without the sandboxing
# that a user service manager cannot apply.
for unit in "$src"/deploy/systemd/*.service; do
  name=$(basename "$unit")
  if [ $dry = 1 ]; then echo "would write: $units/$name"; continue; fi
  sed -E \
    -e '/^(User|SupplementaryGroups|ReadWritePaths|ProtectSystem|ProtectHome|PrivateTmp|PrivateDevices|ProtectKernelTunables|ProtectKernelModules|ProtectControlGroups|RestrictSUIDSGID|IPAddressDeny|IPAddressAllow)=/d' \
    -e '/^# (Add export|  systemctl edit)/d' \
    -e 's|^UMask=.*|UMask=0077|' \
    -e "s|/usr/local/bin/hearthd serve|$bin/hearthd serve|" \
    -e "s|/usr/local/lib/hearthmind|$lib|g" \
    -e "s|/var/lib/hearthmind-models|$models|g" \
    -e "s|/etc/hearthmind|$etc|g" \
    -e 's|^WantedBy=.*|WantedBy=default.target|' \
    "$unit" >"$units/$name"
done
# A second card: HM_GPU_RESOURCE (and anything else that differs) in worker-2.env
# adds a second worker like the first.
second=
if [ -e "$etc/worker-2.env" ]; then
  second=hearthmind-worker-2.service
  if [ $dry = 0 ]; then
    sed -e "s|^EnvironmentFile=-.*/worker.env$|&\nEnvironmentFile=$etc/worker-2.env|" \
      -e 's|^Description=.*|& (second GPU)|' "$units/hearthmind-worker.service" >"$units/$second"
  fi
fi
run systemctl --user daemon-reload
# The Ring service contacts Ring only after someone signs in and asks for a download.
run systemctl --user enable hearthd.service hearthmind-embed.service hearthmind-worker.service hearthmind-ring.service $second
run systemctl --user restart hearthd.service hearthmind-embed.service hearthmind-worker.service hearthmind-ring.service $second

if [ "$(loginctl show-user "$(id -un)" -p Linger --value 2>/dev/null)" != yes ]; then
  echo "note: services stop when you log out; to keep them running: loginctl enable-linger"
fi
cat <<MSG

Installed for $(id -un); data in $base. Next steps:
  hearthd user set YOURNAME admin
  hearthd doctor
  open http://127.0.0.1:8490 (remote access needs TLS: see docs/OPERATIONS.md)
Capture and analysis stay off until you enable them per camera.
MSG
