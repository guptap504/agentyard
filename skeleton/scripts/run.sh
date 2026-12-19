#!/bin/sh
# run.sh <run-name> [broker flags]: collect the previous run, reset fixtures (env BASE=base|base-slow),
# start a fresh broker and fresh agents, ready for the human prompt.
set -eu
SK="$(cd "$(dirname "$0")/.." && pwd)"; RUN="$1"; shift
LAST="$HOME/.agentyard-spike/sk/last-run"; PREV=$(cat "$LAST" 2>/dev/null || echo none)
[ "$PREV" != none ] && "$SK/scripts/collect.sh" "$PREV" >/dev/null
[ -f "$HOME/.agentyard-spike/sk/broker.pid" ] && kill "$(cat "$HOME/.agentyard-spike/sk/broker.pid")" 2>/dev/null || true
pkill -f "$SK/bin/broker" 2>/dev/null || true
pkill -f "rex events -s sk-" 2>/dev/null || true
"$SK/scripts/down.sh"
"$SK/scripts/reset.sh" "$PREV"
echo "$RUN" > "$LAST"
sleep 1
"$SK/scripts/broker.sh" "$RUN" "$@"
"$SK/scripts/up.sh" backend frontend
sleep 8
"$SK/bin/broker" list
