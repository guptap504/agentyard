// Tells agentyard whether the page plays sound (1) and whether something is
// typed in it that wasn't sent (2). It runs before the page's own scripts, and
// changes nothing that they can see.
(tell) => {
  const later = setTimeout.bind(window);
  const playing = new Set(), typed = new Set();
  let last = 0, soon = false;
  const look = () => {
    soon = false;
    let now = 0;
    for (const m of playing) {
      if (m.paused || m.ended) playing.delete(m);
      else if (!m.muted && m.volume > 0) now |= 1;
    }
    for (const e of typed) {
      const text = "value" in e ? (e.value !== e.defaultValue ? e.value : "") : e.textContent;
      if (e.isConnected && text.trim()) now |= 2;
      else typed.delete(e);
    }
    if (now !== last) tell((last = now));
  };
  const ask = () => {
    if (!soon) {
      soon = true;
      later(look, 400);
    }
  };
  const on = (name, f) => window.addEventListener(name, f, { capture: true, passive: true });
  for (const n of ["play", "playing", "pause", "ended", "volumechange", "emptied"])
    on(n, (e) => {
      if (e.target instanceof HTMLMediaElement) playing.add(e.target), ask();
    });
  on("input", (e) => {
    const at = e.composedPath()[0];
    if (!e.isTrusted || !at || at.type === "password") return;
    if ("value" in at) typed.add(at);
    else if (at.isContentEditable) typed.add(at);
    ask();
  });
  // Sent: with the form, or by a script, which empties the field after.
  on("submit", () => later(() => (typed.clear(), look()), 400));
  for (const n of ["keyup", "click"]) on(n, () => typed.size && ask());
}
