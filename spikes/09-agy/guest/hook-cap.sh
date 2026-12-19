#!/bin/sh
# hook-cap.sh <event-label>: append one JSON line {t, label, argv, env subset, stdin} to /state/hooks.jsonl, print nothing.
# Spike stand-in for the agentyard hook relay (which would send an acked request over /run/agentyard.sock).
L="${1:-?}"; shift 2>/dev/null || true
IN=$(cat 2>/dev/null | head -c 20000)
jq -cn --arg t "$(date +%s.%N)" --arg l "$L" --arg a "$*" --arg in "$IN" \
  --arg envs "$(env | grep -E '^(AGY|ANTIGRAVITY|HOOK|GEMINI_[A-Z_]*EVENT|CLAUDE)' | grep -viE 'key|token|secret' | tr '\n' ';')" \
  '{t:$t,label:$l,argv:$a,env:$envs,stdin:(try ($in|fromjson) catch $in)}' >> /state/hooks.jsonl
printf "{}"; exit 0
