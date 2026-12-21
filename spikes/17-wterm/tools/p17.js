// P17 test kit, loaded into the debug window by ev.sh.
(() => {
  const enc = new TextEncoder();
  const pane = () => __smHost().shown;
  const raf = () => new Promise((r) => requestAnimationFrame(() => r()));
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const p17 = {
    kind: () => localStorage.getItem("ay.term") ?? "xterm",
    pane,
    send: (s) => pane().stream.send(enc.encode(s)),
    run: (cmd) => p17.send(cmd + "\r"),
    text: () => pane().widget.text(),
    // waitText: ms until the screen shows s, or -1.
    async waitText(s, ms = 10000) {
      const t0 = performance.now();
      while (performance.now() - t0 < ms) {
        if (p17.text().includes(s)) return Math.round(performance.now() - t0);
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
  window.p17 = p17;
  return "p17 loaded: " + p17.kind();
})()
