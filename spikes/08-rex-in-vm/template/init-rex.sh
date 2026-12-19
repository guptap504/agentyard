#!/bin/sh
# P8: layer a Linux Rex server onto the P5 agent template.
# Runs once, as root, on the build machine's first start (--init).
# The .deb is downloaded on the host by fetch-rex.sh and mounted read-only at /p8dl,
# so this build needs no egress at all. Toolchain only: never writes credentials.
set -eux
DEB=/p8dl/rex_1.0.1_arm64.deb
SHA=17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a   # from pkgs.superlogical.com/rex/apt stable Packages
echo "$SHA  $DEB" | sha256sum -c -
dpkg -i "$DEB"              # deps (libc6 >= 2.26, libpam0g, passwd) are already in debian:trixie-slim
rex version

# The server keeps its state (sessions, scrollback) here; a fixed path so it does not depend on
# /etc/machine-id (absent in smolvm guests) or XDG_RUNTIME_DIR (unset in exec).
install -d -o agent -g agent -m 0700 /home/agent/.local /home/agent/.local/state /home/agent/.local/state/rex
# Default shell for new blocks is the account's passwd shell (/bin/bash, login). Rex has no server-side
# default cwd: a block with no cwd, or a cwd that doesn't exist here (a Mac path from the host CLI),
# starts in $HOME. Send those to /workspace instead. Login shells read /etc/profile.d.
cat > /etc/profile.d/agentyard-workspace.sh <<'EOF'
# agentyard: Rex terminals that would start in $HOME start in the project instead.
if [ -n "${REX_BLOCK:-}" ] && [ "$PWD" = "$HOME" ] && [ -d /workspace ]; then cd /workspace; fi
EOF
echo "rex=$(rex version | head -1) $(rex version | sed -n 2p)" >> /etc/agentyard-template
cat /etc/agentyard-template
