#!/bin/sh
# p15.sh: helpers for spike P15 (all state under ~/.agentyard-spike/p15).
#   ./p15.sh build              frontend + bindings + .app (wails3 from .bin)
#   ./p15.sh rex                start the throwaway Rex server and test sessions
#   ./p15.sh run [env…]         start the app on it (debug socket on)
#   ./p15.sh js '<expr>'        evaluate JS in the app window, print JSON
#   ./p15.sh keys <spec>…       post keys to the app only (tools/keys)
#   ./p15.sh shot <file.png>    screenshot the app's window only
#   ./p15.sh stop               stop the app and the Rex server
set -eu
cd "$(dirname "$0")"
P=$HOME/.agentyard-spike/p15
SOCK=unix://$P/rx.sock
R() { rex -S "$SOCK" --autostart=false "$@"; }
tool() { t=$1; shift; [ -x "$P/bin/$t" ] || { mkdir -p "$P/bin"; swiftc -O "tools/$t.swift" -o "$P/bin/$t"; }; "$P/bin/$t" "$@"; }
apppid() { cat "$P/app.pid"; }
case "${1:-}" in
build) PATH=$PWD/.bin:$PATH wails3 package ;;
rex)
  mkdir -p "$P"
  if ! R api call server.status >/dev/null 2>&1; then
    echo '-- p15: no config' > "$P/init.lua"
    nohup rex server run --listen "$SOCK" --state-dir "$P/state" --config "$P/init.lua" >> "$P/server.log" 2>&1 &
    echo $! > "$P/server.pid"; sleep 1
  fi
  [ -f "$P/big.txt" ] || python3 tools/bigfile.py > "$P/big.txt"
  R ls | grep -q sm-p15-bench && exit 0
  R new sm-p15-a --window shell >/dev/null
  R window new -s sm-p15-a logs --focus=false -- sh -c 'while :; do date; sleep 5; done' >/dev/null
  R new sm-p15-b --window shell >/dev/null
  R new sm-p15-bench --window sh >/dev/null
  R window new -s sm-p15-bench echo --focus=false -- sh -c 'stty raw -echo; exec cat' >/dev/null
  R window new -s sm-p15-bench w1 --focus=false -- sh -c 'seq 1 3000; exec sh' >/dev/null
  R window new -s sm-p15-bench w2 --focus=false -- sh -c 'ls -la /usr/bin | head -200; exec sh' >/dev/null
  R ls ;;
run)
  shift
  [ -f "$P/app.pid" ] && kill "$(cat "$P/app.pid")" 2>/dev/null || true
  env WAILSGUI_REX="${WAILSGUI_REX:-$SOCK}" WAILSGUI_DEBUG_SOCK="$P/debug.sock" WAILSGUI_REPORT="${WAILSGUI_REPORT:-$P/report.jsonl}" "$@" \
    bin/wailsgui.app/Contents/MacOS/wailsgui > "$P/app.log" 2>&1 &
  echo $! > "$P/app.pid"; sleep 2; echo "app pid $(apppid)" ;;
js) curl -s --unix-socket "$P/debug.sock" --data-binary "$2" http://x/eval ;;
keys) shift; tool activate "$(apppid)"; sleep 0.3; tool keys "$(apppid)" "$@" ;;
shot)
  id=$(tool winid "$(apppid)" | sort -t' ' -k4 -nr | head -1 | cut -d' ' -f1)
  screencapture -x -o -l "$id" "$2.full.png" && sips -Z 1600 "$2.full.png" --out "$2" >/dev/null && rm "$2.full.png"
  ls -la "$2" ;;
stop)
  [ -f "$P/app.pid" ] && kill "$(cat "$P/app.pid")" 2>/dev/null || true
  [ -f "$P/server.pid" ] && kill "$(cat "$P/server.pid")" 2>/dev/null || true
  pkill -f "rex server run --listen $SOCK" 2>/dev/null || true ;;
*) sed -n 2,10p "$0" ;;
esac
