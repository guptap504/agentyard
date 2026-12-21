#!/bin/sh
# latency.sh: 40 keys echoed by a raw-mode program: ms from sending each to the core having it (parsed) and to the paint that shows it (painted)
P=${P18:-$HOME/.agentyard-spike/p18}
$P/ev2.sh '
const t = p18.pane().widget.term; let painted = 0; const of = t._finishRender; t._finishRender = function () { of.call(this); painted = performance.now(); };
p18.run("clear; python3 -c \"import tty,os;tty.setraw(0);[os.write(1,os.read(0,1)) for _ in range(40)]\""); await p18.sleep(800);
const parsed = [], shown = [], abc = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMN";
for (const c of abc) {
  const before = p18.text(); const t0 = performance.now(); p18.send(c);
  while (p18.text() === before && performance.now() - t0 < 2000) await new Promise((r) => { const m = new MessageChannel(); m.port1.onmessage = r; m.port2.postMessage(0); });
  const t1 = performance.now(); parsed.push(t1 - t0);
  while (painted < t1 && performance.now() - t0 < 2000) await new Promise((r) => { const m = new MessageChannel(); m.port1.onmessage = r; m.port2.postMessage(0); });
  shown.push(painted - t0); await p18.sleep(40);
}
t._finishRender = of;
const q = (a) => { a.sort((x, y) => x - y); return { p50: +a[20].toFixed(1), p90: +a[36].toFixed(1), max: +a[39].toFixed(1) }; };
return { parsed: q(parsed), painted: q(shown), vis: document.visibilityState }'
