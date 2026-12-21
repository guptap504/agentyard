#!/bin/sh
# ev2.sh 'async js body': loads p18.js if needed, runs the body in an async function, prints its JSON
P=${P18:-$HOME/.agentyard-spike/p18}
body=$(cat $P/p18.js)
js="(async () => { if (!window.p18) { $body }; const r = await (async () => { $1 })(); return JSON.stringify(r); })()"
curl -s -m 120 --unix-socket $P/gui.sock -X POST --data-binary "$js" http://x/eval; echo
