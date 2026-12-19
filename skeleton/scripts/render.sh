#!/bin/sh
# render.sh <agent> <permission-mode>: from the HOST, before Claude starts, write the agent's Claude config
# into its state dir (~/.agentyard-spike/state/sk-<agent>-agent/claude):
#   settings.json  the 21 agentyard hooks (P3 samples) + an explicit permission mode
#   .claude.json   onboarding done, /workspace trusted, the agentyard MCP server (user scope)
# The credentials placeholder is written by up.sh after machine create (placeholders are minted at create).
set -eu
A="$1"; MODE="$2"
SK="$(cd "$(dirname "$0")/.." && pwd)"
S="$HOME/.agentyard-spike/state/sk-$A-agent/claude"
mkdir -p "$S"; chmod 700 "$(dirname "$S")"
jq -n --slurpfile h "$SK/../spikes/03-hooks-over-socket/samples/claude-hooks.settings.json" --arg m "$MODE" '
  {hooks: $h[0].hooks, permissions: {defaultMode: $m, disableAutoMode: "disable"}, disableAutoMode: "disable", skipDangerousModePermissionPrompt: true}' > "$S/settings.json"
jq -n '{hasCompletedOnboarding: true, lastOnboardingVersion: "2.1.351", theme: "dark",
        bypassPermissionsModeAccepted: true,
        projects: {"/workspace": {hasTrustDialogAccepted: true}},
        mcpServers: {agentyard: {type: "stdio", command: "/opt/agentyard/shim", args: [], env: {AGENTYARD_SHIM_LOG: "/state/shim.log"}}}}' > "$S/.claude.json"
chmod 600 "$S/settings.json" "$S/.claude.json"
echo "rendered $A: $(jq '.hooks|length' "$S/settings.json") hooks, defaultMode=$MODE, mcp=agentyard"
