// Run with: ev2.sh "p18.paint(); $(cat writeprof.js)" (in-page micro-benchmark; see README, Speed)
const data = (() => { const s = []; for (let i = 0; i < 60000; i++) s.push(`\x1b[3${i%8}m${String(i).padStart(7,"0")}\x1b[0m alpha beta gamma 日本語 🙂 ████ ${"x".repeat(i % 40)}`); return new TextEncoder().encode(s.join("\r\n") + "\r\n"); })();
const MB = data.length / 1e6; const CH = 20000;
const w = p18.pane().widget; const Core = w.core.constructor, WTerm = w.term.constructor;
const r = {};
{ const c = await Core.load({ scrollbackLines: 10000 }); c.init(134, 45); const s = performance.now(); for (let o = 0; o < data.length; o += CH) c.writeRaw(data.subarray(o, o + CH)); r.core_ms = Math.round(performance.now() - s); c.dispose(); }
const el = document.createElement("div"); el.style.cssText = "position:fixed;left:0;top:0;width:1072px;height:765px;visibility:hidden"; document.body.appendChild(el);
const c = await Core.load({ scrollbackLines: 10000 }); const t = new WTerm(el, { core: c, autoResize: false, cols: 134, rows: 45 }); await t.init();
const acc = {}; const wrap = (obj, name, label = name) => { const f = obj[name]; if (typeof f !== "function") return; obj[name] = function (...a) { const s = performance.now(); try { return f.apply(this, a); } finally { acc[label] = (acc[label] ?? 0) + performance.now() - s; } }; };
wrap(t._themeQueries, "scan", "themeQueries.scan"); wrap(t, "_deliverCoreEffects"); wrap(t, "_invalidateSearch"); wrap(t, "_updateSynchronizedOutput"); wrap(t, "_setupRendererIfNeeded"); wrap(t, "_scheduleRender");
wrap(t.renderer, "beforeMutation", "renderer.beforeMutation"); wrap(t._historySelection, "invalidate", "historySelection.invalidate"); wrap(t._textCapture, "cancel", "textCapture.cancel");
wrap(c, "writeRaw", "core.writeRaw");
const s = performance.now(); for (let o = 0; o < data.length; o += CH) t.write(data.subarray(o, o + CH)); r.wterm_ms = Math.round(performance.now() - s);
r.parts = Object.fromEntries(Object.entries(acc).sort((a, b) => b[1] - a[1]).map(([k, v]) => [k, +v.toFixed(1)]));
t.destroy(); c.dispose(); el.remove(); r.MB = +MB.toFixed(2); return r;
