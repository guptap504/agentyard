#!/bin/sh
# P16 Q5: run bench-inside.sh natively (userns chroot, same rootfs) and in
# rootless gVisor (systrap, ptrace). Usage: bench.sh native|systrap|ptrace [CACHE]
# CACHE: where GOCACHE/npm cache live inside (default /root/bench-cache, the
# rootfs overlay in gVisor; /workspace/.bench-cache = the host-backed bind mount).
set -eu
cd "$(dirname "$0")"
mode=$1; cache=${2:-}
cp bench-inside.sh ws/proj/.bench-inside.sh
if [ "$mode" = native ]; then
  exec ./nat.sh /usr/bin/env CACHE="${cache:-/workspace/.bench-cache}" RUNS=${RUNS:-3} bash /workspace/.bench-inside.sh
fi
G=$PWD/bin/g16
A=bench-$mode
RUN=$PWD/run/$A; mkdir -p "$RUN"
pkill -f "g16 proxy --listen unix:$RUN/" 2>/dev/null || true
$G proxy --listen "unix:$RUN/egress.sock" --allow registry.npmjs.org --log logs/proxy-$A.jsonl &
PX=$!
R="$PWD/bin/runsc --rootless --network=none --host-uds=open --platform=$mode ${RUNSC_EXTRA:-}"
trap 'kill $PX 2>/dev/null; $R delete -force $A >/dev/null 2>&1 || true' EXIT
python3 -I mkbundle.py bundles/$A --rootfs images/golang \
  --rw ws/proj:/workspace --ro gomodcache:/gomodcache --ro layers/claude:/opt/claude --ro layers/node:/opt/node \
  --ro g16bin:/opt/g16 --rw "$RUN:/run/agentyard" --cwd /workspace \
  --env HTTPS_PROXY=http://127.0.0.1:3128 --env CACHE="${cache:-/root/bench-cache}" --env RUNS=${RUNS:-3} \
  -- sh -c '/opt/g16/g16 fwd 127.0.0.1:3128 /run/agentyard/egress.sock 2>/dev/null & sleep 0.2; exec bash /workspace/.bench-inside.sh'
$R run --bundle bundles/$A $A
