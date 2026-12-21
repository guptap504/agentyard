#!/bin/bash
# relaunch.sh: rebuild the frontend and the debug app, start it on the P17 home
P=${P17:-$HOME/.agentyard-spike/p17}; . $P/env.sh
cd /Users/prashantgupta/Documents/Coding/probe/smolmesh/gui
[ -f $P/gui.pid ] && kill $(cat $P/gui.pid) 2>/dev/null; sleep 1
if [ "${1:-}" != "--no-build" ]; then
  (cd frontend && npm run -s build:dev >/dev/null 2>$P/fe.err) || { echo BUILD-FAIL; cat $P/fe.err | tail -20; exit 1; }
  go build -tags debug -o bin/agentyard-gui-debug . 2>&1 | grep -v 'ld: warning\|^#'
fi
rm -f $AGENTYARD_GUI_DEBUG_SOCK
nohup bin/agentyard-gui-debug > $P/gui.log 2>&1 &
echo $! > $P/gui.pid; sleep 5; echo launched $(cat $P/gui.pid)
