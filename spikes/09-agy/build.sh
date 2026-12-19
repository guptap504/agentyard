#!/bin/sh
# build.sh: assemble guestbin/ (mounted read-only at /opt/agentyard in the VM; git-ignored build output):
#   fakegemini  scripted Gemini API stand-in (cmd/fakegemini, linux/arm64, static)
#   shim        the P4 stdio MCP shim (../04-mcp-bridge, built there by its build.sh)
#   *.sh        the guest scripts from guest/
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
mkdir -p "$HERE/guestbin"
(cd "$HERE" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -ldflags='-s -w' -o guestbin/fakegemini ./cmd/fakegemini)
SHIM="$HERE/../04-mcp-bridge/bin/shim-linux-arm64"
[ -x "$SHIM" ] || (cd "$HERE/../04-mcp-bridge" && ./build.sh)
cp "$SHIM" "$HERE/guestbin/shim"
cp "$HERE"/guest/*.sh "$HERE/guestbin/"
chmod 755 "$HERE"/guestbin/*
ls -la "$HERE/guestbin"
