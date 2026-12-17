#!/bin/sh
# --init for the hardening variant (runs once as root on first start)
set -eux
install -m 0755 /p8build/agent-login.sh /usr/local/bin/agent-login
grep -qx /usr/local/bin/agent-login /etc/shells || echo /usr/local/bin/agent-login >> /etc/shells
usermod -s /usr/local/bin/agent-login root
install -d -m 0700 /root/.local /root/.local/state /root/.local/state/rex
