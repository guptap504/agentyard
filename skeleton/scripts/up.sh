#!/bin/sh
# up.sh <agent>...: create the agent VM from the P5 template (hybrid credential from P6, egress
# api.anthropic.com only, socket, mounts), then its Rex session with an `agent` window running Claude.
# The broker must already be listening (its socket is bridged at create).
# Env: PERM (permission mode, default bypassPermissions), MODEL (default haiku)
set -eu
SK="$(cd "$(dirname "$0")/.." && pwd)"
TEMPLATE="$SK/../spikes/05-templates-state/out/agent-base.smolmachine"
SPIKE="$HOME/.agentyard-spike"; TOK="$SPIKE/secrets/claude-access-token"
PERM="${PERM:-bypassPermissions}"; MODEL="${MODEL:-haiku}"
for A in "$@"; do
  VM="sk-$A-agent"; SESSION="sk-$A"; SOCK="$SPIKE/agents/$SESSION.sock"; STATE="$SPIKE/state/$VM"
  [ -S "$SOCK" ] || { echo "broker not listening on $SOCK" >&2; exit 1; }
  "$SK/scripts/render.sh" "$A" "$PERM"
  set -- --name "$VM" --from "$TEMPLATE" -u agent -w /workspace \
    -v "$SK/projects/$A:/workspace" -v "$STATE:/state" -v "$SK/guest:/opt/agentyard:ro" \
    -e CLAUDE_CONFIG_DIR=/state/claude -e USER=agent -e AGENTYARD_AGENT="$A" \
    -e CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1 -e ENABLE_CLAUDEAI_MCP_SERVERS=false \
    -e GOTOOLCHAIN=local -e GOPROXY=off \
    -e GIT_AUTHOR_NAME="$A-agent" -e GIT_AUTHOR_EMAIL="$A-agent@agentyard.invalid" \
    -e GIT_COMMITTER_NAME="$A-agent" -e GIT_COMMITTER_EMAIL="$A-agent@agentyard.invalid" \
    --allow-host api.anthropic.com \
    --mount-socket "$SOCK:/run/agentyard.sock" \
    --secret-file AGENTYARD_CLAUDE_TOKEN="$TOK" --credential claude=AGENTYARD_CLAUDE_TOKEN@api.anthropic.com \
    --label agentyard.agent="$A"
  [ "$A" = frontend ] && set -- "$@" -v "$SK/projects/backend:/peers/backend:ro"
  smolvm machine create "$@" >/dev/null
  smolvm machine start --name "$VM" >/dev/null
  # P6 hybrid: the placeholder (not a secret) becomes accessToken in .credentials.json; the token stays on the host
  ( umask 077; PH="$(mktemp "${TMPDIR:-/tmp}/ph.XXXXXX")"
    smolvm machine exec --name "$VM" -- sh -c 'printf %s "$AGENTYARD_CLAUDE_TOKEN"' > "$PH"
    TOKEN_FILE="$PH" "$SK/../spikes/06-auth-egress/project-claude-cred.sh" "$STATE/claude/.credentials.json" \
      $(( ($(date +%s) + 31536000) * 1000 )) 2>/dev/null; rm -f "$PH" )
  J=$(rex new "$SESSION" --window agent --keep-open --json -- smolvm machine exec -it -e COLORTERM=truecolor -e TZ=Asia/Kolkata \
        --name "$VM" -- claude --model "$MODEL" --permission-mode "$PERM")
  echo "$J" > "$SPIKE/sk/$A.rexnew.json"
  B=$(rex block ls -s "$SESSION" --json 2>/dev/null | jq -r '(.blocks // .)[0].block_id // empty')
  [ -n "$B" ] || B=$(echo "$J" | jq -r '.. | .block_id? // empty' | head -1)
  echo "$B" > "$SPIKE/sk/$A.block"
  rex block call -s "$SESSION" -b "$B" resize '{"columns":120,"rows":40}' >/dev/null 2>&1 || true
  echo "up $A: vm=$VM session=$SESSION block=$B"
done
