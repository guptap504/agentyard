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
import themeJSON from "./theme.json";
import { WheelReporter, namesSGR } from "./wheel";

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
// patchy. theme.json is also what the app gives Rex (gui/term.go), which
// answers programs' color queries from it.
export const theme: ITheme = themeJSON;

// quietReports keeps the terminal from answering programs' queries. Every
// terminal here shows a Rex block, and Rex, the program's terminal on its
// own machine, answers them itself at once: the device attributes, cursor
// and status reports, its version, modes and settings, and the colors,
// from the theme the app gives it (gui/term.go). Rex passes the queries
// on to the app as well, and an answer from here would come after Rex's,
// over ssh, and reach the program as typed input. A program's own color
// changes (OSC 4, 10, 11 and 12 with a color) still apply here.
function quietReports(t: Terminal) {
  const p = t.parser;
  const quiet = () => true; // handled: xterm.js's own handler doesn't answer
  for (const id of [
    { final: "c" }, // DA1
    { prefix: ">", final: "c" }, // DA2
    { prefix: "=", final: "c" }, // DA3
    { final: "n" }, // DSR: status, cursor position
    { prefix: "?", final: "n" }, // DEC DSR
    { prefix: ">", final: "q" }, // XTVERSION
    { intermediates: "$", final: "p" }, // DECRQM, ANSI modes
    { prefix: "?", intermediates: "$", final: "p" }, // DECRQM, DEC modes
  ])
    p.registerCsiHandler(id, quiet);
  p.registerDcsHandler({ intermediates: "$", final: "q" }, quiet); // DECRQSS
  // OSC 10, 11, 12: "?" asks, and one OSC can ask for the next ones too
  // (10;?;? asks for 10 and 11). OSC 4: index;? pairs.
  for (const id of [10, 11, 12]) p.registerOscHandler(id, (d) => d.split(";").every((x) => x === "?"));
  p.registerOscHandler(4, (d) => {
    const v = d.split(";");
    return v.length % 2 === 0 && v.every((x, i) => i % 2 === 0 || x === "?");
  });
}

// isAppKey says whether a key is one of the app's shortcuts, which must
// never reach the program.
export type AppKeyFilter = (e: KeyboardEvent) => boolean;

export class TermWidget {
  t: Terminal;
  private fitter = new FitAddon();
  private sendFn?: (s: string) => void;
  private retry = 0; // the WebGL retry after a lost context
  private wheel = new WheelReporter();
  private sgrMouse = false; // the program asked for SGR mouse reports (1006)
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
    quietReports(this.t);
    this.t.loadAddon(this.fitter);
    this.t.loadAddon(new Unicode11Addon());
    this.t.unicode.activeVersion = "11";
    // Which mouse encoding the program asked for: DECSET/DECRST 1006.
    // false lets xterm.js apply the mode as well.
    this.t.parser.registerCsiHandler({ prefix: "?", final: "h" }, (ps) => ((this.sgrMouse ||= namesSGR(ps)), false));
    this.t.parser.registerCsiHandler({ prefix: "?", final: "l" }, (ps) => ((this.sgrMouse &&= !namesSGR(ps)), false));
    this.t.attachCustomWheelEventHandler((e) => this.onWheel(e));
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

  // onWheel scrolls a program that has the screen to itself by the lines
  // the wheel moved, not one step per event (wheel.ts). The main screen's
  // scrollback is xterm.js's own. false: handled here.
  private onWheel(e: WheelEvent): boolean {
    const mouse = this.t.modes.mouseTrackingMode !== "none";
    const alt = this.t.buffer.active.type === "alternate";
    if (e.shiftKey || !this.sendFn || (mouse ? !this.sgr() : !alt)) return true;
    const screen = this.t.element?.querySelector(".xterm-screen")?.getBoundingClientRect();
    if (!screen || screen.height <= 0) return true;
    e.preventDefault();
    const n = this.wheel.lines(e, screen.height / this.t.rows, this.t.rows);
    if (n === 0) return false;
    if (mouse) {
      const col = Math.min(this.t.cols, Math.max(1, Math.floor(((e.clientX - screen.left) / screen.width) * this.t.cols) + 1));
      const row = Math.min(this.t.rows, Math.max(1, Math.floor(((e.clientY - screen.top) / screen.height) * this.t.rows) + 1));
      this.sendFn(this.wheel.reports(n, col, row, e));
    } else {
      // No mouse: arrow keys, as xterm.js sends, one per line.
      const arrow = "\x1b" + (this.t.modes.applicationCursorKeysMode ? "O" : "[") + (n < 0 ? "A" : "B");
      this.sendFn(arrow.repeat(Math.abs(n)));
    }
    return false;
  }

  // sgr: the program reads SGR mouse reports. xterm.js knows its active
  // encoding (internal, so read with care); the modes seen are the fallback.
  private sgr(): boolean {
    const enc = (this.t as unknown as { _core?: { coreMouseService?: { activeEncoding?: string } } })._core?.coreMouseService?.activeEncoding;
    return typeof enc === "string" ? enc === "SGR" : this.sgrMouse;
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
