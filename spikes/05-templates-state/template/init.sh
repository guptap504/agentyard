#!/bin/sh
# Runs once, as root, on the build machine's first start (Smolfile init).
# Installs toolchain only. Must never write credentials anywhere.
set -eux
GO_VERSION="${GO_VERSION:-1.27.5}"
CLAUDE_VERSION="${CLAUDE_VERSION:-}"   # empty = installer's latest
AGENT_UID=1000

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -yqq --no-install-recommends \
  ca-certificates curl git ripgrep openssh-client procps less jq util-linux >/dev/null

# Go from go.dev (Debian's is too old)
curl -fsSL "https://go.dev/dl/go${GO_VERSION}.linux-arm64.tar.gz" | tar -C /usr/local -xz
ln -sf /usr/local/go/bin/go /usr/local/bin/go
ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt

# Non-root agent user (Claude refuses --dangerously-skip-permissions as root without IS_SANDBOX=1)
id agent >/dev/null 2>&1 || useradd -m -u "$AGENT_UID" -s /bin/bash agent
mkdir -p /state /workspace
chown agent:agent /state

# Claude Code, native installer, as the agent user
su - agent -c "curl -fsSL https://claude.ai/install.sh | bash -s -- ${CLAUDE_VERSION}"
ln -sf /home/agent/.local/bin/claude /usr/local/bin/claude

# The mounted repo is owned by the host user; let git accept it for any guest user.
git config --system --add safe.directory '*'

{
  echo "built=$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "debian=$(cat /etc/debian_version)"
  echo "go=$(/usr/local/go/bin/go version)"
  echo "claude=$(su - agent -c 'claude --version')"
  echo "rg=$(rg --version | head -1)"
  echo "git=$(git --version)"
} > /etc/agentyard-template

# Strip anything the installer wrote to the default config dir; instances use CLAUDE_CONFIG_DIR=/state/claude.
rm -rf /home/agent/.claude /home/agent/.claude.json /root/.claude /root/.claude.json
apt-get clean
rm -rf /var/lib/apt/lists/* /tmp/* /home/agent/.cache /root/.cache /root/.config/go

cat /etc/agentyard-template
