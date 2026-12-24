// TermHost owns the terminal area imperatively (React never re-renders a
// terminal). Each window opened gets a pane, a widget and an attach, kept
// alive while hidden so switching back is instant and keeps scrollback; the
// least recently shown beyond MAX_PANES are closed and repaint from Rex
// when shown again. Only the pane on screen sets the window's size: Rex
// keeps one size per window, and the last to set it wins.
import { Clipboard, Stream } from "@wailsio/runtime";
import { Svc } from "../lib/api";
import { TermWidget, type AppKeyFilter } from "./widget";
import { FindBar } from "./find";
import { onTheme, termIsDark, termPalette } from "../lib/theme";

const MAX_PANES = 8;
// SETTLE is how long the terminal area must keep a size before the
// terminal on screen is fitted to it. Collapsing the sidebar animates the
// area's width for 200 ms: fitting every frame resized the terminal a dozen
// times, and each resize made the program in it (Claude Code) redraw its
// whole screen, which flickered. Fitting once it settles resizes it once.
const SETTLE = 90;
const enc = new TextEncoder();

interface Pane {
  key: string;
  agent: string;
  window: string;
  el: HTMLDivElement;
  widget: TermWidget;
  id: string; // the service's terminal ID ("" until attached)
  stream?: any;
  ended: boolean;
  attaching: boolean; // OpenTerm in flight
  closed: boolean; // close() ran: an attach that comes back after it lets go at once
  shownAt: number;
}

export class TermHost {
  private panes = new Map<string, Pane>();
  private shown: Pane | null = null;
  private ro: ResizeObserver;
  private settle = 0;
  private frame = 0; // show()'s fit and focus, on the next frame
  private findBar: FindBar;
  private offTheme: () => void;

  constructor(
    private root: HTMLElement,
    private isAppKey: AppKeyFilter,
  ) {
    this.ro = new ResizeObserver(() => {
      this.shown?.widget.holdBottom();
      clearTimeout(this.settle);
      this.settle = window.setTimeout(() => this.fitShown(false), SETTLE);
    });
    this.ro.observe(root);
    this.findBar = new FindBar(root, () => this.shown?.widget ?? null);
    this.paintRoot();
    // A theme change recolors every terminal at once, and Rex answers
    // programs' color queries from the new colors (lib/theme.ts tells it).
    this.offTheme = onTheme(() => {
      this.paintRoot();
      for (const p of this.panes.values()) p.widget.setColors(termPalette());
    });
  }

  // paintRoot gives the terminal area the terminals' background (it shows
  // while a pane settles its size) and their scheme, for the find bar and
  // the scrollbars.
  private paintRoot() {
    const scheme = termIsDark() ? "dark" : "light";
    this.root.style.background = termPalette().background;
    this.root.style.colorScheme = scheme;
    this.root.dataset.scheme = scheme;
  }

  // find opens the find bar on the terminal on screen.
  find() {
    if (this.shown) this.findBar.open();
  }

  // show puts a window on screen, attaching to it if it isn't yet.
  show(agent: string, window: string) {
    const key = agent + "\u0000" + window;
    let p = this.panes.get(key);
    if (!p) p = this.newPane(agent, window, key);
    for (const q of this.panes.values()) q.el.style.display = q === p ? "block" : "none";
    if (this.shown !== p) {
      this.own(this.shown, false);
      this.own(p, true);
      this.findBar.close(false); // its matches were the other window's
    }
    this.shown = p;
    p.shownAt = performance.now();
    cancelAnimationFrame(this.frame);
    this.frame = requestAnimationFrame(() => {
      if (this.shown !== p) return; // hidden, or another shown, since
      this.fitShown(true);
      p!.widget.focus();
    });
    if (!p.attaching && (!p.id || p.ended)) this.attach(p);
    this.evict();
  }

  hide() {
    this.findBar.close(false);
    for (const q of this.panes.values()) q.el.style.display = "none";
    this.own(this.shown, false);
    this.shown = null;
  }

  // own tells the service whether a pane is on screen: only the one on
  // screen holds its window, which is what tells the daemon you're at it.
  private own(p: Pane | null, on: boolean) {
    if (p?.id && !p.ended) Svc.Shown(p.id, on);
  }

  focus() {
    this.shown?.widget.focus();
  }

  // forget closes a window's pane (the window closed), or every pane of
  // an agent (window undefined: it stopped).
  forget(agent: string, window?: string) {
    for (const p of [...this.panes.values()]) {
      if (p.agent === agent && (window === undefined || p.window === window)) this.close(p);
    }
  }

  // prune closes the panes of windows that aren't open any more: of an
  // agent that stopped or was removed, or a window that closed. windows is
  // each open agent's windows (the store's).
  prune(windows: Record<string, { id: string }[]>) {
    for (const p of [...this.panes.values()]) {
      const wins = windows[p.agent];
      if (!wins || !wins.some((w) => w.id === p.window)) this.close(p);
    }
  }

  // describe is each pane's state and on-screen text (for the test hook).
  describe() {
    return [...this.panes.values()].map((p) => ({
      agent: p.agent,
      window: p.window,
      id: p.id,
      ended: p.ended,
      stream: p.stream?.readyState,
      shown: p === this.shown,
      size: p.widget.size(),
      text: p.widget.text(),
    }));
  }

  dispose() {
    this.findBar.dispose();
    this.offTheme();
    for (const p of [...this.panes.values()]) this.close(p);
    clearTimeout(this.settle);
    cancelAnimationFrame(this.frame);
    this.ro.disconnect();
  }

  private newPane(agent: string, window: string, key: string): Pane {
    const el = document.createElement("div");
    el.className = "term-pane";
    this.root.appendChild(el);
    const widget = new TermWidget(this.isAppKey);
    widget.open(el);
    const p: Pane = { key, agent, window, el, widget, id: "", ended: false, attaching: false, closed: false, shownAt: 0 };
    widget.onData((d) => {
      if (p.stream?.readyState === 1) p.stream.send(enc.encode(d));
    });
    widget.onResize(() => {
      if (p === this.shown && p.id) this.resize(p);
    });
    // A program's copy (OSC 52) reaches the clipboard from the window on
    // screen only: one kept alive off screen doesn't overwrite what you
    // copied. Reading the clipboard (OSC 52 ?) is never answered.
    widget.onClipboard((text) => {
      if (p === this.shown) void Clipboard.SetText(text);
    });
    this.panes.set(key, p);
    return p;
  }

  // attach opens a terminal on the pane's window. The service keeps each
  // terminal until CloseTerm, so a pane reattaching (its terminal ended)
  // closes the old one first, and one closed while OpenTerm was in flight
  // closes the new one when it comes back: else its attach to the window
  // would run on, unseen, until the app quits.
  private async attach(p: Pane) {
    p.ended = false;
    p.attaching = true;
    try {
      p.stream?.close();
    } catch {
      /* gone */
    }
    p.stream = undefined;
    if (p.id) Svc.CloseTerm(p.id);
    p.id = "";
    await p.widget.whenReady(); // its size is known once it has measured its font
    if (p.closed) {
      p.attaching = false;
      return;
    }
    p.widget.fit();
    const { cols, rows } = p.widget.size();
    let id: string;
    try {
      id = await Svc.OpenTerm(p.agent, p.window, cols, rows, !termIsDark());
    } catch (e) {
      p.attaching = false;
      if (p.closed) return;
      p.ended = true;
      p.widget.write(enc.encode(`\r\n\x1b[31m${(e as any)?.message ?? e}\x1b[0m\r\n`));
      return;
    }
    p.attaching = false;
    if (p.closed) {
      Svc.CloseTerm(id);
      return;
    }
    p.id = id;
    if (p !== this.shown) Svc.Shown(id, false); // hidden while it attached
    else this.resize(p); // the cell size, and a fit since
    const s = Stream("term");
    s.binaryType = "arraybuffer";
    s.onopen = () => s.send(JSON.stringify({ id: p.id }));
    s.onmessage = (ev: MessageEvent) => p.widget.write(new Uint8Array(ev.data as ArrayBuffer));
    s.onclose = () => {
      p.ended = true;
    };
    p.stream = s;
  }

  // fitShown fits the terminal on screen to its box. A size that changed
  // reaches the window through onResize; claim (a pane just shown) sends
  // it anyway, since Rex keeps one size per window and another client may
  // have set its own.
  private fitShown(claim: boolean) {
    const p = this.shown;
    if (!p) return;
    p.widget.fit();
    if (claim && p.id) this.resize(p);
  }

  // resize gives the pane's window its size, and a cell's size in pixels.
  private resize(p: Pane) {
    const { cols, rows } = p.widget.size();
    const { w, h } = p.widget.cellSize();
    Svc.Resize(p.id, cols, rows, w, h);
  }

  private evict() {
    if (this.panes.size <= MAX_PANES) return;
    const old = [...this.panes.values()].filter((p) => p !== this.shown).sort((a, b) => a.shownAt - b.shownAt);
    for (const p of old.slice(0, this.panes.size - MAX_PANES)) this.close(p);
  }

  private close(p: Pane) {
    p.closed = true;
    try {
      p.stream?.close();
    } catch {
      /* gone */
    }
    if (p.id) Svc.CloseTerm(p.id);
    p.widget.dispose();
    p.el.remove();
    this.panes.delete(p.key);
    if (this.shown === p) this.shown = null;
  }
}
