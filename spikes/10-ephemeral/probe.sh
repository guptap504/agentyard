#!/usr/bin/env bash
# probe.sh NAME: what a VM sees: identity, mounts, socket target, egress, credential substitution, processes.
. "$(dirname "$0")/common.sh"
n=$1
x "$n" sh -c '
echo "hostname=$(hostname) AGENTYARD_AGENT=$AGENTYARD_AGENT branch=${SMOLVM_BRANCH_NAME:-} TASK=${TASK:-}"
echo "mounts: $(awk "\$3==\"virtiofs\"{printf \"%s \", \$2}" /proc/mounts)"
echo "workspace: $(ls /workspace | head -5 | tr "\n" " ") marker=$(cat /workspace/.p10-marker 2>/dev/null)"
curl -s -m 3 --unix-socket /run/agentyard.sock "http://x/from=$AGENTYARD_AGENT/host=$(hostname)/branch=${SMOLVM_BRANCH_NAME:-none}" >/dev/null 2>&1; echo "sock: sent (see socklog)"
echo "egress httpbin: $(curl -s -m 8 -o /dev/null -w %{http_code} https://httpbin.org/get) example.com: $(curl -s -m 5 -o /dev/null -w %{http_code} https://example.com || true)"
echo "cred placeholder=$(echo $FAKE_TOKEN | cut -c1-28) basic-auth as $AGENTYARD_AGENT: $(curl -s -m 8 -o /dev/null -w %{http_code} https://httpbin.org/basic-auth/p10/secret-$AGENTYARD_AGENT -H "Authorization: Basic $FAKE_TOKEN") (200 = host swapped in the secret of this VM)"
echo "procs: $(ps -eo pid,comm --no-headers | awk "{printf \"%s:%s \", \$1, \$2}")"
' 2>&1
