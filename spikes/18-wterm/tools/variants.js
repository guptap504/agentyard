// Run with: ev2.sh "p18.paint(); $(cat variants.js)" (in-page micro-benchmark; see README, Speed)
const mk = (ascii) => { const s = []; for (let i = 0; i < 60000; i++) s.push(ascii ? `\x1b[3${i%8}m${String(i).padStart(7,"0")}\x1b[0m alpha beta gamma delta epsilon ${"x".repeat(i % 40)}` : `\x1b[3${i%8}m${String(i).padStart(7,"0")}\x1b[0m alpha beta gamma 日本語 🙂 ████ ${"x".repeat(i % 40)}`); return new TextEncoder().encode(s.join("\r\n") + "\r\n"); };
const w = p18.pane().widget; const Core = w.core.constructor, WTerm = w.term.constructor;
const run = async (name, data, { font, renderer = "dom" } = {}) => {
  const el = document.createElement("div"); el.className = "term-pane";
  el.style.cssText = `position:fixed;left:0;top:0;width:1072px;height:765px;visibility:hidden;--term-font-size:13px;--term-line-height:1.15;--term-font-family:${font ?? "inherit"}`;
  if (!font) el.style.setProperty("--term-font-family", w.el.style.getPropertyValue("--term-font-family"));
  document.body.appendChild(el);
  const c = await Core.load({ scrollbackLines: 10000 }); const t = new WTerm(el, { core: c, autoResize: false, cols: 134, rows: 45, renderer }); await t.init();
  let write = 0, paint = 0, n = 0;
  for (let o = 0; o < data.length; o += 262144) { let s = performance.now(); t.write(data.subarray(o, o + 262144)); write += performance.now() - s; s = performance.now(); t._doRender(); void el.offsetHeight; paint += performance.now() - s; n++; }
  t.destroy(); c.dispose(); el.remove();
  return [name, { paint_ms: +(paint / n).toFixed(2), write_ms: +(write / n).toFixed(2), MBs: +((data.length / 1e6) / ((write + paint) / 1000)).toFixed(1) }];
};
const mixed = mk(false), ascii = mk(true);
return Object.fromEntries([
  await run("mixed, app font list", mixed),
  await run("ascii, app font list", ascii),
  await run("mixed, Menlo only", mixed, { font: "Menlo" }),
  await run("ascii, Menlo only", ascii, { font: "Menlo" }),
  await run("mixed, webgl", mixed, { renderer: "webgl" }),
  await run("ascii, webgl", ascii, { renderer: "webgl" }),
]);
