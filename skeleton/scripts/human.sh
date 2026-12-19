#!/bin/sh
# human.sh <agent> <text> [noenter]: type into an agent's pane the way a person would (keystrokes, then Enter)
A="$1"; T="$2"; B=$(cat "$HOME/.agentyard-spike/sk/$A.block")
rex send -s "sk-$A" -b "$B" "$T"
[ "${3:-}" = noenter ] || { sleep 0.3; rex send-key -s "sk-$A" -b "$B" enter; }
echo "$(date +%H:%M:%S.%3N 2>/dev/null || date +%H:%M:%S) human typed into $A$( [ "${3:-}" = noenter ] && echo ' (no Enter)'): $T"
