// The terminal widget: xterm.js with WebGL (spike P15 compared it with
// ghostty-web; xterm.js won on keys, scrolling and idle CPU). Everything
// widget-specific is here, so swapping it is one file.
import { Terminal, type ITheme } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebglAddon } from "@xterm/addon-webgl";

// lostContexts counts WebGL context losses, for the test hook.
export let lostContexts = 0;
import { Unicode11Addon } from "@xterm/addon-unicode11";
import "@xterm/xterm/css/xterm.css";

// FONT is the text font, then Nerd Font symbols for the icons programs
// draw from the private use area (nvim's file icons, prompts, powerline
// separators), which the text fonts don't have. The web view sees only
// system fonts, so the app serves an installed Nerd Font itself
// (gui/fonts.go) as agentyard-symbols, for those code points alone; the
// names after it are for web views that do see installed fonts.
export const FONT =
  '"SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", "Geist Mono Variable", "agentyard-symbols", "Symbols Nerd Font Mono", "Symbols Nerd Font", monospace, "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji"';

// live terminals, to redraw once the icon font is in.
const live = new Set<Terminal>();

// The icon font: the private use areas, plus the few Nerd Font icons
// outside them (power symbols, heart, bolt, the octicon/material ones).
const symbols = new FontFace("agentyard-symbols", "url(/fonts/symbols)", {
  unicodeRange: "U+E000-F8FF, U+F0000-FFFFD, U+100000-10FFFD, U+23FB-23FE, U+2B58, U+2665, U+26A1",
});
document.fonts.add(symbols);
symbols.load().then(
  () => live.forEach((t) => t.clearTextureAtlas()),
  () => {}, // no Nerd Font installed: icons stay as boxes, as in any terminal without one
);

// The terminal stays dark in both app themes: Claude Code draws dark
// highlight bars whatever the terminal says, so a light terminal looks
// patchy.
export const theme: ITheme = {
  background: "#0b0b0e",
  foreground: "#d8dae0",
  cursor: "#e6e6e6",
  cursorAccent: "#0b0b0e",
  selectionBackground: "#3a4256",
  black: "#1c1f26",
  red: "#f2777a",
  green: "#99cc99",
  yellow: "#ffcc66",
  blue: "#6699cc",
  magenta: "#cc99cc",
  cyan: "#66cccc",
  white: "#d3d0c8",
  brightBlack: "#5c6370",
  brightRed: "#ff8c8f",
  brightGreen: "#b5e8b5",
  brightYellow: "#ffe08a",
  brightBlue: "#8cb4ff",
  brightMagenta: "#e0b0e0",
  brightCyan: "#8ae6e6",
  brightWhite: "#ffffff",
};

// isAppKey says whether a key is one of the app's shortcuts, which must
// never reach the program.
export type AppKeyFilter = (e: KeyboardEvent) => boolean;

export class TermWidget {
  t: Terminal;
  private fitter = new FitAddon();
  private sendFn?: (s: string) => void;
  private retry = 0; // the WebGL retry after a lost context
  private disposed = false;

  constructor(isAppKey: AppKeyFilter) {
    this.t = new Terminal({
      fontFamily: FONT,
      fontSize: 13,
      lineHeight: 1.15,
      theme,
      scrollback: 10000, // rexattach.History: what an attach paints
      allowProposedApi: true,
      rescaleOverlappingGlyphs: true, // a two-cell-wide icon in a one-cell slot
      macOptionIsMeta: true,
      cursorBlink: true,
    });
    live.add(this.t);
    this.t.loadAddon(this.fitter);
    this.t.loadAddon(new Unicode11Addon());
    this.t.unicode.activeVersion = "11";
    this.t.attachCustomKeyEventHandler((e) => {
      if (isAppKey(e)) return false; // the app's, not the program's
      // Shift+Enter: neither widget speaks the kitty keyboard protocol, so
      // send what Claude Code reads as a newline without it (ESC CR).
      if (e.key === "Enter" && e.shiftKey && !e.metaKey && !e.ctrlKey && !e.altKey) {
        if (e.type === "keydown") this.sendFn?.("\x1b\r");
        return false;
      }
      return true;
    });
  }

  open(el: HTMLElement) {
    this.t.open(el);
    this.webgl(3);
  }

  // webgl draws with WebGL. WebKit can drop a page's WebGL contexts (the
  // window hidden behind others for a while, sleep, GPU memory); a lost
  // one draws nothing, so it's replaced, and after a few losses the DOM
  // renderer draws instead.
  private webgl(tries: number) {
    if (tries <= 0) {
      console.warn("WebGL keeps losing its context: the DOM renderer draws instead");
      return;
    }
    try {
      const gl = new WebglAddon();
      gl.onContextLoss(() => {
        lostContexts++;
        gl.dispose(); // the DOM renderer takes over at once
        if (this.disposed) return;
        this.retry = window.setTimeout(() => {
          this.webgl(tries - 1);
          this.t.refresh(0, this.t.rows - 1);
        }, 1000);
      });
      this.t.loadAddon(gl);
    } catch (e) {
      console.warn("WebGL unavailable: the DOM renderer draws instead", e);
    }
  }

  // text is what the screen shows, a line per row (for the test hook).
  text(): string {
    const b = this.t.buffer.active;
    const out: string[] = [];
    for (let y = 0; y < this.t.rows; y++) out.push(b.getLine(b.viewportY + y)?.translateToString(true) ?? "");
    return out.join("\n").replace(/\n+$/, "");
  }

  write(b: Uint8Array, done?: () => void) {
    this.t.write(b, done);
  }

  onData(cb: (s: string) => void) {
    this.t.onData(cb);
    this.sendFn = cb;
  }

  onResize(cb: (cols: number, rows: number) => void) {
    this.t.onResize(({ cols, rows }) => cb(cols, rows));
  }

  fit() {
    try {
      this.fitter.fit();
    } catch {
      /* hidden: no size */
    }
  }

  size() {
    return { cols: this.t.cols, rows: this.t.rows };
  }

  focus() {
    this.t.focus();
  }

  dispose() {
    this.disposed = true;
    clearTimeout(this.retry);
    live.delete(this.t);
    this.t.dispose();
  }
}
