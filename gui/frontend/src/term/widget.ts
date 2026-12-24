// The terminal widget: wterm's DOM renderer on the Ghostty core
// (libghostty-vt in WebAssembly). Spike P18 compared it with xterm.js:
// it adds the kitty keyboard protocol, kitty graphics, OSC 8 links, OSC 52
// and correct graphemes (emoji, flags, Indic scripts). Everything
// widget-specific is here, so swapping it is one file.
//
// A few things reach into wterm's internals (input, _charWidth,
// _rowHeight, _collectWindowSizeQueries, _themeQueries, and the paint
// steps pace wraps):
// the version is pinned in package.json, and each use says why.
import { WTerm } from "@wterm/dom";
import { GhosttyCore } from "@wterm/ghostty";
import "@wterm/dom/css";
import { Browser, Clipboard } from "@wailsio/runtime";
import { termPalette, type Palette } from "../lib/theme";
import { Placeholders, type Line } from "./placeholders";
import { WheelReporter } from "./wheel";

const MAC = navigator.platform.startsWith("Mac");

// FONT is the text font, then Nerd Font symbols for the icons programs
// draw from the private use area (nvim's file icons, prompts, powerline
// separators), which the text fonts don't have. The web view sees only
// system fonts, so the app serves an installed Nerd Font itself
// (gui/fonts.go) as agentyard-symbols, for those code points alone; the
// names after it are for web views that do see installed fonts.
export const FONT =
  '"SF Mono", Menlo, "Cascadia Mono", Consolas, "DejaVu Sans Mono", "Geist Mono Variable", "agentyard-symbols", "Symbols Nerd Font Mono", "Symbols Nerd Font", monospace, "Apple Color Emoji", "Segoe UI Emoji", "Noto Color Emoji"';

// The icon font: the private use areas, plus the few Nerd Font icons
// outside them (power symbols, heart, bolt, the octicon/material ones).
// The DOM renderer picks it up by itself once it loads.
const symbols = new FontFace("agentyard-symbols", "url(/fonts/symbols)", {
  unicodeRange: "U+E000-F8FF, U+F0000-FFFFD, U+100000-10FFFD, U+23FB-23FE, U+2B58, U+2665, U+26A1",
});
document.fonts.add(symbols);
symbols.load().catch(() => {}); // no Nerd Font installed: icons stay as boxes, as in any terminal without one

// The colors are the theme's (lib/theme.ts: theme.json dark, or
// theme-light.json), set again when it changes (setColors). The same
// files are what the app gives Rex (gui/termtheme.go), which answers
// programs' color queries from them.
const ANSI = [
  "black", "red", "green", "yellow", "blue", "magenta", "cyan", "white",
  "brightBlack", "brightRed", "brightGreen", "brightYellow", "brightBlue", "brightMagenta", "brightCyan", "brightWhite",
];
const hex = (s: string) => parseInt(s.replace("#", ""), 16);

// quiet keeps the terminal from answering programs' queries. Every
// terminal here shows a Rex block, and Rex, the program's terminal on its
// own machine, answers them itself at once: the device attributes, cursor
// and status reports, its version, modes and settings, the kitty keyboard
// flags, the colors (from the theme the app gives it, gui/term.go) and
// the window's size in pixels (from the cell size Resize gives it). Rex
// passes the queries on to the app as well, and an answer from here would
// come after Rex's, over ssh, and reach the program as typed input. A
// program's own color changes still apply here.
function quiet(core: GhosttyCore, term: WTerm) {
  const read = core.getResponse.bind(core);
  core.getResponse = () => {
    while (read() !== null) {
      /* Rex answered */
    }
    return null;
  };
  // wterm answers CSI 14 t and 16 t (pixel sizes) itself, outside the core,
  // and scans every byte written, in JavaScript, for the color queries it
  // would answer from the page's colors (a quarter of its write time).
  const t = term as unknown as { _collectWindowSizeQueries: () => number[]; _themeQueries?: { scan: () => number } };
  t._collectWindowSizeQueries = () => [];
  if (t._themeQueries) t._themeQueries.scan = () => 0;
}

// isAppKey says whether a key is one of the app's shortcuts, which must
// never reach the program.
export type AppKeyFilter = (e: KeyboardEvent) => boolean;

// The keys Option+key means on a US layout (Option as Meta: the key's own
// character, not the one macOS composes, as kitty and Ghostty send with
// option-as-alt), unshifted and shifted.
const KEYS: Record<string, [string, string]> = {
  Minus: ["-", "_"], Equal: ["=", "+"], BracketLeft: ["[", "{"], BracketRight: ["]", "}"], Backslash: ["\\", "|"],
  Semicolon: [";", ":"], Quote: ["'", '"'], Comma: [",", "<"], Period: [".", ">"], Slash: ["/", "?"],
  Backquote: ["`", "~"], Space: [" ", " "],
};
"1234567890".split("").forEach((d, i) => (KEYS["Digit" + d] = [d, "!@#$%^&*()"[i]]));
"abcdefghijklmnopqrstuvwxyz".split("").forEach((c) => (KEYS["Key" + c.toUpperCase()] = [c, c.toUpperCase()]));

// URL is a plain URL in the text, for ⌘-click (OSC 8 links are wterm's
// own <a> elements).
const URL_RE = /\b(?:https?:\/\/|mailto:)[^\s<>"'`]+/g;

// openable is a URL the app hands the system browser: web and mail only,
// never file: or a custom scheme a program printed.
export function openable(u: string): string | null {
  try {
    const p = new URL(u);
    return p.protocol === "http:" || p.protocol === "https:" || p.protocol === "mailto:" ? p.href : null;
  } catch {
    return null;
  }
}

// trimURL drops the punctuation a sentence puts after a URL, and a closing
// bracket with no opening one in it.
export function trimURL(u: string): string {
  for (;;) {
    const last = u[u.length - 1];
    if (".,;:!?'\"".includes(last)) u = u.slice(0, -1);
    else if (last === ")" && (u.match(/\(/g)?.length ?? 0) < (u.match(/\)/g)?.length ?? 0)) u = u.slice(0, -1);
    else if (last === "]" && !u.includes("[")) u = u.slice(0, -1);
    else return u;
  }
}

// urlAtOffset is the plain URL in text that covers offset, or null.
export function urlAtOffset(text: string, offset: number): string | null {
  for (const m of text.matchAll(URL_RE)) {
    const u = trimURL(m[0]);
    if (offset >= m.index! && offset < m.index! + u.length) return u;
  }
  return null;
}

// PAINT_SHARE: while output floods in, a paint waits until the time since
// the last one is (PAINT_SHARE - 1) times what that one took, so painting
// takes at most 1/PAINT_SHARE of the main thread and parsing the rest.
// MAX_GAP caps the wait (ms). A paint after a quiet spell (an echo, a
// prompt) never waits.
const PAINT_SHARE = 4;
// REDRAW_WAIT, REDRAW_QUIET: after a resize, paints wait for the program's
// redraw (see awaitRedraw), at most REDRAW_WAIT ms, and until its output
// has paused for REDRAW_QUIET ms, so a redraw written in pieces shows whole.
const REDRAW_WAIT = 200;
const REDRAW_QUIET = 16;
const MAX_GAP = 100;

interface Input {
  positionTextarea(): void;
  syncInputPosition(): void;
  encodeKey(k: { key: string; ctrlKey: boolean; altKey: boolean; shiftKey: boolean; metaKey: boolean }): string | null;
  sendPaste(text: string): void;
}

export class TermWidget {
  private el?: HTMLElement;
  private term?: WTerm;
  private core?: GhosttyCore;
  private ready?: Promise<void>;
  private pending: { b: Uint8Array; done?: () => void }[] = [];
  private dataCb?: (s: string) => void;
  private resizeCb?: (cols: number, rows: number) => void;
  private clipCb?: (text: string) => void;
  private wheel = new WheelReporter();
  private fixed = new Set<string>(); // keys sent here: their key-up isn't wterm's either
  private paceTimer = 0;
  private awaiting = false; // a resize's redraw is due: paints wait (awaitRedraw)
  private held = false; // a paint was asked for while awaiting
  private redrawCap = 0;
  private redrawQuiet = 0;
  private kick?: () => void; // asks for a paint (pace's)
  private remainder = -1; // px under the last row, kept empty (leaveRemainder)
  private pinned = true; // the view is at the bottom (notePinned)
  private fitHeight = 0; // the box's height at the last fit
  private placeholders = new Placeholders(); // kitty's Unicode image placeholders
  private disposed = false;
  private colors: Palette = termPalette();

  constructor(private isAppKey: AppKeyFilter) {}

  open(el: HTMLElement) {
    this.el = el;
    const s = el.style;
    s.setProperty("--term-font-family", FONT);
    s.setProperty("--term-font-size", "13px");
    s.setProperty("--term-line-height", "1.15");
    this.paintColors();
    // Caught on the way down, before wterm's own handlers.
    el.addEventListener("keydown", (e) => this.onKey(e), true);
    el.addEventListener(
      "keyup",
      (e) => {
        if (this.fixed.delete(e.code)) e.stopPropagation();
      },
      true,
    );
    el.addEventListener("paste", (e) => this.onPaste(e), true);
    el.addEventListener("wheel", (e) => this.onWheel(e), { capture: true, passive: false });
    el.addEventListener("click", (e) => this.onClick(e), true);
    el.addEventListener("scroll", () => this.notePinned(), { passive: true });
    el.addEventListener("auxclick", (e) => (e.target as Element).closest?.(".term-link") && e.preventDefault(), true);
    this.ready = this.start(el).catch((e) => console.error("terminal failed to start", e));
  }

  private async start(el: HTMLElement) {
    const core = await GhosttyCore.load({ scrollbackLines: 10000 }); // rexattach.History: what an attach paints
    if (this.disposed) return core.dispose();
    const term = new WTerm(el, {
      core,
      autoResize: false, // the host fits the pane on screen, once its box settles (host.ts)
      cursorBlink: true,
      onData: (d) => this.dataCb?.(d),
      onBinary: (b) => this.dataCb?.(Array.from(b, (c) => String.fromCharCode(c)).join("")),
      onResize: (c, r) => this.resizeCb?.(c, r),
      onClipboardWrite: (t) => this.clipCb?.(t),
    });
    quiet(core, term);
    await term.init();
    // wterm moves its input textarea to the cursor only on keys and while
    // composing, and the textarea counts in the scroll height: after a
    // clear that drops the history, it's left far below the screen, and
    // with an image on screen (wterm then scrolls to the scroll height) the
    // terminal shows only empty space. Moved after every paint, it's never
    // stale (and IME text starts at the cursor).
    const input = this.inputOf(term);
    if (input?.positionTextarea) input.syncInputPosition = () => input.positionTextarea();
    this.pace(term);
    if (this.disposed) {
      term.destroy();
      return core.dispose();
    }
    this.core = core;
    this.term = term;
    this.paintColors();
    this.fit();
    for (const { b, done } of this.pending.splice(0)) {
      term.write(b);
      done?.();
    }
  }

  // pace spaces out paints while output floods in (PAINT_SHARE). wterm
  // paints on every animation frame that follows a write, and its DOM
  // renderer's paint costs the same however much was written: about 2 ms
  // of row building and layout for a screen of ASCII, 8 ms with CJK or
  // emoji (the browser's font fallback). Parsing is cheap (Ghostty's core
  // takes 5 MB in 40 ms), so during a `cat` of 5 MB painting every frame
  // took 41 % of the main thread, and throughput was a third lower than
  // xterm.js's. Native terminals do the same: Ghostty parses on its own
  // thread, kitty has a repaint delay.
  private pace(term: WTerm) {
    const t = term as unknown as { _scheduleRender(): void; _renderFrame(f: unknown): void; _finishRender(): void };
    if (typeof t._scheduleRender !== "function" || typeof t._renderFrame !== "function" || typeof t._finishRender !== "function") return;
    const schedule = t._scheduleRender.bind(t);
    const render = t._renderFrame.bind(t);
    const finish = t._finishRender.bind(t);
    let start = 0;
    let cost = 0; // the last paint, ms (row building, layout and the rest of its frame)
    let end = 0;
    t._renderFrame = (f) => {
      start = performance.now();
      render(f);
    };
    t._finishRender = () => {
      finish();
      this.drawPlaceholders();
      this.notePinned();
      if (start) {
        end = performance.now();
        cost = end - start;
        start = 0;
      }
    };
    this.kick = () => t._scheduleRender();
    t._scheduleRender = () => {
      if (this.awaiting) {
        this.held = true;
        return;
      }
      if (this.paceTimer) return; // a paint is already due
      const wait = Math.min(MAX_GAP, (PAINT_SHARE - 1) * cost) - (performance.now() - end);
      if (wait <= 0) return schedule();
      this.paceTimer = window.setTimeout(() => {
        this.paceTimer = 0;
        if (!this.disposed) schedule();
      }, wait);
    };
  }

  private input(): Input | undefined {
    return this.term && this.inputOf(this.term);
  }

  private inputOf(t: WTerm): Input | undefined {
    return (t as unknown as { input?: Input }).input;
  }

  // onPaste: a paste with no text (an image or a file on the clipboard)
  // reaches the program as an empty bracketed paste, as in xterm.js, kitty
  // and Ghostty. Claude Code takes that as the cue to read the image from
  // the clipboard itself; wterm would drop it.
  private onPaste(e: ClipboardEvent) {
    if (!(e.target instanceof HTMLTextAreaElement) || !this.el?.contains(e.target)) return;
    if (e.clipboardData?.getData("text")) return; // wterm's
    if (!e.clipboardData?.types.length) return; // nothing at all on it
    e.preventDefault();
    e.stopPropagation();
    if (this.core?.bracketedPaste()) this.dataCb?.("\x1b[200~\x1b[201~");
  }

  private onKey(e: KeyboardEvent) {
    if (!this.term || e.isComposing) return;
    // ⌘A selects the terminal's text, history too (not the page's).
    if (MAC && e.metaKey && !e.ctrlKey && !e.altKey && !e.shiftKey && e.key === "a") {
      e.preventDefault();
      e.stopPropagation();
      void this.term.selectAll();
      return;
    }
    if (this.isAppKey(e)) {
      e.stopPropagation(); // the app's, or macOS's (⌘C and ⌘V go to the Edit menu)
      return;
    }
    if (!MAC && e.ctrlKey && e.shiftKey && !e.altKey && !e.metaKey && (e.code === "KeyC" || e.code === "KeyV")) {
      // Copy and paste on Linux and Windows, as their terminals do: through
      // the system clipboard, which works in every web view. Ctrl+Shift+C
      // with nothing selected is the program's.
      const sel = e.code === "KeyC" ? this.term.getSelectionText() : null;
      if (e.code === "KeyC" && !sel) return;
      e.preventDefault();
      e.stopPropagation();
      if (sel) void Clipboard.SetText(sel);
      else void Clipboard.Text().then((t) => t && this.input()?.sendPaste(t));
      return;
    }
    const seq = this.keyFix(e);
    if (seq === null) return;
    e.preventDefault();
    e.stopPropagation();
    this.fixed.add(e.code);
    this.term.clearSelection();
    this.dataCb?.(seq);
  }

  // keyFix is what to send in place of wterm's encoding, or null:
  // - Option as Meta on a Mac: wterm sends ESC + the character macOS
  //   composes (ESC å for Option+A; in kitty mode its code point, CSI
  //   229;3u). This sends the key's own, encoded as wterm would.
  // - Shift+Enter without the kitty protocol: ESC CR, what Claude Code
  //   reads as a newline (wterm sends CSI 13;2u, which a plain shell prints).
  private keyFix(e: KeyboardEvent): string | null {
    if (e.metaKey) return null;
    const kitty = this.core?.kittyKeyboardFlags() ?? 0;
    if (e.key === "Enter" && e.shiftKey && !e.ctrlKey && !e.altKey) return kitty ? null : "\x1b\r";
    const k = KEYS[e.code];
    if (!MAC || !e.altKey || e.ctrlKey || !k) return null;
    return this.input()?.encodeKey({ key: k[e.shiftKey ? 1 : 0], ctrlKey: false, altKey: true, shiftKey: e.shiftKey, metaKey: false }) ?? null;
  }

  // onWheel: in a program that has the screen (the alternate screen, or
  // mouse tracking on), a report per line the wheel moved (wheel.ts):
  // wterm sends one per event, and nothing on the alternate screen without
  // mouse tracking, where native terminals send arrow keys. The main
  // screen's history is wterm's own to scroll.
  private onWheel(e: WheelEvent) {
    const c = this.core;
    if (!c || !this.term || !this.dataCb || e.shiftKey) return;
    const tracking = c.mouseTracking() !== 0;
    if (!tracking && !c.usingAltScreen()) return;
    if (tracking && c.mouseEncoding() !== "sgr") return; // the others: wterm's own
    const { cols, rows } = this.term;
    const { w, h } = this.cell();
    if (!(h > 0)) return;
    e.preventDefault();
    e.stopPropagation();
    const n = this.wheel.lines(e, h, rows);
    if (n === 0) return;
    if (tracking) {
      const r = this.grid().getBoundingClientRect();
      const col = Math.min(cols, Math.max(1, Math.floor((e.clientX - r.left) / w) + 1));
      const row = Math.min(rows, Math.max(1, Math.floor((e.clientY - r.top) / h) + 1));
      this.dataCb(this.wheel.reports(n, col, row, e));
    } else {
      this.dataCb(("\x1b" + (c.cursorKeysApp() ? "O" : "[") + (n < 0 ? "A" : "B")).repeat(Math.abs(n)));
    }
  }

  // grid is the element the rows are in: the live screen's top left is its
  // top left when scrolled to the bottom (where a program on the alternate
  // screen always is).
  private grid(): HTMLElement {
    const rows = this.el!.querySelectorAll<HTMLElement>(".term-row");
    return rows.length >= (this.term?.rows ?? 0) && rows.length > 0 ? rows[rows.length - (this.term?.rows ?? 1)] : this.el!;
  }

  // onClick opens a link with ⌘-click (Ctrl-click elsewhere) in the system
  // browser: an OSC 8 link, or a plain URL under the pointer.
  private onClick(e: MouseEvent) {
    if (!(MAC ? e.metaKey : e.ctrlKey) || e.button !== 0) return;
    const a = (e.target as Element).closest?.("a.term-link") as HTMLAnchorElement | null;
    const url = openable(a ? a.href : (this.urlAt(e.clientX, e.clientY) ?? ""));
    if (!a && !url) return;
    e.preventDefault(); // a link is never followed in the app's own page
    e.stopPropagation();
    if (url) void Browser.OpenURL(url);
  }

  // urlAt is the plain URL at a point on screen, or null.
  private urlAt(x: number, y: number): string | null {
    const r = document.caretRangeFromPoint?.(x, y);
    const row = r?.startContainer.parentElement?.closest(".term-row");
    if (!r || !row) return null;
    let off = 0;
    const w = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
    for (let n = w.nextNode(); n && n !== r.startContainer; n = w.nextNode()) off += n.textContent?.length ?? 0;
    return urlAtOffset(row.textContent ?? "", off + r.startOffset);
  }

  // cell is a character cell's size in CSS pixels (wterm measures it).
  private cell(): { w: number; h: number } {
    const t = this.term as unknown as { _charWidth?: number; _rowHeight?: number } | undefined;
    return { w: t?._charWidth ?? 0, h: t?._rowHeight ?? 0 };
  }

  // cellSize is a cell's size in whole pixels, for Rex to answer programs
  // that ask for it (0, 0 before the terminal has measured).
  cellSize() {
    const { w, h } = this.cell();
    return { w: w > 0 ? Math.max(1, Math.round(w)) : 0, h: h > 0 ? Math.max(1, Math.round(h)) : 0 };
  }

  // text is what the screen shows, a line per row (for the test hook): the
  // live screen, as the program drew it.
  text(): string {
    const c = this.core;
    if (!c || !this.term) return "";
    const out: string[] = [];
    for (let y = 0; y < c.getRows(); y++) {
      let line = "";
      for (let x = 0; x < c.getCols(); x++) {
        const cell = c.getCell(y, x);
        if (cell.width === 0) continue; // the second half of a wide character
        line += cell.chars ?? (cell.char ? String.fromCodePoint(cell.char) : " ");
      }
      out.push(line.trimEnd());
    }
    return out.join("\n").replace(/\n+$/, "");
  }

  write(b: Uint8Array, done?: () => void) {
    this.placeholders.feed(b);
    if (!this.term) {
      this.pending.push({ b, done });
      return;
    }
    this.term.write(b);
    if (this.awaiting && printable(b)) {
      clearTimeout(this.redrawQuiet);
      this.redrawQuiet = window.setTimeout(() => this.endRedraw(), REDRAW_QUIET);
    }
    done?.();
  }

  // awaitRedraw holds paints after a resize until the program has redrawn,
  // as kitty does. A shell that marks its prompt (OSC 133, as fish does)
  // has its prompt cleared by the terminal on a resize, and redraws it
  // when it gets the new size, 50 ms later for fish with a git prompt: in
  // between the prompt line was blank, a flicker on every resize. Claude
  // Code redraws its whole screen the same way. The redraw is the first
  // output with text in it (a shell's first reply can be modes only);
  // one that never comes ends the wait at REDRAW_WAIT.
  private awaitRedraw() {
    this.awaiting = true;
    // The resize asked for a paint already: it waits too.
    (this.term as unknown as { _cancelScheduledRender?(): void } | undefined)?._cancelScheduledRender?.();
    if (this.paceTimer) {
      clearTimeout(this.paceTimer);
      this.paceTimer = 0;
    }
    this.held = true;
    clearTimeout(this.redrawCap);
    clearTimeout(this.redrawQuiet);
    this.redrawCap = window.setTimeout(() => this.endRedraw(), REDRAW_WAIT);
  }

  private endRedraw() {
    clearTimeout(this.redrawCap);
    clearTimeout(this.redrawQuiet);
    this.awaiting = false;
    if (this.held && !this.disposed) {
      this.held = false;
      this.kick?.();
    }
  }

  // drawPlaceholders draws the images that Unicode placeholders on screen
  // stand for. It never breaks a paint.
  private drawPlaceholders() {
    const t = this.term as unknown as
      | {
          _charWidth?: number;
          _rowHeight?: number;
          renderer?: { _scrollbackRowEls?: HTMLElement[]; _scrollbackKeys?: number[]; _renderedScrollbackCount?: number; _renderedDiscardedCount?: number };
        }
      | undefined;
    const core = this.core;
    const grid = this.el?.querySelector(".term-grid");
    if (!t || !core || !grid) return;
    try {
      const lines: Line[] = [];
      // History's rows on screen (wterm makes only those), oldest first:
      // key k is history's line k - discarded, counted from the oldest.
      const r = t.renderer;
      const els = r?._scrollbackRowEls ?? [];
      const keys = r?._scrollbackKeys ?? [];
      const count = r?._renderedScrollbackCount ?? 0;
      const discarded = r?._renderedDiscardedCount ?? 0;
      els.forEach((el, i) => {
        const offset = count - 1 - (keys[i] - discarded); // from the newest
        if (keys[i] === undefined || offset < 0) return;
        lines.push({ el, key: "h" + keys[i], cols: core.getScrollbackLineLen(offset), cell: (c) => core.getScrollbackCell(offset, c) });
      });
      let row = 0;
      for (const e of grid.children) {
        if (e.className !== "term-row") continue;
        const rr = row++;
        lines.push({ el: e as HTMLElement, key: "s" + rr, cols: core.getCols(), cell: (c) => core.getCell(rr, c) });
      }
      this.placeholders.update(core, grid, lines, t._charWidth ?? 0, t._rowHeight ?? 0, this.cellSize(), this.colors.background);
    } catch (e) {
      console.error("image placeholders", e);
    }
  }

  onData(cb: (s: string) => void) {
    this.dataCb = cb;
  }

  onResize(cb: (cols: number, rows: number) => void) {
    this.resizeCb = cb;
  }

  // onClipboard is a program's OSC 52 copy; the host decides whether it
  // reaches the clipboard.
  onClipboard(cb: (text: string) => void) {
    this.clipCb = cb;
  }

  // find highlights query's matches, history too; "" clears them. next and
  // prev move to the next and previous match.
  find(query: string, caseSensitive = false) {
    if (query) this.term?.search(query, { caseSensitive });
    else this.term?.clearSearch();
  }

  findNext() {
    return this.term?.findNext() ?? false;
  }

  findPrevious() {
    return this.term?.findPrevious() ?? false;
  }

  onFind(cb: (count: number, active: number, searching: boolean) => void) {
    void this.ready?.then(() => {
      if (this.term) this.term.onSearchChange = (s) => cb(s.count, s.activeIndex, s.searching);
    });
  }

  fit() {
    if (!this.term || !this.el?.clientWidth || !this.el.clientHeight) return; // hidden: no size
    // At the bottom before the box changed size stays at the bottom: by now
    // the box has its new height, so wterm, measuring, would think a
    // shorter box was scrolled up into history and stop following output.
    const pinned = this.pinned;
    const { cols, rows } = this.term;
    try {
      this.term.fit();
    } catch {
      /* hidden: no size */
    }
    if (this.term.cols !== cols || this.term.rows !== rows) this.awaitRedraw();
    this.leaveRemainder();
    this.fitHeight = this.el.clientHeight;
    if (pinned) {
      const t = this.term as unknown as { _shouldScrollToBottom?: boolean; _scrollToBottom?(): void; _scheduleRender?(): void };
      t._shouldScrollToBottom = true;
      t._scrollToBottom?.();
      t._scheduleRender?.();
    }
  }

  // holdBottom keeps a terminal that follows output at the bottom of its
  // box while the box changes size, until the fit (TermHost waits for the
  // size to settle). The rows stay as they were, so the box would show
  // them from the top: shrinking it hid the bottom rows, the prompt
  // among them, and the fit then moved everything up at once, which
  // flickered. The space under the last row takes the size the fit will
  // give it, so the fit moves nothing. Called from a ResizeObserver: before
  // the frame is painted.
  holdBottom() {
    const el = this.el;
    if (!el || !this.pinned || el.clientHeight === this.fitHeight) return;
    const t = this.term as unknown as { _measureGridSize?(): { rows: number } | null } | undefined;
    const rows = t?._measureGridSize?.()?.rows;
    if (rows) this.leaveRemainder(rows);
    el.scrollTop = el.scrollHeight;
  }

  // notePinned records whether the view is at the bottom (following
  // output), after a paint or a scroll, while the box has a settled size.
  private notePinned() {
    const el = this.el;
    if (!el?.clientHeight || el.clientHeight !== this.fitHeight) return; // resizing: wait for the fit
    this.pinned = el.scrollHeight - el.scrollTop - el.clientHeight < 5;
  }

  // leaveRemainder keeps the height under the last row empty, as native
  // terminals do. wterm scrolls the screen to the bottom of its box, so the
  // part of a row left over would show the last line of history above the
  // screen: on the alternate screen, text from before the program started.
  // wterm's keyboard inset (for phones' on-screen keyboards) is a spacer
  // under the rows that its scrolling counts.
  // rows: the rows the box will have (holdBottom), else the ones it has.
  private leaveRemainder(rows?: number) {
    const t = this.term as unknown as
      | { rows: number; _rowHeight?: number; _setKeyboardInset?(px: number): void; _isScrolledToBottom?(): boolean; _scrollToBottom?(): void }
      | undefined;
    if (!t?._setKeyboardInset || !t._rowHeight || !this.el?.clientHeight) return;
    const px = Math.max(0, Math.floor(this.el.clientHeight - (rows ?? t.rows) * t._rowHeight));
    if (px === this.remainder) return;
    const bottom = t._isScrolledToBottom?.() ?? true;
    t._setKeyboardInset(px);
    this.remainder = px;
    if (bottom) t._scrollToBottom?.();
  }

  size() {
    return { cols: this.term?.cols ?? 80, rows: this.term?.rows ?? 24 };
  }

  // setColors changes the terminal's colors, on screen at once: what's
  // drawn in the default colors and the 16 named ones (a program's own
  // RGB colors stay as it drew them).
  setColors(p: Palette) {
    this.colors = p;
    this.paintColors(); // and wterm paints again
  }

  private paintColors() {
    const p = this.colors;
    const s = this.el?.style;
    if (!s) return;
    s.setProperty("--term-bg", p.background);
    s.setProperty("--term-fg", p.foreground);
    s.setProperty("--term-cursor", p.cursor);
    s.setProperty("--term-selection-bg", p.selectionBackground);
    ANSI.forEach((k, i) => s.setProperty(`--term-color-${i}`, p[k]));
    this.term?.setThemeColors({
      foreground: hex(p.foreground),
      background: hex(p.background),
      cursor: hex(p.cursor),
      palette: ANSI.map((k) => hex(p[k])),
    });
  }

  // whenReady resolves once the terminal is up (its core loaded, its font
  // measured), or failed to start.
  whenReady(): Promise<void> {
    return this.ready ?? Promise.resolve();
  }

  focus() {
    if (this.term) this.term.focus();
    else void this.ready?.then(() => this.term?.focus());
  }

  dispose() {
    this.disposed = true;
    clearTimeout(this.paceTimer);
    clearTimeout(this.redrawCap);
    clearTimeout(this.redrawQuiet);
    this.placeholders.dispose();
    this.term?.destroy();
    this.core?.dispose(); // wterm leaves a core it was given to its owner
    this.term = this.core = undefined;
  }
}

const utf8 = new TextDecoder();

// printable: the bytes hold text, not only control sequences (modes, a
// title, the cursor moving). A sequence split across writes may count as
// text; that ends a wait early, never late.
function printable(b: Uint8Array): boolean {
  const s = utf8
    .decode(b)
    .replace(/\x1b\][^\x07\x1b]*(\x07|\x1b\\)?/g, "") // OSC
    .replace(/\x1b[P^_][\s\S]*?(\x1b\\|$)/g, "") // DCS, PM, APC
    .replace(/\x1b\[[0-?]*[ -/]*[@-~]/g, "") // CSI
    .replace(/\x1b[\s\S]?/g, ""); // the rest
  return /[^\x00-\x1f\x7f]/.test(s);
}
