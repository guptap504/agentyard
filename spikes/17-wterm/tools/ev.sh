#!/bin/sh
# ev.sh 'js expression': evaluate in the P17 debug window
curl -s -m 30 --unix-socket ${P17:-$HOME/.agentyard-spike/p17}/gui.sock -X POST --data-binary "$1" http://x/eval; echo
