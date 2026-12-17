#!/bin/sh
# human.sh <project> <text> [noenter]: type into the project's agent pane as a person
# would (keystrokes, then Enter).
set -eu
. "$(dirname "$0")/env.sh"
P=$1; T=$2
R send -s "$P" -w agent "$T"
[ "${3:-}" = noenter ] || { sleep 0.3; R send-key -s "$P" -w agent enter; }
echo "$(ts) human typed into $P$( [ "${3:-}" = noenter ] && echo ' (no Enter)'): $T"
