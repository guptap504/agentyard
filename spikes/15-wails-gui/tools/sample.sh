#!/bin/sh
# sample.sh <app pid> <out> <webkit pids…>: every 0.5 s, CPU % and RSS MB of
# the app and the WebKit processes it started, until the app exits.
app=$1; out=$2; shift 2
: > "$out"
while kill -0 "$app" 2>/dev/null; do
  ps -o pid=,%cpu=,rss= -p "$app,$(echo "$@" | tr ' ' ',')" 2>/dev/null |
    awk -v t="$(date +%s)" '{c+=$2; r+=$3} END {printf "%s %.1f %.0f\n", t, c, r/1024}' >> "$out"
  sleep 0.5
done
