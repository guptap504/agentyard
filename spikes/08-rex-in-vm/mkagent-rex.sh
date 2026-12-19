#!/bin/sh
# mkagent-rex.sh <name> <host-workspace-dir> [extra smolvm machine create flags...]
# Create + start an instance of out/agent-rex.smolmachine whose workload is a Rex server.
# Its socket is exposed to the host at ~/.agentyard-spike/p8/sock/<name>.sock (drive it with ./rx <name> …).
#   default        the server runs as `agent` (tabs are agent; anything in a tab can also drive the server)
#   ROOT_SERVER=1  the server runs as guest root and root's login shell drops to `agent`, so tabs are
#                  agent but cannot reach the server socket (recommended; see README "hardened variant")
# Egress: none unless you pass --allow-host … (this pack is closed by default, see README).
# RECREATE=1 deletes an existing instance first.
set -eu
[ $# -ge 2 ] || { sed -n '2,10p' "$0"; exit 2; }
NAME="$1"; WS="$(cd "$2" && pwd)"; shift 2
HERE="$(cd "$(dirname "$0")" && pwd)"
TEMPLATE="${TEMPLATE:-$HERE/out/agent-rex.smolmachine}"
SOCKDIR="$HOME/.agentyard-spike/p8/sock"
mkdir -p "$SOCKDIR"; chmod 700 "$SOCKDIR"
if smolvm machine status --name "$NAME" >/dev/null 2>&1; then
  if [ -n "${RECREATE:-}" ]; then smolvm machine delete --name "$NAME" -f >/dev/null
  else smolvm machine start --name "$NAME"; exit 0; fi
fi
if [ -n "${ROOT_SERVER:-}" ]; then
  # Rex's default socket for root when /run/user is absent. /root is 0700, so agent can't reach it.
  set -- -u root -v "$HERE/template:/p8build:ro" --init 'sh /p8build/init-rootsrv.sh' \
    --expose-socket "/root/.local/state/rex/run/server.sock:$SOCKDIR/$NAME.sock" -e REX_BROWSER=off "$@"
else
  set -- -u agent --expose-socket "/home/agent/.local/state/rex/run/server.sock:$SOCKDIR/$NAME.sock" "$@"
fi
smolvm machine create --name "$NAME" --from "$TEMPLATE" \
  -w /workspace -v "$WS:/workspace" -e USER=agent \
  "$@" \
  -- rex server run --log-format text
smolvm machine start --name "$NAME"
i=0; until rex -S "unix://$SOCKDIR/$NAME.sock" --autostart=false server status >/dev/null 2>&1; do
  i=$((i+1)); [ $i -lt 100 ] || { echo "rex server in $NAME not up" >&2; exit 1; }; sleep 0.05; done
echo "rex server up in $NAME: unix://$SOCKDIR/$NAME.sock"
