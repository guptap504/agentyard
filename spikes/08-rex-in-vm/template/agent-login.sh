#!/bin/sh
# P8 hardening variant: the Rex server runs as root, and this is root's login shell, so every
# terminal the server starts (new tabs, splits, commands, restored blocks) runs as `agent`.
# `agent` cannot open /root, so nothing in a tab can reach the Rex server or the clients attached to it.
# A terminal that would start in the server's home (no cwd, or a Mac path from the host) starts in /workspace.
case "$PWD" in ""|/|/root|/root/*) cd /workspace 2>/dev/null || cd /home/agent ;; esac
# REX_AUTOSTART=0: a `rex` command in a tab must not start a private server for agent.
exec setpriv --reuid=agent --regid=agent --init-groups \
  env HOME=/home/agent USER=agent LOGNAME=agent SHELL=/bin/bash REX_AUTOSTART=0 /bin/bash -l "$@"
