#!/bin/bash
# setup.sh: a throwaway home at $P18 with one unisolated project (demo), a
# stub for claude (locked, so setup can't link the real one there), its own
# Rex server, and the test tools. Then: relaunch.sh, and
# ev.sh '(__sm.show({kind:"agent",agent:"demo"}), 1)'.
set -e
P=${P18:-$HOME/.agentyard-spike/p18}; R=$(cd "$(dirname "$0")/../../.." && pwd); T=$R/spikes/18-wterm/tools
mkdir -p $P/rex $P/home/runtime/bin $P/proj/demo $P/bin $P/out $P/shots
cp $T/*.sh $T/p18.js $P/; cp $T/kt.py $P/bin/; chmod +x $P/*.sh $P/bin/kt.py
[ -f $P/big.txt ] || python3 $R/spikes/15-wails-gui/tools/bigfile.py > $P/big.txt
[ -x $P/keys ] || swiftc -O -o $P/keys $R/spikes/15-wails-gui/tools/keys.swift
echo fake-token-p18 > $P/faketoken; chmod 600 $P/faketoken
cat > $P/env.sh <<E
export P18=$P AGENTYARD_HOME=$P/home AGENTYARD_CLAUDE_TOKEN_FILE=$P/faketoken
export AGENTYARD_REX_SERVER=unix://$P/rex/rx.sock AGENTYARD_GUI_DEBUG_SOCK=$P/gui.sock P18_OUT=$P/out
export PATH=$P/bin:$R/bin:\$PATH
E
c=$P/home/runtime/bin/claude
if [ ! -f $c ] || ! grep -q p18-stub $c; then
  chflags nouchg $c 2>/dev/null || true; rm -f $c
  printf '#!/bin/sh\necho %s | %s/bin/agentyard guest hook SessionStart >/dev/null 2>&1\nexec /bin/zsh -f\n' \
    "'{\"session_id\":\"p18-stub\",\"hook_event_name\":\"SessionStart\",\"source\":\"startup\"}'" "$R" > $c
  chmod +x $c; chflags uchg $c
fi
printf 'version: 1\nprojects:\n  demo: { path: %s, isolation: none }\n' $P/proj/demo > $P/home/mesh.yaml
. $P/env.sh
if ! rex -S $AGENTYARD_REX_SERVER --autostart=false server status >/dev/null 2>&1; then
  echo '-- p18' > $P/rex/init.lua
  nohup rex server run --listen $AGENTYARD_REX_SERVER --state-dir $P/rex/state --config $P/rex/init.lua >> $P/rex/server.log 2>&1 &
  echo $! > $P/rex/server.pid; sleep 1
fi
agentyard spec demo | grep -q "$c" || { echo "the plan doesn't run the stub: stop"; exit 1; }
agentyard up demo >/dev/null 2>&1 || true   # blocked (start_dialog) is expected: the stub has no input box
echo ready
