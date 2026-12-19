#!/bin/sh
# mkagy.sh <name> <host-workspace> [extra smolvm machine create flags...]
# Instance for the agy spike: P5 agent-base + agy installed at first start (the host disk had no room for a
# second 1.1 GB pack; build-template.sh is the real path). Standard mounts:
#   workspace -> /workspace, ~/.agentyard-spike/state/<name> -> /state (HOME=/state/home, so agy's
#   ~/.gemini lives in host-visible agent state), guestbin -> /opt/agentyard (ro), socket -> /run/agentyard.sock
# Egress: storage.googleapis.com while installing; then the allowlist in $EGRESS (space-separated,
# default "p9-deny-all.invalid" = deny everything, log it). guestbin/ is built by build.sh if missing.
set -eu
[ $# -ge 2 ] || { sed -n '2,9p' "$0"; exit 2; }
NAME="$1"; WS="$(cd "$2" && pwd)"; shift 2
HERE="$(cd "$(dirname "$0")" && pwd)"
BASE="${BASE:-$HERE/../05-templates-state/out/agent-base.smolmachine}"
SPIKE="$HOME/.agentyard-spike"; STATE="$SPIKE/state/$NAME"; SOCK="$SPIKE/agents/$NAME.sock"
EGRESS="${EGRESS:-p9-deny-all.invalid}"
[ -x "$HERE/guestbin/shim" ] || "$HERE/build.sh" >/dev/null
mkdir -p "$STATE/home"; chmod 700 "$STATE"
[ -S "$SOCK" ] || { echo "no listener at $SOCK" >&2; exit 1; }
smolvm machine delete --name "$NAME" -f >/dev/null 2>&1 || true
smolvm machine create --name "$NAME" --from "$BASE" -u agent -w /workspace \
  -v "$WS:/workspace" -v "$STATE:/state" -v "$HERE/guestbin:/opt/agentyard:ro" -v "$HERE/template:/agentyard-build:ro" \
  -e HOME=/state/home -e USER=agent -e TERM=xterm-256color \
  --mount-socket "$SOCK:/run/agentyard.sock" \
  --allow-host storage.googleapis.com "$@"
smolvm machine start --name "$NAME"
smolvm machine exec --name "$NAME" -u root -- sh /agentyard-build/install-agy.sh
smolvm machine stop --name "$NAME"
set -- --remove-allow-host storage.googleapis.com
for h in $EGRESS; do set -- "$@" --allow-host "$h"; done
smolvm machine update --name "$NAME" "$@"
smolvm machine start --name "$NAME"
smolvm machine ls --json | jq -c --arg n "$NAME" '.[]|select(.name==$n)|{name,state,allowed_hosts,credentials}'
