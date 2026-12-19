#!/bin/sh
# P16 Q6: a Rex server inside a rootless gVisor sandbox, listening on a Unix
# socket in a host-mounted dir; the host rex CLI drives it.
# Rex 1.0.1 arm64 .deb extracted with dpkg-deb -x into layers/rex (no install).
set -eu
cd "$(dirname "$0")"
A=rex1; RUN=$PWD/run/$A
HUDS=${HUDS:-all}
R="$PWD/bin/runsc --rootless --network=none --host-uds=$HUDS --platform=${PLATFORM:-systrap}"
$R delete -force $A >/dev/null 2>&1 || true
rm -rf "$RUN"; mkdir -p "$RUN"
python3 -I mkbundle.py bundles/$A --rootfs images/golang \
  --rw ws/proj:/workspace --ro layers/rex/usr/bin:/opt/rex/bin --ro layers/claude:/opt/claude --ro layers/rex/usr/share/terminfo:/opt/rex/terminfo --rw "$RUN:/run/agentyard" \
  --cwd /workspace --env TERM=xterm-256color --env TERMINFO_DIRS=/opt/rex/terminfo:/usr/share/terminfo \
  -- /opt/rex/bin/rex server run --listen unix:///run/agentyard/rex.sock --socket-mode 0600 --log-format text
s=$(date +%s%N)
mkdir -p logs; $R run --detach --bundle bundles/$A $A >logs/rex-server.log 2>&1 </dev/null
H="$PWD/layers/rex/usr/bin/rex"
rx() { "$H" -S "unix://$RUN/rex.sock" --autostart=false "$@"; }
i=0; until rx server status >/dev/null 2>&1; do i=$((i+1)); [ $i -gt 100 ] && { echo "no server after 10 s"; ls -la "$RUN"; exit 1; }; sleep 0.1; done
echo "server answers $(( ($(date +%s%N) - s) / 1000000 )) ms after runsc run"
ls -la "$RUN"
rx server status | head -12
rx new p16 --window shell --json
sleep 1
B=$(rx block ls -s p16 --json | python3 -I -c 'import json,sys
d=json.load(sys.stdin); d=d.get("blocks",d) if isinstance(d,dict) else d
print(d[0].get("block_id") or d[0].get("id"))')
rx send -s p16 -b "$B" 'echo "[os=$(uname -sr) user=$(id -un) pwd=$PWD tty=$(tty) term=$TERM]"; cd /workspace && ls | head -3; stty size'
rx send-key -s p16 -b "$B" enter
sleep 1
echo "--- capture:"; rx capture -s p16 -b "$B" --trim | tail -8
echo "--- the same socket from inside the sandbox (who else can drive this server):"
$R exec $A /opt/rex/bin/rex -S unix:///run/agentyard/rex.sock --autostart=false server status 2>&1 | head -2
rx window new -s p16 vim --focus=false -- sh -c 'printf "\033[?1049h\033[2J\033[Halt-screen ok rows=%s\n" "$(tput lines)"; sleep 30' >/dev/null
sleep 1
B2=$(rx block ls -s p16 --json | python3 -I -c 'import json,sys
d=json.load(sys.stdin); d=d.get("blocks",d) if isinstance(d,dict) else d
print(d[-1].get("block_id") or d[-1].get("id"))')
echo "--- full-screen program capture:"; rx capture -s p16 -b "$B2" --trim | head -3
echo "--- app memory (runsc usage) with a Rex server and two blocks:"
$R usage $A | tr -d '\n '; echo
[ "${KEEP:-0}" = 1 ] || $R delete -force $A
