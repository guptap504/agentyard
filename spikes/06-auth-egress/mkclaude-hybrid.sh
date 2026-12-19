#!/bin/sh
# mkclaude-hybrid.sh <name> <host-workspace-dir> [extra create flags...]
# Recommended Claude projection from P6: the guest's $CLAUDE_CONFIG_DIR/.credentials.json holds the smolvm
# PLACEHOLDER as its accessToken (plus the non-secret subscription fields, no refreshToken, far-future expiresAt).
# The real access token stays in a host file, bound with --credential to api.anthropic.com and re-read by smolvm on
# every request, so the host can rotate it while the agent runs. Claude sees a normal claude.ai login ("Claude Max").
# Egress: api.anthropic.com only. Uses ../05-templates-state/mkagent.sh (pass NO_SOCKET=1 etc. through the env).
set -eu
[ $# -ge 2 ] || { sed -n '2,8p' "$0"; exit 2; }
NAME="$1"; WS="$2"; shift 2
HERE="$(cd "$(dirname "$0")" && pwd)"
TOK="${TOKEN_FILE:-$HOME/.agentyard-spike/secrets/claude-access-token}"
STATE="$HOME/.agentyard-spike/state/$NAME/claude"
"$HERE/../05-templates-state/mkagent.sh" "$NAME" "$WS" \
  --allow-host api.anthropic.com \
  --secret-file AGENTYARD_CLAUDE_TOKEN="$TOK" --credential claude=AGENTYARD_CLAUDE_TOKEN@api.anthropic.com \
  -e CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1 -e ENABLE_CLAUDEAI_MCP_SERVERS=false "$@"
# The placeholder is not a secret: it is minted at create and stable for the machine's lifetime.
umask 077
PH="$(mktemp "${TMPDIR:-/tmp}/ph.XXXXXX")"
smolvm machine exec --name "$NAME" -- sh -c 'printf %s "$AGENTYARD_CLAUDE_TOKEN"' > "$PH"
# expiresAt one year out: with no refreshToken Claude never tries to refresh, and it never sees a real expiry.
TOKEN_FILE="$PH" "$HERE/project-claude-cred.sh" "$STATE/.credentials.json" $(( ($(date +%s) + 31536000) * 1000 ))
rm -f "$PH"
