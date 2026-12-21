#!/bin/sh
# catprof.sh: one 5 MB cat, with the main thread's time split into writes, paints and the rest
P=${P18:-$HOME/.agentyard-spike/p18}
$P/ev2.sh '
const w = p18.pane().widget, t = w.term; const st = { writes: 0, writeMs: 0, paints: 0, paintMs: 0, firstByte: 0, lastByte: 0 };
const ow = t.write.bind(t); let t0 = 0;
t.write = (b) => { const s = performance.now(); if (!st.firstByte) st.firstByte = s - t0; ow(b); const e = performance.now(); st.writeMs += e - s; st.writes++; st.lastByte = e - t0; };
const of = t.constructor._flushRenders; t.constructor._flushRenders = () => { const s = performance.now(); of(); st.paintMs += performance.now() - s; st.paints++; };
p18.run("clear"); await p18.sleep(500); for (const k in st) st[k] = 0;
t0 = performance.now(); p18.run("cat '$P'/big.txt; printf CAT%sDONE\\\\n -"); await p18.waitText("CAT-DONE", 60000); const total = performance.now() - t0;
t.write = ow; t.constructor._flushRenders = of;
return { total: Math.round(total), MBs: +(5.0 / (total / 1000)).toFixed(1), ...Object.fromEntries(Object.entries(st).map(([k, v]) => [k, Math.round(v)])) }'
