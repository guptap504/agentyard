#!/bin/sh
# render-settings.sh <agent-name>: from the HOST, before Claude starts, write
#  - the agentyard hooks into the agent's Claude user settings
#    ($STATE/claude/settings.json; non-hook keys kept, "hooks" replaced wholesale)
#  - if absent, a minimal $STATE/claude/.claude.json that skips the first-run
#    theme / security-notes / trust-folder screens (P3 part 2: they fire no
#    hook at all, and the trust dialog defaults to "No, exit").
# Never run while that agent's Claude is running (host<->guest locks aren't shared).
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
STATE="$HOME/.agentyard-spike/state/$1"
S="$STATE/claude"
mkdir -p "$S"; chmod 700 "$STATE"
f="$S/settings.json"
[ -f "$f" ] || echo '{}' > "$f"
jq --slurpfile h "$HERE/samples/claude-hooks.settings.json" '.hooks = $h[0].hooks' "$f" > "$f.tmp"
mv "$f.tmp" "$f"
echo "rendered $(jq '.hooks|length' "$f") hook events into $f"
if [ ! -f "$S/.claude.json" ]; then
  (umask 077; echo '{"hasCompletedOnboarding":true,"theme":"dark","projects":{"/workspace":{"hasTrustDialogAccepted":true}}}' > "$S/.claude.json")
  echo "seeded $S/.claude.json (onboarding done, /workspace trusted)"
fi
