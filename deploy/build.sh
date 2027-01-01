#!/usr/bin/env bash
# Build the release tree as an ordinary user. Needs go, node/npm.
# Usage: deploy/build.sh [OUTPUT_DIR]   (default: build/)
set -euo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$root/build}
version=$(git -C "$root" describe --always --dirty 2>/dev/null || echo dev)

mkdir -p "$out"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out/hearthd" ./cmd/hearthd)
(cd "$root/web" && npm ci --no-audit --no-fund && npm run build)
rm -rf "$out/web" "$out/workers" "$out/adapters" "$out/deploy"
cp -r "$root/web/dist" "$out/web"
# Sources and lock files only: environments are created on the target.
for p in workers adapters/ring; do
  mkdir -p "$out/$p"
  cp -r "$root/$p/src" "$root/$p/pyproject.toml" "$root/$p/uv.lock" "$root/$p/README.md" "$out/$p/"
done
cp "$root/workers/models.lock.json" "$out/workers/"
cp -r "$root/deploy" "$out/deploy"
find "$out" -name __pycache__ -type d -prune -exec rm -rf {} +
echo "built $version into $out"
