#!/bin/bash
# P16 Q7: start times, idle memory, and survival of the ssh session.
# Usage: lifetime.sh start|mem|survive-start|survive-check|clean
set -u
cd "$(dirname "$0")"
PLATFORM=${PLATFORM:-systrap}
R="$PWD/bin/runsc --rootless --network=none --host-uds=open --platform=$PLATFORM"
ms() { echo $(( ($(date +%s%N) - $1) / 1000000 )); }

# pss <container>: PSS and RSS (kB) of the sandbox tree (sentry + systrap stubs) and the gofer.
pss() {
  local id=$1 spid gpid
  spid=$($R state $id 2>/dev/null | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["pid"])')
  gpid=$(pgrep -f "runsc-gofer .* ${id}\$" | head -1)
  local tree="$spid $(pgrep -P $spid | tr '\n' ' ')"
  for c in $(pgrep -P $spid); do tree="$tree $(pgrep -P $c | tr '\n' ' ')"; done
  local sp=0 sr=0
  for p in $tree; do
    sp=$((sp + $(awk '/^Pss:/{print $2}' /proc/$p/smaps_rollup 2>/dev/null || echo 0)))
  done
  sr=$(awk '/^Rss:/{print $2}' /proc/$spid/smaps_rollup)
  local gp=$(awk '/^Pss:/{print $2}' /proc/$gpid/smaps_rollup) gr=$(awk '/^Rss:/{print $2}' /proc/$gpid/smaps_rollup)
  echo "$id sandbox-tree PSS=${sp}kB (runsc-sandbox RSS=${sr}kB, $(echo $tree | wc -w) procs)  gofer PSS=${gp}kB RSS=${gr}kB  usage=$($R usage $id 2>/dev/null | python3 -I -c 'import json,sys; d=json.load(sys.stdin); print(d["Total"]//1024, "kB")')"
}

bundle() { # id args...
  local id=$1; shift
  python3 -I mkbundle.py bundles/$id --rootfs images/golang --rw ws/proj:/workspace --ro g16bin:/opt/g16 --ro layers/claude:/opt/claude --cwd /workspace --env IS_SANDBOX=1 -- "$@"
}

case ${1:-} in
start)
  bundle st-true true
  echo "== runsc run (create sandbox + gofer + boot + run 'true' + exit), $PLATFORM"
  for i in $(seq 1 10); do s=$(date +%s%N); $R run --bundle bundles/st-true st-$i >/dev/null 2>&1; printf "%s " $(ms $s); $R delete -force st-$i >/dev/null 2>&1; done; echo ms
  echo "== runsc run --detach of 'sleep infinity' until exec works (a started agent sandbox)"
  bundle st-idle sleep infinity
  for i in $(seq 1 5); do s=$(date +%s%N); $R run --detach --bundle bundles/st-idle sd-$i >/dev/null 2>&1 </dev/null; $R exec sd-$i true; printf "%s " $(ms $s); done; echo ms
  echo "== runsc exec true into a running sandbox (warm)"
  for i in $(seq 1 10); do s=$(date +%s%N); $R exec sd-1 true; printf "%s " $(ms $s); done; echo ms
  echo "== runsc exec /opt/claude/claude --version (warm)"
  for i in $(seq 1 5); do s=$(date +%s%N); $R exec sd-1 /opt/claude/claude --version >/dev/null; printf "%s " $(ms $s); done; echo ms
  echo "== runsc do true"
  for i in $(seq 1 5); do s=$(date +%s%N); $PWD/bin/runsc --rootless --network=none --platform=$PLATFORM do true; printf "%s " $(ms $s); done; echo ms
  echo "== claude as root inside (IS_SANDBOX=1 vs unset), --dangerously-skip-permissions --version"
  $R exec sd-1 /opt/claude/claude --dangerously-skip-permissions -p hi 2>&1 | head -2
  $R exec sd-1 sh -c 'unset IS_SANDBOX; /opt/claude/claude --dangerously-skip-permissions -p hi' 2>&1 | head -2
  for i in $(seq 1 5); do $R delete -force sd-$i >/dev/null 2>&1; done
  ;;
mem)
  n=${N:-5}
  a0=$(awk '/MemAvailable/{print $2}' /proc/meminfo)
  bundle m-idle sleep infinity
  for i in $(seq 1 $n); do $R run --detach --bundle bundles/m-idle m-$i >/dev/null 2>&1 </dev/null; done
  sleep 3
  a1=$(awk '/MemAvailable/{print $2}' /proc/meminfo)
  echo "== $n idle sandboxes (sleep infinity): MemAvailable drop $(( (a0 - a1) / 1024 )) MB total, $(( (a0 - a1) / n / 1024 )) MB each"
  for i in 1 2; do pss m-$i; done
  echo "== one sandbox running bash + claude (interactive, no login) under script(1)"
  # script(1) gives claude a pty; its stdin is a pipe that stays open.
  bundle m-claude sh -c 'sleep 600 | script -qfc "/opt/claude/claude" /dev/null >/dev/null'
  b0=$(awk '/MemAvailable/{print $2}' /proc/meminfo)
  $R run --detach --bundle bundles/m-claude m-claude >/dev/null 2>&1 </dev/null
  sleep 8
  b1=$(awk '/MemAvailable/{print $2}' /proc/meminfo)
  echo "MemAvailable drop $(( (b0 - b1) / 1024 )) MB"
  pss m-claude
  $R exec m-claude ps -eo pid,rss,args 2>/dev/null | head
  for i in $(seq 1 $n); do $R delete -force m-$i >/dev/null 2>&1; done
  $R delete -force m-claude >/dev/null 2>&1
  ;;
survive-start)
  bundle surv sh -c 'while :; do date +%T >> /workspace/.alive; sleep 2; done'
  : > ws/proj/.alive
  setsid nohup $R run --detach --bundle bundles/surv surv >logs/surv.log 2>&1 </dev/null &
  sleep 1.5
  echo "started from ssh session; my cgroup: $(cat /proc/self/cgroup)"
  spid=$($R state surv | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["pid"])')
  echo "sandbox pid $spid cgroup: $(cat /proc/$spid/cgroup)"
  gpid=$(pgrep -f "runsc-gofer .* surv$" | head -1); echo "gofer pid $gpid cgroup: $(cat /proc/$gpid/cgroup)"
  echo "sandbox parent: $(ps -o ppid= -p $spid)"
  loginctl show-user "$(id -un)" -p Linger -p State -p Sessions 2>&1
  loginctl show-session $(loginctl show-user "$(id -un)" -p Sessions --value | awk '{print $1}') -p Type -p Remote -p Service -p Scope 2>&1
  busctl get-property org.freedesktop.login1 /org/freedesktop/login1 org.freedesktop.login1.Manager KillUserProcesses 2>&1
  date +%T
  ;;
survive-check)
  echo "now $(date +%T); last heartbeats: $(tail -3 ws/proj/.alive | tr '\n' ' ')"
  $R list 2>&1 | head
  $R delete -force surv >/dev/null 2>&1; echo "deleted"
  ;;
clean)
  for c in $($R list -quiet 2>/dev/null); do $R delete -force $c; done
  ;;
*) echo "usage: $0 start|mem|survive-start|survive-check|clean"; exit 2;;
esac
