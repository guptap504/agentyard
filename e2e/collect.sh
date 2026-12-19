#!/bin/sh
# collect.sh <run>: keep the evidence of a run in e2e/logs/<run>.
set -u
. "$(dirname "$0")/env.sh"
RUN=$1; OUT="$E2E_DIR/logs/$RUN"; mkdir -p "$OUT"
cp "$AGENTYARD_HOME/agentyardd.log" "$OUT/agentyardd.log" 2>/dev/null
"$SM" log --json > "$OUT/audit.jsonl" 2>/dev/null
"$SM" log > "$OUT/audit.txt" 2>/dev/null
"$SM" status > "$OUT/status.txt" 2>&1
"$SM" status --json > "$OUT/status.json" 2>/dev/null
"$SM" list > "$OUT/list.tsv" 2>&1
for P in frontend backend; do
  R capture -s "$P" -w agent > "$OUT/pane-$P.txt" 2>/dev/null
  git -C "$E2E_PROJECTS/$P" log --oneline --all --decorate -n 12 > "$OUT/git-$P.txt" 2>&1
  git -C "$E2E_PROJECTS/$P" diff base --stat >> "$OUT/git-$P.txt" 2>&1
  git -C "$E2E_PROJECTS/$P" diff base > "$OUT/diff-$P.patch" 2>&1
  for f in "$AGENTYARD_HOME"/state/$P/claude/projects/*/*.jsonl; do [ -f "$f" ] && cp "$f" "$OUT/transcript-$P-$(basename "$f")"; done
  smolvm machine egress-events --name "$P-agent" --json > "$OUT/egress-$P.json" 2>/dev/null
done
echo "collected $OUT"
