#!/bin/sh
# status-probe.sh: run `agy login --status` with a fresh log file, print rc and the auth-related log lines.
LOG=/state/agy-status-$(date +%s%N).log
timeout 40 agy --log-file "$LOG" login --status; echo "rc=$?"
grep -iE "token|auth|unmarshal|refresh|expir|signed" "$LOG" | cut -c1-220 | tail -10
