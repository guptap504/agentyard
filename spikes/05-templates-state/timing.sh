#!/bin/sh
# Spawn timings for P5. Needs the dummy listener on ~/.agentyard-spike/agents/$NAME.sock.
# Usage: timing.sh [name] [runs]
set -eu
HERE="$(cd "$(dirname "$0")" && pwd)"
NAME="${1:-sm-p5-a}"; RUNS="${2:-3}"
WS="$HERE/../_fixtures/backend"
now() { python3 -c 'import time; print(int(time.time()*1000))'; }
ms() { echo $(( $2 - $1 )); }
for i in $(seq "$RUNS"); do
  smolvm machine delete --name "$NAME" -f >/dev/null 2>&1 || true
  a=$(now); "$HERE/mkagent.sh" "$NAME" "$WS" >/dev/null; b=$(now)
  v=$(smolvm machine exec --name "$NAME" -- claude --version); c=$(now)
  echo "cold[$i]: create+start=$(ms $a $b)ms exec(claude --version)=$(ms $b $c)ms total=$(ms $a $c)ms  ($v)"
done
for i in $(seq "$RUNS"); do
  smolvm machine stop --name "$NAME" >/dev/null
  a=$(now); smolvm machine start --name "$NAME" >/dev/null; b=$(now)
  smolvm machine exec --name "$NAME" -- claude --version >/dev/null; c=$(now)
  echo "warm[$i]: start=$(ms $a $b)ms exec=$(ms $b $c)ms total=$(ms $a $c)ms"
done
for i in $(seq "$RUNS"); do
  a=$(now); smolvm machine exec --name "$NAME" -- true; b=$(now)
  smolvm machine exec --name "$NAME" -- claude --version >/dev/null; c=$(now)
  echo "exec[$i]: true=$(ms $a $b)ms claude--version=$(ms $b $c)ms"
done
