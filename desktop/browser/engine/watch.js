// Tells agentyard whether the page plays sound (1), whether something is typed
// in it that wasn't sent (2) and whether a text of it has the keyboard (32); and of the trackpad, what the page leaves
// to the browser (gesture.go). It runs before the page's own scripts,
// and changes nothing that they can see.
(tell) => {
  const later = setTimeout.bind(window);
  const playing = new Set(), typed = new Set();
  let last = 0, soon = false;
  const button = /^(button|checkbox|color|file|image|radio|range|reset|submit)$/;
  const writes = () => {
    if (!document.hasFocus()) return false;
    let e = document.activeElement;
    while (e && e.shadowRoot && e.shadowRoot.activeElement) e = e.shadowRoot.activeElement;
    return !!e && (e.isContentEditable || e instanceof HTMLTextAreaElement || (e instanceof HTMLInputElement && !button.test(e.type)));
  };
  const look = () => {
    soon = false;
    let now = writes() ? 32 : 0;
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
  // A key too, as a field that's taken away says nothing: ⌘ comes before its arrow.
  for (const n of ["focus", "blur", "keydown"]) on(n, () => later(look, 0));
  on("pageshow", (e) => e.persisted && ((last = 0), look()));
  // Sent: with the form, or by a script, which empties the field after.
  on("submit", () => later(() => (typed.clear(), look()), 400));
  for (const n of ["keyup", "click"]) on(n, () => typed.size && ask());

  // The trackpad. A page has its say once all of it heard the event.
  const styles = getComputedStyle.bind(window), hit = document.elementFromPoint.bind(document);
  const up = (e) => e.parentElement || (e.getRootNode && e.getRootNode().host);
  // Whether fingers may pinch there: "touch-action" is for them too.
  const pinches = (x, y) => {
    for (let e = hit(x, y); e; e = up(e)) if (!/auto|manip|pinch/.test(styles(e).touchAction)) return false;
    return true;
  };
  // Whether something at the pointer scrolls that way, or wants no swipe.
  const scrolls = (e, right) => {
    const v = window.visualViewport;
    if (v.scale > 1.01 && (right ? v.offsetLeft + v.width < innerWidth - 1 : v.offsetLeft > 1)) return true;
    const root = document.scrollingElement;
    for (e = e.nodeType === 1 ? e : e.parentElement; e; e = up(e)) {
      const s = styles(e), page = e === root || e === document.documentElement;
      if (!page && !/auto|scroll/.test(s.overflowX)) continue;
      if (s.overscrollBehaviorX !== "auto") return true;
      if (page && (e !== root || /hidden|clip/.test(s.overflowX))) continue;
      const room = e.scrollWidth - e.clientWidth, at = s.direction === "rtl" ? e.scrollLeft + room : e.scrollLeft;
      if (right ? at < room - 1 : at > 1) return true;
    }
    return false;
  };
  let turned = 0;
  on("wheel", (e) => {
    if (!e.isTrusted) return;
    const first = e.timeStamp - turned > 100, at = e.composedPath()[0];
    turned = e.timeStamp;
    if (e.ctrlKey)
      later(() => {
        if (e.defaultPrevented) return tell(4);
        const v = window.visualViewport, side = Math.min(v.width, v.height) / 2 - 10 / v.scale;
        const r = e.deltaY < 0 ? 75 / v.scale : Math.min(250 / v.scale, side), way = [0, 1, 2, 3].find((i) => {
          const x = Math.cos((i * Math.PI) / 4) * r, y = Math.sin((i * Math.PI) / 4) * r;
          return pinches(e.clientX - x, e.clientY - y) && pinches(e.clientX + x, e.clientY + y);
        });
        tell(8 + (way || 0));
      });
    else if (first && Math.abs(e.deltaX) > Math.abs(e.deltaY)) later(() => e.defaultPrevented || scrolls(at, e.deltaX > 0) || tell(16));
  });
  // The fingers of a pinch are the browser's own: the page never asked.
  for (const n of ["touchstart", "touchmove", "touchend", "touchcancel"]) on(n, (e) => e.isTrusted && e.stopImmediatePropagation());
  for (const n of ["down", "move", "up", "cancel", "over", "enter", "out", "leave", "rawupdate"].map((n) => "pointer" + n).concat("gotpointercapture", "lostpointercapture"))
    on(n, (e) => e.isTrusted && e.pointerType === "touch" && e.stopImmediatePropagation());
}
