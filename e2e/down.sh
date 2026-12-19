#!/bin/sh
# down.sh: stop the agents and the daemon, delete the e2e VMs, stop the throwaway
# Rex server. Keeps the logs, the fixtures and the home (rm -rf them by hand).
. "$(dirname "$0")/env.sh"
"$SM" down 2>&1
for vm in frontend-agent backend-agent; do smolvm machine delete --name "$vm" -f 2>/dev/null; done
[ -f "$E2E_REX_DIR/server.pid" ] && kill "$(cat "$E2E_REX_DIR/server.pid")" 2>/dev/null
pkill -f "rex server run --listen $AGENTYARD_REX_SERVER" 2>/dev/null
echo down
