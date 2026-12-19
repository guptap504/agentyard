#!/bin/sh
# Build out/agy-base.smolmachine = P5 agent-base + pinned agy. Build egress: storage.googleapis.com only.
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
BASE="${BASE:-$HERE/../05-templates-state/out/agent-base.smolmachine}"
BUILD_VM="${BUILD_VM:-sm-p9-build}"
OUT="$HERE/out/agy-base"
mkdir -p "$HERE/out"
t0=$(date +%s)
smolvm machine delete --name "$BUILD_VM" -f >/dev/null 2>&1 || true
smolvm machine create --name "$BUILD_VM" --from "$BASE" \
  -v "$HERE/template:/agentyard-build:ro" --allow-host storage.googleapis.com
smolvm machine start --name "$BUILD_VM"
smolvm machine exec --name "$BUILD_VM" -u root -- sh /agentyard-build/install-agy.sh
t1=$(date +%s)
smolvm machine egress-events --name "$BUILD_VM" --json > "$HERE/out/build-egress.json" || true
smolvm machine stop --name "$BUILD_VM"
rm -f "$OUT" "$OUT.smolmachine"
smolvm pack create --from-vm "$BUILD_VM" -o "$OUT"
t2=$(date +%s)
[ -n "${KEEP_BUILD_VM:-}" ] || smolvm machine delete --name "$BUILD_VM" -f
ls -la "$HERE/out"
echo "timing: install=$((t1-t0))s pack=$((t2-t1))s total=$((t2-t0))s"
