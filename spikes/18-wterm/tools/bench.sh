#!/bin/sh
# bench.sh: throughput (5 MB cat, 3 runs) and key-to-screen (40 keys) in the shown terminal
P=${P18:-$HOME/.agentyard-spike/p18}
$P/ev2.sh '
const cat = [];
for (let r = 0; r < 3; r++) {
  p18.run("clear"); await p18.sleep(500);
  const t0 = performance.now(); p18.run("cat '$P'/big.txt; printf CAT%sDONE-%s\\\\n - " + r);
  await p18.waitText("CAT-DONE-" + r, 60000); await p18.raf();
  cat.push(Math.round(performance.now() - t0));
}
p18.run("clear; python3 -c \"import tty,os;tty.setraw(0);[os.write(1,os.read(0,1)) for _ in range(40)]\""); await p18.sleep(800);
const echo = []; const abc = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN";
for (const c of abc) {
  const before = p18.text(); const t0 = performance.now(); p18.send(c);
  while (p18.text() === before && performance.now() - t0 < 2000) await p18.raf();
  if (p18.kind() === "xterm") await p18.raf(); // xterm.js: in the buffer at parse, on screen a frame later
  echo.push(Math.round(performance.now() - t0)); await p18.sleep(30);
}
echo.sort((a,b)=>a-b);
return { kind: p18.kind(), cat_ms: cat, mb_s: cat.map(t => +(5.07/(t/1000)).toFixed(1)), echo_p50: echo[20], echo_p90: echo[36], echo_max: echo[39] }'
