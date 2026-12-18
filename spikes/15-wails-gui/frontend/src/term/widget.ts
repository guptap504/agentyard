// One interface over the two terminal widgets compared in P15:
// ghostty-web (libghostty-vt in WASM, canvas renderer) and xterm.js
// (WebGL renderer). Both are xterm.js-shaped; the differences are here.
import { Terminal as XTerm, type ITheme } from "@xterm/xterm";
import { FitAddon as XFit } from "@xterm/addon-fit";
import { WebglAddon } from "@xterm/addon-webgl";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import "@xterm/xterm/css/xterm.css";
import * as G from "ghostty-web";

export type WidgetKind = "ghostty" | "xterm";

export interface TermWidget {
  kind: WidgetKind;
  open(el: HTMLElement): void;
  write(b: Uint8Array, done?: () => void): void;
  onData(cb: (s: string) => void): void;
  onResize(cb: (cols: number, rows: number) => void): void;
  fit(): void;
  size(): { cols: number; rows: number };
  focus(): void;
  reset(): void;
  setTheme(t: ITheme): void;
  dispose(): void;
}

export const FONT = '"SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", monospace, "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji"';

export const themes: Record<"dark" | "light", ITheme> = {
  dark: {
    background: "#0b0b0e", foreground: "#d8dae0", cursor: "#e6e6e6", cursorAccent: "#0b0b0e",
    selectionBackground: "#3a4256",
    black: "#1c1f26", red: "#f2777a", green: "#99cc99", yellow: "#ffcc66", blue: "#6699cc",
    magenta: "#cc99cc", cyan: "#66cccc", white: "#d3d0c8",
    brightBlack: "#5c6370", brightRed: "#ff8c8f", brightGreen: "#b5e8b5", brightYellow: "#ffe08a",
    brightBlue: "#8cb4ff", brightMagenta: "#e0b0e0", brightCyan: "#8ae6e6", brightWhite: "#ffffff",
  },
  light: {
    background: "#ffffff", foreground: "#24292f", cursor: "#24292f", cursorAccent: "#ffffff",
    selectionBackground: "#c8d9f5",
    black: "#24292f", red: "#cf222e", green: "#116329", yellow: "#9a6700", blue: "#0969da",
    magenta: "#8250df", cyan: "#1b7c83", white: "#6e7781",
    brightBlack: "#57606a", brightRed: "#a40e26", brightGreen: "#1a7f37", brightYellow: "#7d4e00",
    brightBlue: "#218bff", brightMagenta: "#a475f9", brightCyan: "#3192aa", brightWhite: "#8c959f",
  },
};

// isAppKey says whether a key event is one of the app's shortcuts, which
// must never reach the program in the terminal.
export type AppKeyFilter = (e: KeyboardEvent) => boolean;

// keyFix covers what the widgets get wrong for Claude Code and shells
// (neither speaks the kitty keyboard protocol): Shift+Enter as ESC CR (what
// Claude reads as a newline without the protocol), and for ghostty-web
// Option as Alt (ESC + key) and the legacy bytes for ctrl+[ ctrl+i ctrl+m.
// It returns the bytes to send instead, or null to leave the key alone.
export function keyFix(e: KeyboardEvent, ghostty: boolean): string | null {
  if (e.type !== "keydown" || e.metaKey || e.isComposing) return null;
  if (e.key === "Enter" && e.shiftKey && !e.ctrlKey && !e.altKey) return "\x1b\r";
  if (!ghostty) return null;
  const m = /^(Key([A-Z])|Digit([0-9]))$/.exec(e.code);
  if (e.altKey && !e.ctrlKey && m) {
    const c = m[2] ? (e.shiftKey ? m[2] : m[2].toLowerCase()) : m[3];
    return "\x1b" + c;
  }
  if (e.ctrlKey && !e.altKey && !e.shiftKey) {
    if (e.code === "BracketLeft") return "\x1b";
    if (e.code === "KeyI") return "\t";
    if (e.code === "KeyM") return "\r";
  }
  return null;
}

class XtermWidget implements TermWidget {
  kind: WidgetKind = "xterm";
  t: XTerm;
  fitter = new XFit();
  constructor(theme: ITheme, isAppKey: AppKeyFilter) {
    this.t = new XTerm({
      fontFamily: FONT, fontSize: 13, lineHeight: 1.15, theme, scrollback: 10000,
      allowProposedApi: true, macOptionIsMeta: true, cursorBlink: true,
      // Shift+Enter: xterm.js has no kitty keyboard protocol, so send what
      // Claude Code reads as a newline (ESC CR, as alt+enter).
    });
    this.t.loadAddon(this.fitter);
    this.t.loadAddon(new Unicode11Addon());
    this.t.unicode.activeVersion = "11";
    this.t.attachCustomKeyEventHandler((e) => {
      if (isAppKey(e)) return false; // not ours: the app handles it
      if (e.key === "Enter" && e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.type === "keydown") this.send?.("\x1b\r");
        return false; // keydown and keypress: xterm.js would add its own \r
      }
      return true;
    });
  }
  send?: (s: string) => void;
  open(el: HTMLElement) {
    this.t.open(el);
    try {
      this.t.loadAddon(new WebglAddon());
    } catch (e) {
      console.warn("webgl unavailable, DOM renderer", e);
    }
  }
  write(b: Uint8Array, done?: () => void) { this.t.write(b, done); }
  onData(cb: (s: string) => void) {
    this.t.onData(cb);
    this.send = cb;
  }
  onResize(cb: (c: number, r: number) => void) { this.t.onResize(({ cols, rows }) => cb(cols, rows)); }
  fit() { try { this.fitter.fit(); } catch { /* hidden */ } }
  size() { return { cols: this.t.cols, rows: this.t.rows }; }
  focus() { this.t.focus(); }
  reset() { this.t.reset(); }
  setTheme(t: ITheme) { this.t.options.theme = t; }
  dispose() { this.t.dispose(); }
}

let ghosttyReady: Promise<void> | null = null;
export function initGhostty() {
  if (!ghosttyReady) ghosttyReady = G.init();
  return ghosttyReady;
}

class GhosttyWidget implements TermWidget {
  kind: WidgetKind = "ghostty";
  t: G.Terminal;
  fitter = new G.FitAddon();
  constructor(theme: ITheme, isAppKey: AppKeyFilter) {
    this.t = new G.Terminal({ fontFamily: FONT, fontSize: 13, theme: theme as any, scrollback: 10000, cursorBlink: true, smoothScrollDuration: 0 });
    this.t.loadAddon(this.fitter);
    // ghostty-web: returning true CONSUMES the event (xterm.js: false does).
    this.t.attachCustomKeyEventHandler((e) => {
      if (isAppKey(e)) return true;
      const fix = keyFix(e, true);
      if (fix !== null) { this.send?.(fix); return true; }
      return false;
    });
  }
  send?: (s: string) => void;
  open(el: HTMLElement) {
    this.t.open(el);
  }
  write(b: Uint8Array, done?: () => void) { this.t.write(b, done); }
  onData(cb: (s: string) => void) { this.t.onData(cb); this.send = cb; }
  onResize(cb: (c: number, r: number) => void) { this.t.onResize(({ cols, rows }) => cb(cols, rows)); }
  fit() { try { this.fitter.fit(); } catch { /* hidden */ } }
  size() { return { cols: this.t.cols, rows: this.t.rows }; }
  focus() { this.t.focus(); }
  reset() { this.t.reset(); }
  setTheme(t: ITheme) { (this.t.options as any).theme = t; }
  dispose() { this.t.dispose(); }
}

export async function makeWidget(kind: WidgetKind, theme: ITheme, isAppKey: AppKeyFilter): Promise<TermWidget> {
  if (kind === "ghostty") {
    await initGhostty();
    return new GhosttyWidget(theme, isAppKey);
  }
  return new XtermWidget(theme, isAppKey);
}
