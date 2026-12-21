#!/bin/sh
# Build the agent base template: Smolfile init on a build VM, then pack it.
# Output: out/agent-base (stub) + out/agent-base.smolmachine (the template).
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
BUILD_VM="${BUILD_VM:-sm-p5-build}"
OUT="$HERE/out/agent-base"
mkdir -p "$HERE/out"
t0=$(date +%s)
smolvm machine delete --name "$BUILD_VM" -f >/dev/null 2>&1 || true
# Smolfile-relative volumes ("." ) resolve against the CWD, not the Smolfile dir, so cd first.
(cd "$HERE/template" && smolvm machine create --name "$BUILD_VM" -s Smolfile)
smolvm machine start --name "$BUILD_VM"          # first start runs init
t1=$(date +%s)
# Assert the provisioning actually happened before packing (a pack of an empty machine still boots).
smolvm machine exec --name "$BUILD_VM" -- cat /etc/agentyard-template
smolvm machine exec --name "$BUILD_VM" -u agent -- claude --version
smolvm machine stop --name "$BUILD_VM"
t2=$(date +%s)
rm -f "$OUT" "$OUT.smolmachine"
smolvm pack create --from-vm "$BUILD_VM" -o "$OUT"
t3=$(date +%s)
[ -n "${KEEP_BUILD_VM:-}" ] || smolvm machine delete --name "$BUILD_VM" -f
ls -la "$HERE/out"
echo "timing: init=$((t1-t0))s stop=$((t2-t1))s pack=$((t3-t2))s total=$((t3-t0))s"
