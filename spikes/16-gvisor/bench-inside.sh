#!/bin/bash
# P16 Q5 workloads. The same script runs natively (nat.sh: a userns chroot into
# the same rootfs) and inside gVisor, so binaries and inputs are identical.
# Expects: /workspace/agentyard (source), /workspace/prom (git repo),
# /workspace/hello (std-only program), /workspace/npmtest (package.json),
# /gomodcache (read-only, prefilled), /opt/claude, /opt/node.
# Writes "name run seconds" lines.
set -u
RUNS=${RUNS:-3}
CACHE=${CACHE:-/root/bench-cache}   # on the rootfs overlay inside gVisor, like an agent's $HOME
export GOMODCACHE=/gomodcache GOFLAGS=-mod=mod GOTOOLCHAIN=local GOPROXY=off GOTELEMETRY=off
export PATH=/opt/node/bin:/usr/local/go/bin:$PATH
t() { # name run cmd...
  local n=$1 r=$2; shift 2
  local s=$(date +%s%N)
  "$@" >/tmp/bench.out 2>&1 || { echo "FAIL $n: $(tail -3 /tmp/bench.out)"; }
  local e=$(date +%s%N)
  awk -v n="$n" -v r="$r" -v d=$((e - s)) 'BEGIN{printf "%-22s %d %.3f\n", n, r, d/1e9}'
}
for r in $(seq 1 $RUNS); do
  t claude-version $r /opt/claude/claude --version
done
for r in $(seq 1 $RUNS); do
  export GOCACHE=$CACHE/go-hello-$r; rm -rf $GOCACHE
  cd /workspace/hello
  t hello-cold-build $r go build -o /tmp/hello .
  t hello-warm-build $r go build -o /tmp/hello .
  t hello-vet $r go vet .
done
for r in $(seq 1 $RUNS); do
  export GOCACHE=$CACHE/go-sm-$r; rm -rf $GOCACHE
  cd /workspace/agentyard
  t agentyard-cold-build $r go build -o /tmp/agentyard ./cmd/agentyard
  t agentyard-warm-build $r go build -o /tmp/agentyard ./cmd/agentyard
  t agentyard-vet $r go vet ./...
done
rm -rf $CACHE/go-*
cd /workspace/prom
for r in $(seq 1 $RUNS); do
  t git-status $r git status --porcelain
  t git-log-count $r sh -c 'git log --oneline | wc -l'
  t git-grep $r git grep -c -e func
done
if [ -d /workspace/npmtest ] && [ -x /opt/node/bin/npm ]; then
  cd /workspace/npmtest
  export npm_config_cache=$CACHE/npm npm_config_update_notifier=false npm_config_fund=false npm_config_audit=false
  rm -rf node_modules; npm install --prefer-online >/tmp/npm-warmup.out 2>&1 || echo "FAIL npm warmup: $(tail -3 /tmp/npm-warmup.out)"
  for r in $(seq 1 $RUNS); do
    rm -rf node_modules
    t npm-install-cached $r npm install --prefer-offline --no-audit
  done
  t node-tsc-version 1 node node_modules/typescript/bin/tsc --version
fi
