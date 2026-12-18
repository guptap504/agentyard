#!/bin/sh
# L1: the base every agent shares: Debian's tools, the agent user, Claude.
set -eux
export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -yqq --no-install-recommends ca-certificates curl git ripgrep openssh-client procps less jq util-linux >/dev/null
id agent >/dev/null 2>&1 || useradd -m -u 1000 -s /bin/bash agent
mkdir -p /state /workspace && chown agent:agent /state
su - agent -c 'curl -fsSL https://claude.ai/install.sh | bash -s -- 2.1.351'
ln -sf /home/agent/.local/bin/claude /usr/local/bin/claude
su - agent -c 'claude --version' | grep -F 2.1.351
git config --system --add safe.directory '*'
apt-get clean; rm -rf /var/lib/apt/lists/*
echo base > /etc/layer-l1
