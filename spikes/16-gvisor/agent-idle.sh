#!/bin/bash
# P16 Q7: what one idle "agent" sandbox costs: Rex server inside, Claude in a
# block (no login; a placeholder API key that the host proxy swaps for an
# obviously FAKE key), egress only through the host proxy. Memory is reported
# as non-file memory (Pss_Anon + Pss_Shmem: the sentry's memory file is a
# memfd), plus file-backed pages (the claude/rex binaries, reclaimable).
set -u
cd "$(dirname "$0")"
N=${N:-1}
G=$PWD/bin/g16
R="$PWD/bin/runsc --rootless --network=none --host-uds=all --platform=${PLATFORM:-systrap}"
H=$PWD/layers/rex/usr/bin/rex
avail() { awk '/MemAvailable/{print $2}' /proc/meminfo; }
memof() { # id -> "anon+shmem file" kB summed over the sandbox tree and gofer
  local id=$1 spid; spid=$($R state $id | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["pid"])')
  local ps="$spid $(pgrep -P $spid | tr '\n' ' ')"; for c in $(pgrep -P $spid); do ps="$ps $(pgrep -P $c | tr '\n' ' ')"; done
  ps="$ps $(pgrep -f "runsc-gofer .* ${id}\$")"
  for p in $ps; do cat /proc/$p/smaps_rollup 2>/dev/null; done | awk '/^Pss_Anon:|^Pss_Shmem:/{a+=$2} /^Pss_File:/{f+=$2} END{printf "%d %d\n", a, f}'
}
[ -f certs/ca.pem ] || $G certs certs api.fake-anthropic.test api.anthropic.com
mkdir -p secrets; printf 'sk-ant-api03-FAKE-P16-NOT-A-REAL-KEY-0123456789' > secrets/token; chmod 600 secrets/token
PH=SMOL_PLACEHOLDER_CLAUDE_$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
a0=$(avail)
for i in $(seq 1 $N); do
  A=idle$i; RUN=$PWD/run/$A; rm -rf "$RUN"; mkdir -p "$RUN" ws/idle$i
  cat images/golang/etc/ssl/certs/ca-certificates.crt certs/ca.pem > "$RUN/ca-bundle.pem"; cp certs/ca.pem "$RUN/agentyard-ca.pem"
  $G proxy --listen "unix:$RUN/egress.sock" --allow api.anthropic.com --swap api.anthropic.com --placeholder "$PH" \
    --token-file secrets/token --ca certs --log logs/proxy-$A.jsonl 2>/dev/null &
  python3 -I mkbundle.py bundles/$A --rootfs images/golang \
    --rw ws/idle$i:/workspace --ro layers/rex/usr/bin:/opt/rex/bin --ro layers/claude:/opt/claude --ro g16bin:/opt/g16 \
    --rw "$RUN:/run/agentyard" --ro "$RUN/ca-bundle.pem:/etc/ssl/certs/ca-certificates.crt" --cwd /workspace \
    --env HTTPS_PROXY=http://127.0.0.1:3128 --env NO_PROXY=localhost,127.0.0.1 --env NODE_EXTRA_CA_CERTS=/run/agentyard/agentyard-ca.pem \
    --env ANTHROPIC_API_KEY="$PH" --env IS_SANDBOX=1 --env CLAUDE_CONFIG_DIR=/run/agentyard/claude --env CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 --env DISABLE_AUTOUPDATER=1 \
    --env CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1 --env ENABLE_CLAUDEAI_MCP_SERVERS=false \
    -- sh -c '/opt/g16/g16 fwd 127.0.0.1:3128 /run/agentyard/egress.sock 2>/dev/null & exec /opt/rex/bin/rex server run --listen unix:///run/agentyard/rex.sock --log-format text'
  # Seed Claude's state as P6 does (skips onboarding, which checks platform.claude.com; pre-approves the placeholder key).
  mkdir -p "$RUN/claude"; printf '{"hasCompletedOnboarding":true,"lastOnboardingVersion":"2.1.352","projects":{"/workspace":{"hasTrustDialogAccepted":true}},"customApiKeyResponses":{"approved":["%s"],"rejected":[]}}' "${PH: -20}" > "$RUN/claude/.claude.json"
  $R run --detach --bundle bundles/$A $A >logs/$A.log 2>&1 </dev/null
  rx() { $H -S "unix://$RUN/rex.sock" --autostart=false "$@"; }
  until rx server status >/dev/null 2>&1; do sleep 0.1; done
  rx new p16 --window claude --json -- sh -c '/opt/claude/claude; echo CLAUDE-EXIT=$?; sleep 3600' >/dev/null
done
sleep 20
a1=$(avail)
echo "== $N idle agent sandbox(es): MemAvailable drop $(( (a0 - a1) / 1024 )) MB total, $(( (a0 - a1) / N / 1024 )) MB each"
for i in $(seq 1 $N); do
  read an fi < <(memof idle$i)
  echo "idle$i: anon+shmem $((an / 1024)) MB, file-backed $((fi / 1024)) MB; usage: $($R usage idle$i | tr -d '\n ')"
done
RUN=$PWD/run/idle1; rx() { $H -S "unix://$RUN/rex.sock" --autostart=false "$@"; }
B=$(rx block ls -s p16 --json | python3 -I -c 'import json,sys
d=json.load(sys.stdin); d=d.get("blocks",d) if isinstance(d,dict) else d
print(d[0].get("block_id") or d[0].get("id"))')
echo "--- idle1 Claude screen:"; rx capture -s p16 -b "$B" --trim | grep -v '^\s*$' | head -14
echo "--- idle1 processes:"; $R exec idle1 ps -eo pid,rss,args | cut -c1-90
echo "--- proxy log idle1:"; cat logs/proxy-idle1.jsonl
[ "${KEEP:-0}" = 1 ] && exit 0
for i in $(seq 1 $N); do $R delete -force idle$i >/dev/null 2>&1; pkill -f "g16 proxy --listen unix:$PWD/run/idle$i/" ; done
