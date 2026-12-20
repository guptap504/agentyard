// TermHost owns the terminal area imperatively (React never re-renders a
// terminal). Each window opened gets a pane, a widget and an attach, kept
// alive while hidden so switching back is instant and keeps scrollback; the
// least recently shown beyond MAX_PANES are closed and repaint from Rex
// when shown again. Only the pane on screen sets the window's size: Rex
// keeps one size per window, and the last to set it wins.
import { Stream } from "@wailsio/runtime";
import { Svc } from "../lib/api";
import { TermWidget, type AppKeyFilter } from "./widget";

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
  shownAt: number;
}

export class TermHost {
  private panes = new Map<string, Pane>();
  private shown: Pane | null = null;
  private ro: ResizeObserver;
  private settle = 0;

  constructor(
    private root: HTMLElement,
    private isAppKey: AppKeyFilter,
  ) {
    this.ro = new ResizeObserver(() => {
      clearTimeout(this.settle);
      this.settle = window.setTimeout(() => this.fitShown(false), SETTLE);
    });
    this.ro.observe(root);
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
    }
    this.shown = p;
    p.shownAt = performance.now();
    requestAnimationFrame(() => {
      this.fitShown(true);
      p!.widget.focus();
    });
    if (!p.id || p.ended) this.attach(p);
    this.evict();
  }

  hide() {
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

  // keep closes an agent's panes whose windows aren't in ids (they closed).
  keep(agent: string, ids: Set<string>) {
    for (const p of [...this.panes.values()]) if (p.agent === agent && !ids.has(p.window)) this.close(p);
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
    for (const p of [...this.panes.values()]) this.close(p);
    clearTimeout(this.settle);
    this.ro.disconnect();
  }

  private newPane(agent: string, window: string, key: string): Pane {
    const el = document.createElement("div");
    el.className = "term-pane";
    this.root.appendChild(el);
    const widget = new TermWidget(this.isAppKey);
    widget.open(el);
    const p: Pane = { key, agent, window, el, widget, id: "", ended: false, shownAt: 0 };
    widget.onData((d) => {
      if (p.stream?.readyState === 1) p.stream.send(enc.encode(d));
    });
    widget.onResize((c, r) => {
      if (p === this.shown && p.id) Svc.Resize(p.id, c, r);
    });
    this.panes.set(key, p);
    return p;
  }

  private async attach(p: Pane) {
    p.ended = false;
    p.widget.fit();
    const { cols, rows } = p.widget.size();
    try {
      p.id = await Svc.OpenTerm(p.agent, p.window, cols, rows);
      if (p !== this.shown) Svc.Shown(p.id, false); // hidden while it attached
    } catch (e) {
      p.ended = true;
      p.widget.write(enc.encode(`\r\n\x1b[31m${(e as any)?.message ?? e}\x1b[0m\r\n`));
      return;
    }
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
    if (claim && p.id) {
      const { cols, rows } = p.widget.size();
      Svc.Resize(p.id, cols, rows);
    }
  }

  private evict() {
    if (this.panes.size <= MAX_PANES) return;
    const old = [...this.panes.values()].filter((p) => p !== this.shown).sort((a, b) => a.shownAt - b.shownAt);
    for (const p of old.slice(0, this.panes.size - MAX_PANES)) this.close(p);
  }

  private close(p: Pane) {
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
