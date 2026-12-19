#!/bin/sh
# broker.sh <run> [broker flags]: start the broker in the background (caffeinated), log to logs/<run>/broker.out
SK="$(cd "$(dirname "$0")/.." && pwd)"; RUN="$1"; shift
mkdir -p "$SK/logs/$RUN"
nohup caffeinate -i "$SK/bin/broker" -run "$RUN" "$@" >> "$SK/logs/$RUN/broker.out" 2>&1 &
echo $! > "$HOME/.agentyard-spike/sk/broker.pid"
sleep 0.5; tail -3 "$SK/logs/$RUN/broker.out"
