// TermHost owns the terminal area, imperatively (React never re-renders a
// terminal). Two switching models:
//   keep:    one widget per window opened, kept alive and attached, hidden
//            when not shown (fast switch, scrollback kept);
//   repaint: one widget; a switch detaches, resets it and attaches to the
//            new window, which Rex repaints from its snapshot.
import type { ITheme } from "@xterm/xterm";
import { makeWidget, type AppKeyFilter, type TermWidget, type WidgetKind } from "./widget";
import { TermConn, type ConnHooks, type Transport } from "./conn";

export type SwitchMode = "keep" | "repaint";

export interface HostOpts {
  kind: WidgetKind;
  transport: Transport;
  mode: SwitchMode;
  theme: ITheme;
  isAppKey: AppKeyFilter;
  onEnd?: (sid: string, win: string, reason: string) => void;
  hooks?: () => ConnHooks; // extra hooks per connection (bench)
}

interface Pane {
  key: string;
  el: HTMLDivElement;
  widget: TermWidget;
  conn?: TermConn;
}

const raf = () => new Promise<number>((r) => requestAnimationFrame(r));

export class TermHost {
  panes = new Map<string, Pane>();
  currentKey = "";
  constructor(public root: HTMLElement, public o: HostOpts) {}

  get current(): TermConn | undefined {
    return this.panes.get(this.o.mode === "keep" ? this.currentKey : "single")?.conn;
  }

  private async newPane(key: string): Promise<Pane> {
    const el = document.createElement("div");
    el.className = "term-pane";
    this.root.appendChild(el);
    const widget = await makeWidget(this.o.kind, this.o.theme, this.o.isAppKey);
    widget.open(el);
    const p = { key, el, widget };
    this.panes.set(key, p);
    return p;
  }

  private connect(p: Pane, sid: string, win: string, clear: boolean) {
    const extra = this.o.hooks?.() ?? {};
    const conn = new TermConn(p.widget, sid, win, this.o.transport, {
      ...extra,
      onEnd: (r) => { extra.onEnd?.(r); this.o.onEnd?.(sid, win, r); },
    });
    p.conn = conn;
    return conn;
  }

  // show switches to a window. It resolves with how long until the window's
  // screen was on the widget: kept-alive panes after a frame, a repaint once
  // the first chunk from Rex was parsed (then a frame).
  async show(sid: string, win: string): Promise<{ ms: number; fresh: boolean }> {
    const t0 = performance.now();
    const key = sid + "|" + win;
    if (this.o.mode === "keep") {
      let p = this.panes.get(key);
      const fresh = !p || !p.conn || p.conn.ended;
      if (!p) p = await this.newPane(key);
      for (const q of this.panes.values()) q.el.style.display = q === p ? "block" : "none";
      this.currentKey = key;
      p.widget.fit();
      p.widget.focus();
      if (fresh) {
        const c = this.connect(p, sid, win, false);
        await this.firstPaint(c, p.el);
      }
      await raf();
      return { ms: performance.now() - t0, fresh };
    }
    let p = this.panes.get("single");
    if (!p) p = await this.newPane("single");
    p.el.style.display = "block";
    p.conn?.close();
    p.widget.reset();
    this.currentKey = key;
    const c = this.connect(p, sid, win, true);
    await this.firstPaint(c, p.el);
    p.widget.focus();
    await raf();
    return { ms: performance.now() - t0, fresh: true };
  }

  private firstPaint(c: TermConn, el: HTMLElement) {
    return new Promise<void>((resolve) => {
      const prev = c.hooks.onParsed;
      let done = false;
      c.hooks.onParsed = (b, t) => {
        prev?.(b, t);
        if (!done) { done = true; resolve(); }
      };
      c.start(el, this.o.mode === "repaint").catch((e) => { console.error(e); resolve(); });
      setTimeout(() => { if (!done) { done = true; resolve(); } }, 5000);
    });
  }

  send(d: string) { this.current?.send(d); }
  focus() { this.panes.get(this.o.mode === "keep" ? this.currentKey : "single")?.widget.focus(); }
  size() { return this.panes.get(this.o.mode === "keep" ? this.currentKey : "single")?.widget.size(); }

  setTheme(t: ITheme) {
    this.o.theme = t;
    for (const p of this.panes.values()) p.widget.setTheme(t);
  }

  // forget drops a window's pane (its window closed).
  forget(sid: string, win: string) {
    const p = this.panes.get(sid + "|" + win);
    if (!p) return;
    p.conn?.close();
    p.widget.dispose();
    p.el.remove();
    this.panes.delete(p.key);
  }

  dispose() {
    for (const p of this.panes.values()) {
      p.conn?.close();
      p.widget.dispose();
      p.el.remove();
    }
    this.panes.clear();
    this.currentKey = "";
  }
}
