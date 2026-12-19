#!/bin/sh
# launch.sh <tag> <vm> [KEY=VAL ...]: open Rex window <tag> in session sm-p4 running interactive Claude in <vm>
# with MCP config /opt/agentyard/mcp-<tag>.json (raw stdio logged to /state/mcp-<tag>.{in,out}.log)
set -eu
T="$1"; VM="$2"; shift 2
E=""; for kv in "$@"; do E="$E -e $kv"; done
rex run -s sm-p4 --label "$T" --focus=false --keep-open -- smolvm machine exec -it --name "$VM" $E -- \
  claude --model haiku --strict-mcp-config --mcp-config "/opt/agentyard/mcp-$T.json" \
  --allowedTools "mcp__agentyard__a2a_wait,mcp__agentyard__a2a_ping" --debug-file "/state/debug-$T.log"
