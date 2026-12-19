#!/bin/sh
# stdio MCP transport into the VM: what Claude-in-the-VM's MCP server would see, minus Claude.
# Usage: vm-shim.sh [vm-name] [extra exec args...]
VM=${1:-sm-p4-a}; [ $# -gt 0 ] && shift
exec smolvm machine exec -i --name "$VM" -e AGENTYARD_SHIM_LOG=/tmp/shim.log "$@" -- "${SHIM:-/opt/agentyard/shim}"
