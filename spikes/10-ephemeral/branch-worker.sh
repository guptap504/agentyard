#!/usr/bin/env bash
# branch-worker.sh NAME [GOLDEN]: a task worker branched from the golden, then given its own workspace and
# state with `machine mount add`, its own credential secret and identity env with branch flags.
. "$(dirname "$0")/common.sh"
n=$1 G=${2:-sm-p10-g} W=$P10/ws
rm -rf "${W:?}/${n:?}"; cp -c -R "$P10/repo-small" "$W/$n"; echo "$n" > "$W/$n/.p10-marker"; mkdir -p "$P10/state/$n"; chmod 700 "$P10/state/$n"
printf 'p10:secret-%s' "$n" | base64 | tr -d '\n' > "$P10/fake-token.$n"; chmod 600 "$P10/fake-token.$n"
openssl rand -hex 16 > "$P10/id-token.$n"; chmod 600 "$P10/id-token.$n"
s=$(ms)
smolvm machine branch --from "$G" --name "$n" -e AGENTYARD_AGENT="$n" -e TASK="${n#sm-p10-}" \
  --secret-file "FAKE_TOKEN=$P10/fake-token.$n" --secret-file "AGENTYARD_ID_TOKEN=$P10/id-token.$n" \
  --label agentyard.role=worker --label agentyard.task="${n#sm-p10-}" >/dev/null 2>&1
b=$(ms)
smolvm machine mount add --name "$n" -v "$W/$n:/workspace" >/dev/null
smolvm machine mount add --name "$n" -v "$P10/state/$n:/state" >/dev/null
m=$(ms); x "$n" true; e=$(ms)
echo "$n: branch=$((b-s)) mounts=$((m-b)) exec=$((e-m)) total=$((e-s)) ms"
