#!/bin/sh
# collect.sh <run>: save transcripts, shim logs, pane captures, git state and task records into logs/<run>/
SK="$(cd "$(dirname "$0")/.." && pwd)"; RUN="$1"; L="$SK/logs/$RUN"; mkdir -p "$L"
for A in frontend backend; do
  S="$HOME/.agentyard-spike/state/sk-$A-agent"
  for f in "$S"/claude/projects/-workspace/*.jsonl; do [ -f "$f" ] && cp "$f" "$L/transcript-$A-$(basename "$f")"; done
  [ -f "$S/shim.log" ] && cp "$S/shim.log" "$L/shim-$A.log"
  B=$(cat "$HOME/.agentyard-spike/sk/$A.block" 2>/dev/null) && rex capture -s "sk-$A" -b "$B" --trim > "$L/pane-$A.txt" 2>/dev/null
  ( cd "$SK/projects/$A" && { echo "## branches"; git branch -a -vv; echo "## log (all)"; git log --all --graph --oneline --decorate -20; echo "## status"; git status --short; echo "## diff base..HEAD --stat"; git diff --stat base HEAD; } ) > "$L/git-$A.txt" 2>&1
  ( cd "$SK/projects/$A" && git diff base HEAD ) > "$L/diff-$A.patch" 2>&1
done
"$SK/bin/broker" tasks > "$L/tasks-final.jsonl" 2>/dev/null
"$SK/bin/broker" list --json > "$L/list-final.jsonl" 2>/dev/null
smolvm machine egress-events --name sk-backend-agent --json > "$L/egress-backend.json" 2>/dev/null
smolvm machine egress-events --name sk-frontend-agent --json > "$L/egress-frontend.json" 2>/dev/null
echo "collected into $L: $(ls "$L" | tr '\n' ' ')"
