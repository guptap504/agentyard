#!/bin/sh
# down.sh: stop the agents (Rex sessions, VMs). The broker is stopped separately (kill its pid).
for A in frontend backend; do
  rex kill "sk-$A" >/dev/null 2>&1 || rex session close "sk-$A" >/dev/null 2>&1 || true
  smolvm machine stop --name "sk-$A-agent" >/dev/null 2>&1 || true
  smolvm machine delete --name "sk-$A-agent" -f >/dev/null 2>&1 || true
done
smolvm machine ls 2>&1 | grep sk- || echo "no sk- machines"; rex ls | grep sk- || echo "no sk- sessions"
