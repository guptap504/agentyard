// Run with: ev2.sh "p18.paint(); $(cat phases.js)" (in-page micro-benchmark; see README, Speed)
const data = (() => { const s = []; for (let i = 0; i < 60000; i++) s.push(`\x1b[3${i%8}m${String(i).padStart(7,"0")}\x1b[0m alpha beta gamma 日本語 🙂 ████ ${"x".repeat(i % 40)}`); return new TextEncoder().encode(s.join("\r\n") + "\r\n"); })();
const MB = data.length / 1e6;
const w = p18.pane().widget; const Core = w.core.constructor, WTerm = w.term.constructor;
const el = document.createElement("div"); el.style.cssText = "position:fixed;left:0;top:0;width:1072px;height:765px;visibility:hidden;--term-font-size:13px;--term-line-height:1.15";
document.body.appendChild(el);
const c = await Core.load({ scrollbackLines: 10000 }); const t = new WTerm(el, { core: c, autoResize: false, cols: 134, rows: 45 }); await t.init();
const ph = { read: 0, render: 0, measure: 0, scroll: 0, finish: 0, write: 0 }; let frames = 0;
const R = t.renderer; const inner = {}; const wrap = (obj, name) => { const f = obj[name].bind(obj); obj[name] = (...a) => { const s = performance.now(); try { return f(...a); } finally { inner[name] = (inner[name] ?? 0) + performance.now() - s; } }; };
for (const m of Object.getOwnPropertyNames(Object.getPrototypeOf(R))) if (typeof R[m] === "function" && m !== "constructor" && !m.startsWith("get ")) { try { wrap(R, m); } catch {} }
for (let o = 0; o < data.length; o += 262144) {
  let s = performance.now(); t.write(data.subarray(o, o + 262144)); ph.write += performance.now() - s;
  s = performance.now(); const f = t._readRender(); ph.read += performance.now() - s; if (!f) continue;
  s = performance.now(); t._renderFrame(f); ph.render += performance.now() - s;
  s = performance.now(); t._measureRenderScroll(f); ph.measure += performance.now() - s;
  s = performance.now(); t._scrollRender(f); ph.scroll += performance.now() - s;
  s = performance.now(); t._finishRender(); ph.finish += performance.now() - s;
  s = performance.now(); void el.offsetHeight; ph.layout = (ph.layout ?? 0) + performance.now() - s; frames++;
}
for (const k in ph) ph[k] = +(ph[k] / frames).toFixed(2);
const top = Object.entries(inner).sort((a, b) => b[1] - a[1]).slice(0, 10).map(([k, v]) => [k, +(v / frames).toFixed(2)]);
const rows = el.querySelectorAll(".term-row").length, nodes = el.querySelectorAll("*").length;
t.destroy(); c.dispose(); el.remove();
return { MB: +MB.toFixed(2), frames, per_frame_ms: ph, renderer_methods_ms: top, rows, nodes };
