#!/bin/sh
# Build out/agent-rex.smolmachine = P5 agent-base + Rex 1.0.1 server (linux/arm64 .deb).
# No egress: the build VM gets --outbound-localhost-only and the .deb through a read-only mount.
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
P5="$HERE/../05-templates-state/out/agent-base.smolmachine"
BUILD_VM=sm-p8-build
OUT="$HERE/out/agent-rex"
"$HERE/fetch-rex.sh"
mkdir -p "$HERE/out"
t0=$(date +%s)
smolvm machine delete --name "$BUILD_VM" -f >/dev/null 2>&1 || true
smolvm machine create --name "$BUILD_VM" --from "$P5" --outbound-localhost-only \
  -v "$HOME/.agentyard-spike/p8/dl-deb:/p8dl:ro" -v "$HERE/template:/p8build:ro" \
  --init 'sh /p8build/init-rex.sh'
smolvm machine start --name "$BUILD_VM"
smolvm machine exec --name "$BUILD_VM" -- sh -c 'grep ^rex= /etc/agentyard-template && rex version'
smolvm machine stop --name "$BUILD_VM"
rm -f "$OUT" "$OUT.smolmachine"
smolvm pack create --from-vm "$BUILD_VM" -o "$OUT"
smolvm machine delete --name "$BUILD_VM" -f
t1=$(date +%s)
ls -la "$HERE/out"
echo "timing: total=$((t1-t0))s"
