// Wheel scrolling for a program that reads the mouse (Claude Code's
// fullscreen renderer, less, vim with mouse=a): xterm.js sends one wheel
// report per wheel event, whatever its size, and damps small trackpad
// deltas to 30%, so a swipe that would scroll a shell's scrollback a page
// moves such a program a few lines. Native terminals (kitty, Ghostty) send
// a report per line scrolled; this does the same.

// SGR mouse buttons: 64 is wheel up, 65 wheel down; modifiers add 4
// (shift), 8 (alt/meta) and 16 (ctrl).
const WHEEL_UP = 64;
const WHEEL_DOWN = 65;

// MAX_REPORTS caps one event's reports (a hard flick on a fast trackpad).
const MAX_REPORTS = 40;

export type WheelLike = { deltaY: number; deltaMode: number; altKey?: boolean; ctrlKey?: boolean; metaKey?: boolean };

export class WheelReporter {
  private partial = 0; // the fraction of a line carried to the next event

  // lines is how many lines e scrolls (negative: up), carrying fractions.
  lines(e: WheelLike, cellHeight: number, rows: number): number {
    let d = e.deltaY;
    if (e.deltaMode === 1) {
      // DOM_DELTA_LINE: already lines
    } else if (e.deltaMode === 2) {
      d *= rows; // DOM_DELTA_PAGE
    } else {
      if (!(cellHeight > 0)) return 0;
      d /= cellHeight; // DOM_DELTA_PIXEL
    }
    if (Math.sign(d) !== Math.sign(this.partial)) this.partial = 0; // turned around
    this.partial += d;
    const n = Math.trunc(this.partial);
    this.partial -= n;
    return Math.max(-MAX_REPORTS, Math.min(MAX_REPORTS, n));
  }

  // reports is the SGR wheel reports for lines, at cell col, row (1-based).
  reports(lines: number, col: number, row: number, e: WheelLike): string {
    if (lines === 0) return "";
    const mods = (e.altKey || e.metaKey ? 8 : 0) + (e.ctrlKey ? 16 : 0);
    const one = `\x1b[<${(lines < 0 ? WHEEL_UP : WHEEL_DOWN) + mods};${col};${row}M`;
    return one.repeat(Math.abs(lines));
  }
}

// namesSGR says whether a DECSET/DECRST's params include 1006, SGR mouse
// encoding (the one these reports use).
export function namesSGR(params: (number | number[])[]): boolean {
  return params.some((p) => p === 1006);
}
