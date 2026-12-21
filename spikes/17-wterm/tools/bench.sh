#!/bin/sh
# bench.sh: throughput (5 MB cat, 3 runs) and key-to-screen (40 keys) in the shown terminal
P=${P17:-$HOME/.agentyard-spike/p17}
$P/ev2.sh '
const cat = [];
for (let r = 0; r < 3; r++) {
  p17.run("clear"); await p17.sleep(500);
  const t0 = performance.now(); p17.run("cat '$P'/big.txt; printf CAT%sDONE-%s\\\\n - " + r);
  await p17.waitText("CAT-DONE-" + r, 60000); await p17.raf();
  cat.push(Math.round(performance.now() - t0));
}
p17.run("clear; python3 -c \"import tty,os;tty.setraw(0);[os.write(1,os.read(0,1)) for _ in range(40)]\""); await p17.sleep(800);
const echo = []; const abc = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN";
for (const c of abc) {
  const before = p17.text(); const t0 = performance.now(); p17.send(c);
  while (p17.text() === before && performance.now() - t0 < 2000) await p17.raf();
  if (p17.kind() === "xterm") await p17.raf(); // xterm.js: in the buffer at parse, on screen a frame later
  echo.push(Math.round(performance.now() - t0)); await p17.sleep(30);
}
echo.sort((a,b)=>a-b);
return { kind: p17.kind(), cat_ms: cat, mb_s: cat.map(t => +(5.07/(t/1000)).toFixed(1)), echo_p50: echo[20], echo_p90: echo[36], echo_max: echo[39] }'
