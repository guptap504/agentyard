#!/bin/sh
# coldstart.sh <widget> [n]: ms from exec to the first terminal on screen.
cd "$(dirname "$0")/.."
P=$HOME/.agentyard-spike/p15
for i in $(seq 1 "${2:-5}"); do
  t0=$(python3 -c 'import time;print(int(time.time()*1000))')
  ./p15.sh run WAILSGUI_WIDGET="$1" >/dev/null 2>&1
  while :; do
    v=$(./p15.sh js 'window.__p15.firstPaintAt' 2>/dev/null)
    case "$v" in ''|null|*ERR*) sleep 0.05 ;; *) break ;; esac
  done
  echo "$1 cold start $((v - t0)) ms"
done
