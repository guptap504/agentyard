// Run with: ev2.sh "p18.paint(); $(cat micro.js)" (in-page micro-benchmark; see README, Speed)
// micro-benchmarks, run in the app's page: the core alone, wterm's write path, painting
const words = "alpha beta gamma delta epsilon zeta eta theta iota kappa lambda mu".split(" ");
let seed = 15; const rnd = () => ((seed = (seed * 1103515245 + 12345) & 0x7fffffff) / 0x7fffffff);
const pick = () => words[Math.floor(rnd() * words.length)];
const lines = []; let size = 0, i = 0; const enc = new TextEncoder();
while (size < 5_000_000) {
  i++; const k = i % 6, n = String(i).padStart(7, "0"); let s;
  if (k === 0) s = n + " " + Array.from({length: 12}, pick).join(" ");
  else if (k === 1) s = `\x1b[3${i%8}m${n}\x1b[0m \x1b[1mbold\x1b[0m \x1b[4munder\x1b[0m ` + Array.from({length: 8}, pick).join(" ");
  else if (k === 2) s = `\x1b[38;2;${(i*7)%256};${(i*13)%256};${(i*29)%256}m${n} truecolour ████████\x1b[0m`;
  else if (k === 3) s = `│ ${n} ├──────┼──────┤ ╭─╮ ╰─╯ ┃`;
  else if (k === 4) s = `${n} 日本語のテキスト 中文 한국어 ✓ ✗ → ←`;
  else s = `${n} emoji 🙂 🚀 👍🏽 🇮🇳 done`;
  lines.push(s); size += enc.encode(s).length + 1;
}
const data = enc.encode(lines.join("\r\n") + "\r\n"); const MB = data.length / 1e6;
const chunks = (n) => { const out = []; for (let o = 0; o < data.length; o += n) out.push(data.subarray(o, o + n)); return out; };
const w = p18.pane().widget; const Core = w.core.constructor, WTerm = w.term.constructor;
const r = { MB: +MB.toFixed(2) };
// A: the core alone
{ const c = await Core.load({ scrollbackLines: 10000 }); c.init(134, 45); const cs = chunks(65536);
  const t0 = performance.now(); for (const b of cs) c.writeRaw(b); r.core_MBs = +(MB / ((performance.now() - t0) / 1000)).toFixed(1); c.dispose(); }
// B: WTerm.write, no painting (the page is covered or hidden: no frames)
const el = document.createElement("div"); el.style.cssText = "position:fixed;left:0;top:0;width:1072px;height:765px;visibility:hidden;--term-font-size:13px;--term-line-height:1.15";
document.body.appendChild(el);
const c2 = await Core.load({ scrollbackLines: 10000 }); const t2 = new WTerm(el, { core: c2, autoResize: false, cols: 134, rows: 45 }); await t2.init();
{ const cs = chunks(65536); const t0 = performance.now(); for (const b of cs) t2.write(b); r.wterm_write_MBs = +(MB / ((performance.now() - t0) / 1000)).toFixed(1); }
// C: write + a paint per 256 KB (the host's frame size)
{ const cs = chunks(262144); let paint = 0, write = 0;
  for (const b of cs) { let t = performance.now(); t2.write(b); write += performance.now() - t; t = performance.now(); t2._doRender(); paint += performance.now() - t; }
  r.with_paint_MBs = +(MB / ((write + paint) / 1000)).toFixed(1); r.paint_ms_per_frame = +(paint / cs.length).toFixed(2); r.write_ms_per_frame = +(write / cs.length).toFixed(2); r.frames = cs.length; }
t2.destroy(); c2.dispose(); el.remove();
return r;
