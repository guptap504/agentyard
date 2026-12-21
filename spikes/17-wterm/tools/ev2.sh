#!/bin/sh
# ev2.sh 'async js body': loads p17.js if needed, runs the body in an async function, prints its JSON
P=${P17:-$HOME/.agentyard-spike/p17}
body=$(cat $P/p17.js)
js="(async () => { if (!window.p17) { $body }; const r = await (async () => { $1 })(); return JSON.stringify(r); })()"
curl -s -m 120 --unix-socket $P/gui.sock -X POST --data-binary "$js" http://x/eval; echo
