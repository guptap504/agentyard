#!/bin/sh
# idle.sh: with 8 windows open in the app, switching time between them and the app's idle CPU over 20 s
P=${P18:-$HOME/.agentyard-spike/p18}
$P/ev2.sh '
let wins = __sm.getState().windows.demo;
while (wins.length < 8) { await __sm.newShell("demo"); await p18.sleep(600); wins = __sm.getState().windows.demo; }
// every window once, so each has a live pane
for (const w of wins) { __sm.selectWindow("demo", w.id); await p18.sleep(700); }
const sw = [];
for (let r = 0; r < 3; r++) for (const w of wins) {
  const t0 = performance.now(); __sm.selectWindow("demo", w.id);
  while (__smHost().shown?.window !== w.id && performance.now() - t0 < 3000) await p18.raf();
  await p18.raf(); sw.push(Math.round(performance.now() - t0));
}
sw.sort((a,b)=>a-b);
__sm.selectWindow("demo", wins[0].id);
return { kind: p18.kind(), panes: __smTerms().length, switch_p50: sw[Math.floor(sw.length/2)], switch_max: sw[sw.length-1] }'
# the app's WebKit helpers start a second or so after it: the same minute
gp=$(cat $P/gui.pid); start=$(ps -o lstart= -p $gp | cut -c1-16)
pids="$gp,$(ps -ax -o pid=,lstart=,command= | grep -E 'WebKit\.(WebContent|GPU|Networking)' | grep -v grep | grep -F "$start" | awk '{print $1}' | paste -sd, -)"
cpu() { ps -o time= -p $pids | awk -F'[:.]' '{ if (NF==3) s+=$1*60+$2+$3/100; else s+=$1*3600+$2*60+$3+$4/100 } END { printf "%.2f", s }'; }
sleep 3; a=$(cpu); sleep 20; b=$(cpu)
echo "idle CPU over 20 s (app + its WebKit processes: $pids): $(echo "$a $b" | awk '{printf "%.1f%%", ($2-$1)/20*100}')"
