#!/bin/sh
# ev.sh 'js expression': evaluate in the P18 debug window
curl -s -m 30 --unix-socket ${P18:-$HOME/.agentyard-spike/p18}/gui.sock -X POST --data-binary "$1" http://x/eval; echo
