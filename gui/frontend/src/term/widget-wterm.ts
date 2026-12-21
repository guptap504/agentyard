// Spike P17: the terminal widget on wterm (DOM text, optional WebGL) with
// the Ghostty core (libghostty-vt in WASM), behind the same surface as
// widget.ts's xterm.js one. Chosen at runtime: localStorage "ay.term" =
// "wterm" (or "wterm-webgl"), then reload.
import { WTerm } from "@wterm/dom";
import { GhosttyCore } from "@wterm/ghostty";
import "@wterm/dom/css";
import themeJSON from "./theme.json";
import { FONT, type AppKeyFilter } from "./widget";
import { WheelReporter } from "./wheel";

const MAC = navigator.platform.startsWith("Mac");

const hex = (s: string) => parseInt(s.replace("#", ""), 16);
const th = themeJSON as Record<string, string>;
const PALETTE = [
  "black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
  "brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite",
].map((k) => hex(th[k]));

// Rex is the program's terminal and answers its queries itself (device
// attributes, cursor reports, kitty keyboard flags, colours): an answer
// from here as well would reach the program as typed input (see
// quietReports in widget.ts). The core's replies are read and dropped.
function quiet(core: GhosttyCore) {
  const read = core.getResponse.bind(core);
  core.getResponse = () => {
    while (read() !== null) {
      /* dropped */
    }
    return null;
  };
}

export class WtermWidget {
  private el?: HTMLElement;
  private term?: WTerm;
  private ready: Promise<void> | null = null;
  private pending: { b: Uint8Array; done?: () => void }[] = [];
  private dataCb?: (s: string) => void;
  private resizeCb?: (cols: number, rows: number) => void;
  private disposed = false;
  private core?: GhosttyCore;
  private wheel = new WheelReporter();
  clipboard: string[] = []; // OSC 52 writes seen (spike: logged, not applied)

  constructor(
    private isAppKey: AppKeyFilter,
    private webgl = false,
  ) {}

  open(el: HTMLElement) {
    this.el = el;
    el.style.setProperty("--term-font-family", FONT);
    el.style.setProperty("--term-font-size", "13px");
    el.style.setProperty("--term-line-height", "1.15");
    el.style.setProperty("--term-bg", th.background);
    el.style.setProperty("--term-fg", th.foreground);
    el.style.setProperty("--term-cursor", th.cursor);
    el.style.setProperty("--term-selection-bg", th.selectionBackground);
    // The app's shortcuts never reach the program: caught on the way down,
    // before wterm's textarea sees them.
    el.addEventListener(
      "keydown",
      (e) => {
        if (this.isAppKey(e)) return e.stopPropagation();
        const fix = this.keyFix(e);
        if (fix !== null) {
          e.preventDefault();
          e.stopPropagation();
          this.dataCb?.(fix);
        }
      },
      true,
    );
    el.addEventListener("wheel", (e) => this.onWheel(e), { capture: true, passive: false });
    this.ready = (async () => {
      const core = await GhosttyCore.load({ scrollbackLines: 10000 });
      quiet(core);
      this.core = core;
      if (this.disposed) return;
      const term = new WTerm(el, {
        core,
        autoResize: true,
        cursorBlink: true,
        renderer: this.webgl ? "webgl" : "dom",
        onData: (d) => this.dataCb?.(d),
        onBinary: (b) => this.dataCb?.(String.fromCharCode(...b)),
        onResize: (c, r) => this.resizeCb?.(c, r),
        onClipboardWrite: (t) => this.clipboard.push(t),
      });
      await term.init();
      term.setThemeColors({ foreground: hex(th.foreground), background: hex(th.background), cursor: hex(th.cursor), palette: PALETTE });
      this.term = term;
      for (const { b, done } of this.pending.splice(0)) {
        term.write(b);
        done?.();
      }
    })();
  }

  // keyFix is what to send instead of wterm's encoding, or null:
  // Option as Meta on a Mac (wterm sends ESC + the composed character,
  // ESC å, and in kitty mode its code point, CSI 229;3u: kitty and Ghostty
  // with option-as-alt send the key's own, ESC a and CSI 97;3u), and
  // Shift+Enter as ESC CR without the kitty protocol (what Claude Code reads
  // as a newline; wterm sends CSI 13;2u, which a plain shell prints).
  private keyFix(e: KeyboardEvent): string | null {
    if (e.isComposing || e.metaKey) return null;
    const kitty = this.core?.kittyKeyboardFlags?.() ?? 0;
    if (e.key === "Enter" && e.shiftKey && !e.ctrlKey && !e.altKey) return kitty ? null : "\x1b\r";
    const m = /^(?:Key([A-Z])|Digit([0-9]))$/.exec(e.code);
    if (!MAC || !e.altKey || e.ctrlKey || !m) return null;
    const base = m[1] ? m[1].toLowerCase() : m[2];
    if (kitty) return `\x1b[${base.charCodeAt(0)};${1 + 2 + (e.shiftKey ? 1 : 0)}u`;
    return "\x1b" + (e.shiftKey && m[1] ? m[1] : base);
  }

  // onWheel: in a program that has the screen (the alternate screen, or
  // mouse tracking on), a report per line the wheel moved, as widget.ts
  // does (wterm sends one per event, and nothing on the alternate screen
  // without tracking, where xterm.js and native terminals send arrows).
  // The main screen's history is wterm's own to scroll.
  private onWheel(e: WheelEvent) {
    const c = this.core;
    if (!c || !this.dataCb || e.shiftKey) return;
    const tracking = c.mouseTracking() !== 0;
    if (!tracking && !c.usingAltScreen()) return;
    if (tracking && c.mouseEncoding() !== "sgr") return; // other encodings: wterm's own
    e.preventDefault();
    e.stopPropagation();
    const r = this.el!.getBoundingClientRect();
    const rows = this.term?.rows ?? 24, cols = this.term?.cols ?? 80;
    const n = this.wheel.lines(e, r.height / rows, rows);
    if (n === 0) return;
    if (tracking) {
      const col = Math.min(cols, Math.max(1, Math.floor(((e.clientX - r.left) / r.width) * cols) + 1));
      const row = Math.min(rows, Math.max(1, Math.floor(((e.clientY - r.top) / r.height) * rows) + 1));
      this.dataCb(this.wheel.reports(n, col, row, e));
    } else {
      this.dataCb(("\x1b" + (c.cursorKeysApp() ? "O" : "[") + (n < 0 ? "A" : "B")).repeat(Math.abs(n)));
    }
  }

  text(): string {
    return (this.el?.innerText ?? "").replace(/\n+$/, "");
  }

  write(b: Uint8Array, done?: () => void) {
    if (!this.term) {
      this.pending.push({ b, done });
      return;
    }
    this.term.write(b);
    done?.();
  }

  onData(cb: (s: string) => void) {
    this.dataCb = cb;
  }

  onResize(cb: (cols: number, rows: number) => void) {
    this.resizeCb = cb;
  }

  fit() {
    try {
      this.term?.fit();
    } catch {
      /* hidden: no size */
    }
  }

  size() {
    return { cols: this.term?.cols ?? 80, rows: this.term?.rows ?? 24 };
  }

  focus() {
    if (this.term) this.term.focus();
    else this.ready?.then(() => this.term?.focus());
  }

  dispose() {
    this.disposed = true;
    this.term?.destroy();
  }
}
