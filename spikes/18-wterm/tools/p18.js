// P18 test kit, loaded into the debug window by ev.sh.
(() => {
  const enc = new TextEncoder();
  const pane = () => __smHost().shown;
  // a frame, or 50 ms where the window is covered (WebKit stops frames there)
  const raf = () => sleep(16);
  // sleep waits on message-channel ticks: a hidden page's timers are slowed to one a second or less
  const tick = () => new Promise((r) => { const c = new MessageChannel(); c.port1.onmessage = () => (c.port1.close(), r()); c.port2.postMessage(0); });
  const sleep = async (ms) => { const end = performance.now() + ms; while (performance.now() < end) await tick(); };
  const p18 = {
    kind: () => localStorage.getItem("ay.term") ?? "xterm",
    pane,
    send: (s) => pane().stream.send(enc.encode(s)),
    run: (cmd) => p18.send(cmd + "\r"),
    text: () => pane().widget.text(),
    // paint draws the terminal now: a covered window gets no frames, so wterm hasn't painted (its DOM is stale)
    // (and a hidden one doesn't paint at all: the page says it's visible, for the tests)
    paint: () => {
      if (document.visibilityState !== "visible") Object.defineProperty(document, "visibilityState", { get: () => "visible", configurable: true });
      pane().widget.term?._doRender?.();
    },
    // waitText: ms until the screen shows s, or -1.
    async waitText(s, ms = 10000) {
      const t0 = performance.now();
      while (performance.now() - t0 < ms) {
        if (p18.text().includes(s)) return Math.round(performance.now() - t0);
        await raf();
      }
      return -1;
    },
    // key sends a synthetic key press to the focused terminal input.
    key(key, code, mods = {}) {
      const el = pane().el.querySelector("textarea") ?? document.activeElement;
      el.focus();
      const kc = { Enter: 13, Escape: 27, BracketLeft: 219, Tab: 9, Space: 32 }[code] ?? (/^Key([A-Z])$/.exec(code)?.[1].charCodeAt(0)) ?? (/^Digit(\d)$/.exec(code) ? 48 + +code.slice(5) : 0);
      const o = { key, code, keyCode: kc, which: kc, bubbles: true, cancelable: true, ...mods };
      const down = new KeyboardEvent("keydown", o);
      el.dispatchEvent(down);
      if (!down.defaultPrevented && key.length === 1 && !mods.ctrlKey && !mods.metaKey) {
        el.dispatchEvent(new KeyboardEvent("keypress", { ...o, charCode: key.charCodeAt(0), keyCode: key.charCodeAt(0) }));
      }
      el.dispatchEvent(new KeyboardEvent("keyup", o));
    },
    raf,
    sleep,
  };
  window.p18 = p18;
  return "p18 loaded: " + p18.kind();
})()
