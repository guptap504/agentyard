#!/usr/bin/env bash
# mkworker.sh NAME WORKSPACE [extra create flags...]: option (a), a cold instance from the template,
# with the flags PlanSpawn passes (internal/spec/plan.go), adapted for a worker:
#   own workspace at /workspace, own state dir, own socket, a fake credential bound to httpbin.org.
# START_FLAGS (e.g. --branchable) go to machine start. NO_START=1 skips the start.
. "$(dirname "$0")/common.sh"
name=$1 ws=$2; shift 2
state=$P10/state/$name; mkdir -p "$state"; chmod 700 "$state"
sock=$P10/agents/$name.sock
[ -S "$sock" ] || { echo "no listener on $sock (run socklog.py first)" >&2; exit 2; }
printf 'p10:secret-%s' "$name" | base64 | tr -d '\n' > "$P10/fake-token.$name"; chmod 600 "$P10/fake-token.$name"
smolvm machine create --name "$name" --from "$TEMPLATE" -u agent -w /workspace \
  -v "$ws:/workspace" -v "$state:/state" \
  -e CLAUDE_CONFIG_DIR=/state/claude -e USER=agent -e AGENTYARD_AGENT="$name" \
  --allow-host httpbin.org \
  --mount-socket "$sock:/run/agentyard.sock" \
  --secret-file "FAKE_TOKEN=$P10/fake-token.$name" --credential "fake=FAKE_TOKEN@httpbin.org" \
  --label agentyard.agent="$name" --label agentyard.p10=1 "$@" >/dev/null
[ "${NO_START:-}" = 1 ] || smolvm machine start --name "$name" ${START_FLAGS:-} >/dev/null
