#!/bin/sh
# mcp-tee.sh <tag>: run the shim with raw MCP stdio captured to /state/mcp-<tag>.{in,out}.log
# (in = Claude -> shim, out = shim -> Claude). Shim log: /state/shim-<tag>.log
T="${1:-x}"
export AGENTYARD_SHIM_LOG="/state/shim-$T.log"
tee -a "/state/mcp-$T.in.log" | /opt/agentyard/shim | tee -a "/state/mcp-$T.out.log"
