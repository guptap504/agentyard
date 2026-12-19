#!/bin/sh
# mkagent.sh <name> <host-workspace-dir> [extra smolvm machine create flags...]
# Create + start an agent instance from the P5 base template with the standard agentyard mounts:
#   workspace  -> /workspace            (rw)
#   state dir  ~/.agentyard-spike/state/<name> (0700) -> /state, CLAUDE_CONFIG_DIR=/state/claude
#   socket     ~/.agentyard-spike/agents/<name>.sock -> /run/agentyard.sock (must already be listening)
# Env knobs:
#   TEMPLATE=<path.smolmachine>   default: out/agent-base.smolmachine next to this script
#   WITH_CLAUDE_TOKEN=1           add --secret-file CLAUDE_CODE_OAUTH_TOKEN=~/.agentyard-spike/secrets/claude-access-token (access token only, projected from the host login; see 06-auth-egress)
#   WITH_CLAUDE_CRED=1            token stays on the host: --secret-file + --credential bind CLAUDE_CODE_OAUTH_TOKEN to api.anthropic.com;
#                                 the guest sees only a placeholder, the host re-reads the file on every request (06-auth-egress)
#   NO_SOCKET=1                   skip --mount-socket
#   RECREATE=1                    delete an existing instance of that name first (state dir is kept)
# Then: smolvm machine exec --name <name> -it -- claude
set -eu
[ $# -ge 2 ] || { sed -n '2,16p' "$0"; exit 2; }
NAME="$1"; WS="$(cd "$2" && pwd)"; shift 2
HERE="$(cd "$(dirname "$0")" && pwd)"
TEMPLATE="${TEMPLATE:-$HERE/out/agent-base.smolmachine}"
SPIKE="$HOME/.agentyard-spike"
STATE="$SPIKE/state/$NAME"
SOCK="$SPIKE/agents/$NAME.sock"

[ -f "$TEMPLATE" ] || { echo "template not found: $TEMPLATE (run build-template.sh)" >&2; exit 1; }
mkdir -p "$STATE/claude" "$SPIKE/agents"
chmod 700 "$SPIKE" "$SPIKE/state" "$STATE"

if smolvm machine status --name "$NAME" >/dev/null 2>&1; then
  if [ -n "${RECREATE:-}" ]; then smolvm machine delete --name "$NAME" -f >/dev/null
  else echo "machine $NAME exists; starting it (RECREATE=1 to rebuild from the template)" >&2
       smolvm machine start --name "$NAME"; exit 0; fi
fi

set -- --name "$NAME" --from "$TEMPLATE" \
  -u agent -w /workspace \
  -v "$WS:/workspace" \
  -v "$STATE:/state" \
  -e CLAUDE_CONFIG_DIR=/state/claude -e USER=agent \
  "$@"
if [ -z "${NO_SOCKET:-}" ]; then
  [ -S "$SOCK" ] || { echo "no listening socket at $SOCK (start your host listener first, or NO_SOCKET=1)" >&2; exit 1; }
  set -- "$@" --mount-socket "$SOCK:/run/agentyard.sock"
fi
# Secret is a keychain reference resolved at launch; the value never appears on the command line or in the pack.
[ -n "${WITH_CLAUDE_TOKEN:-}" ] && set -- "$@" --secret-file CLAUDE_CODE_OAUTH_TOKEN="$HOME/.agentyard-spike/secrets/claude-access-token"
[ -n "${WITH_CLAUDE_CRED:-}" ] && set -- "$@" --secret-file CLAUDE_CODE_OAUTH_TOKEN="$HOME/.agentyard-spike/secrets/claude-access-token" \
  --credential claude=CLAUDE_CODE_OAUTH_TOKEN@api.anthropic.com

smolvm machine create "$@"
smolvm machine start --name "$NAME"
