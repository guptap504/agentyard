#!/usr/bin/env bash
# restore-worker.sh NAME CHECKPOINT: option (c), a worker from a checkpoint (machine create --from X.checkpoint),
# given its own workspace, state, socket and credential at create.
. "$(dirname "$0")/common.sh"
n=$1 ck=$2 W=$P10/ws
rm -rf "${W:?}/${n:?}"; cp -c -R "$P10/repo-small" "$W/$n"; echo "$n" > "$W/$n/.p10-marker"; mkdir -p "$P10/state/$n"
printf 'p10:secret-%s' "$n" | base64 | tr -d '\n' > "$P10/fake-token.$n"; chmod 600 "$P10/fake-token.$n"
b=$(free_mb); s=$(ms)
smolvm machine create --name "$n" --from "$ck" -v "$W/$n:/workspace" -v "$P10/state/$n:/state" -e AGENTYARD_AGENT="$n" \
  ${WITH_SOCKET:+--mount-socket "$P10/agents/$n.sock:/run/agentyard.sock"} --secret-file "FAKE_TOKEN=$P10/fake-token.$n" \
  --credential "fake=FAKE_TOKEN@httpbin.org" --label agentyard.p10=1 2>&1 | tail -1
c=$(ms); smolvm machine start --name "$n" 2>&1 | tail -1; st=$(ms); x "$n" true; e=$(ms)
echo "restore $n: create=$((c-s)) start=$((st-c)) exec=$((e-st)) total=$((e-s)) ms, df delta $((b-$(free_mb))) MB"
