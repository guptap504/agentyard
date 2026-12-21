// placeholders.ts draws kitty's Unicode placeholders, which wterm's renderer
// leaves as text. A program (mdfried, ratatui-image, kitten icat
// --unicode-placeholder, tmux-friendly image tools) sends an image once with
// a virtual placement (U=1), then prints U+10EEEE where it should show: each
// cell's foreground color is the image's id (its low 24 bits), its underline
// color the placement's id, and up to three diacritics give the cell's row,
// column and the id's high byte. Cells without them carry on from the cell
// on their left. Ghostty's core keeps the image; this draws its slices over
// the cells, on a layer in wterm's grid.
// https://sw.kovidgoyal.net/kitty/graphics-protocol/#unicode-placeholders
import type { GhosttyCore } from "@wterm/ghostty";

const PLACEHOLDER = 0x10eeee;

// DIACRITICS is kitty's rowcolumn-diacritics.txt: the diacritic for 0, 1, 2…
const DIACRITICS = [
  0x0305, 0x030D, 0x030E, 0x0310, 0x0312, 0x033D, 0x033E, 0x033F, 0x0346, 0x034A, 0x034B, 0x034C,
  0x0350, 0x0351, 0x0352, 0x0357, 0x035B, 0x0363, 0x0364, 0x0365, 0x0366, 0x0367, 0x0368, 0x0369,
  0x036A, 0x036B, 0x036C, 0x036D, 0x036E, 0x036F, 0x0483, 0x0484, 0x0485, 0x0486, 0x0487, 0x0592,
  0x0593, 0x0594, 0x0595, 0x0597, 0x0598, 0x0599, 0x059C, 0x059D, 0x059E, 0x059F, 0x05A0, 0x05A1,
  0x05A8, 0x05A9, 0x05AB, 0x05AC, 0x05AF, 0x05C4, 0x0610, 0x0611, 0x0612, 0x0613, 0x0614, 0x0615,
  0x0616, 0x0617, 0x0657, 0x0658, 0x0659, 0x065A, 0x065B, 0x065D, 0x065E, 0x06D6, 0x06D7, 0x06D8,
  0x06D9, 0x06DA, 0x06DB, 0x06DC, 0x06DF, 0x06E0, 0x06E1, 0x06E2, 0x06E4, 0x06E7, 0x06E8, 0x06EB,
  0x06EC, 0x0730, 0x0732, 0x0733, 0x0735, 0x0736, 0x073A, 0x073D, 0x073F, 0x0740, 0x0741, 0x0743,
  0x0745, 0x0747, 0x0749, 0x074A, 0x07EB, 0x07EC, 0x07ED, 0x07EE, 0x07EF, 0x07F0, 0x07F1, 0x07F3,
  0x0816, 0x0817, 0x0818, 0x0819, 0x081B, 0x081C, 0x081D, 0x081E, 0x081F, 0x0820, 0x0821, 0x0822,
  0x0823, 0x0825, 0x0826, 0x0827, 0x0829, 0x082A, 0x082B, 0x082C, 0x082D, 0x0951, 0x0953, 0x0954,
  0x0F82, 0x0F83, 0x0F86, 0x0F87, 0x135D, 0x135E, 0x135F, 0x17DD, 0x193A, 0x1A17, 0x1A75, 0x1A76,
  0x1A77, 0x1A78, 0x1A79, 0x1A7A, 0x1A7B, 0x1A7C, 0x1B6B, 0x1B6D, 0x1B6E, 0x1B6F, 0x1B70, 0x1B71,
  0x1B72, 0x1B73, 0x1CD0, 0x1CD1, 0x1CD2, 0x1CDA, 0x1CDB, 0x1CE0, 0x1DC0, 0x1DC1, 0x1DC3, 0x1DC4,
  0x1DC5, 0x1DC6, 0x1DC7, 0x1DC8, 0x1DC9, 0x1DCB, 0x1DCC, 0x1DD1, 0x1DD2, 0x1DD3, 0x1DD4, 0x1DD5,
  0x1DD6, 0x1DD7, 0x1DD8, 0x1DD9, 0x1DDA, 0x1DDB, 0x1DDC, 0x1DDD, 0x1DDE, 0x1DDF, 0x1DE0, 0x1DE1,
  0x1DE2, 0x1DE3, 0x1DE4, 0x1DE5, 0x1DE6, 0x1DFE, 0x20D0, 0x20D1, 0x20D4, 0x20D5, 0x20D6, 0x20D7,
  0x20DB, 0x20DC, 0x20E1, 0x20E7, 0x20E9, 0x20F0, 0x2CEF, 0x2CF0, 0x2CF1, 0x2DE0, 0x2DE1, 0x2DE2,
  0x2DE3, 0x2DE4, 0x2DE5, 0x2DE6, 0x2DE7, 0x2DE8, 0x2DE9, 0x2DEA, 0x2DEB, 0x2DEC, 0x2DED, 0x2DEE,
  0x2DEF, 0x2DF0, 0x2DF1, 0x2DF2, 0x2DF3, 0x2DF4, 0x2DF5, 0x2DF6, 0x2DF7, 0x2DF8, 0x2DF9, 0x2DFA,
  0x2DFB, 0x2DFC, 0x2DFD, 0x2DFE, 0x2DFF, 0xA66F, 0xA67C, 0xA67D, 0xA6F0, 0xA6F1, 0xA8E0, 0xA8E1,
  0xA8E2, 0xA8E3, 0xA8E4, 0xA8E5, 0xA8E6, 0xA8E7, 0xA8E8, 0xA8E9, 0xA8EA, 0xA8EB, 0xA8EC, 0xA8ED,
  0xA8EE, 0xA8EF, 0xA8F0, 0xA8F1, 0xAAB0, 0xAAB2, 0xAAB3, 0xAAB7, 0xAAB8, 0xAABE, 0xAABF, 0xAAC1,
  0xFE20, 0xFE21, 0xFE22, 0xFE23, 0xFE24, 0xFE25, 0xFE26, 0x10A0F, 0x10A38, 0x1D185, 0x1D186,
  0x1D187, 0x1D188, 0x1D189, 0x1D1AA, 0x1D1AB, 0x1D1AC, 0x1D1AD, 0x1D242, 0x1D243, 0x1D244
];
const INDEX = new Map(DIACRITICS.map((c, i) => [c, i]));

const MAX_BOXES = 512; // virtual placements remembered (their size in cells)
const MAX_CONTROL = 512; // bytes of an APC's control data looked at

type Core = Pick<GhosttyCore, "getGraphicsState" | "getGraphicsImage">;
type Cell = ReturnType<GhosttyCore["getCell"]>;

// A Line is a row on screen: the screen's own, or one of history's.
export interface Line {
  el: HTMLElement; // its row in wterm's grid
  key: string; // stays the same while it's the same line
  cols: number;
  cell(col: number): Cell;
}

// A run is placeholder cells side by side on one line, showing one row of
// one placement, from column col on.
interface Run {
  line: Line;
  col: number; // the line's
  n: number;
  id: number;
  placement: number;
  imgRow: number; // the placement's
  imgCol: number;
  bg?: number;
}

// hideGlyphs makes a row's placeholder characters transparent. No font has
// U+10EEEE, so the browser draws a box a little wider than a cell: over a
// long run the boxes drift past the image (which is on the cell grid) and
// would show at its right. wterm builds a row's spans afresh when it
// changes, so this checks whether they're the ones it last saw.
const hidden = new WeakMap<HTMLElement, Element | null>();
function hideGlyphs(row: HTMLElement) {
  if (hidden.has(row) && hidden.get(row) === row.firstElementChild) return;
  for (const s of row.children) {
    const t = s.firstChild?.nodeValue;
    if (t && t.codePointAt(0) === PLACEHOLDER) (s as HTMLElement).style.color = "transparent";
  }
  hidden.set(row, row.firstElementChild);
}

export class Placeholders {
  private boxes = new Map<string, { cols: number; rows: number }>(); // "id:placement" → c and r from U=1
  private tail?: Uint8Array; // an APC cut off by the end of a chunk
  private layer?: HTMLDivElement;
  private canvases = new Map<string, HTMLCanvasElement>();
  private images = new Map<string, HTMLCanvasElement>(); // "id:version" → its pixels
  private read_ = new WeakMap<HTMLElement, { key: string; text: string; runs: Run[] }>(); // each row's runs, and the text they were read from
  private last = ""; // what's drawn

  // feed notes the size of each virtual placement in the program's output.
  feed(chunk: Uint8Array) {
    let b = chunk;
    if (this.tail) {
      b = new Uint8Array(this.tail.length + chunk.length);
      b.set(this.tail);
      b.set(chunk, this.tail.length);
      this.tail = undefined;
    }
    for (let i = b.indexOf(0x1b); i >= 0; i = b.indexOf(0x1b, i + 1)) {
      if (b.length - i < 3) {
        if (i + 1 >= b.length || b[i + 1] === 0x5f) this.tail = b.slice(i); // ESC or ESC _ at the end
        return;
      }
      if (b[i + 1] !== 0x5f || b[i + 2] !== 0x47) continue; // not ESC _ G
      let j = i + 3;
      const max = Math.min(b.length, j + MAX_CONTROL);
      while (j < max && b[j] !== 0x3b && b[j] !== 0x1b) j++; // to ";" (the payload) or the ST
      if (j === b.length) {
        if (j - i <= MAX_CONTROL) this.tail = b.slice(i); // goes on in the next chunk
        return;
      }
      if (j < max) this.control(String.fromCharCode(...b.subarray(i + 3, j)));
      i = j - 1;
    }
  }

  private control(s: string) {
    const kv: Record<string, string> = {};
    for (const p of s.split(",")) {
      const e = p.indexOf("=");
      if (e > 0) kv[p.slice(0, e)] = p.slice(e + 1);
    }
    if (kv.U !== "1" || !kv.i || (kv.a !== "p" && kv.a !== "T")) return;
    const key = `${Number(kv.i) >>> 0}:${Number(kv.p ?? 0) >>> 0}`;
    this.boxes.delete(key);
    this.boxes.set(key, { cols: Number(kv.c ?? 0) || 0, rows: Number(kv.r ?? 0) || 0 });
    if (this.boxes.size > MAX_BOXES) this.boxes.delete(this.boxes.keys().next().value!);
  }

  // update draws the placeholders on screen, after a paint. cw and ch are a
  // cell's size on screen (CSS px), cell its size in whole pixels (what Rex
  // and the program size images by).
  update(core: Core, grid: Element | null, lines: Line[], cw: number, ch: number, cell: { w: number; h: number }, bg: string) {
    if (!grid || !(cw > 0) || !(ch > 0)) return;
    const runs: Run[] = [];
    for (const line of lines) {
      const text = line.el.textContent ?? "";
      if (!text.includes("\u{10eeee}")) continue;
      let seen = this.read_.get(line.el);
      if (!seen || seen.key !== line.key || seen.text !== text) {
        seen = { key: line.key, text, runs: this.read(line) };
        this.read_.set(line.el, seen);
      }
      for (const u of seen.runs) u.line = line; // the line's cell reader is this paint's
      runs.push(...seen.runs);
      hideGlyphs(line.el);
    }
    if (!runs.length && !this.canvases.size) return;

    const state = core.getGraphicsState();
    const imgs = new Map((state?.images ?? []).map((d) => [d.imageId, d]));
    const dpr = window.devicePixelRatio || 1;
    const sig = `${state?.generation}|${cw}|${ch}|${dpr}|` + runs.map((u) => `${u.line.key},${u.line.el.offsetTop},${u.col},${u.n},${u.id},${u.placement},${u.imgRow},${u.imgCol},${u.bg}`).join(";");
    if (sig === this.last && this.layer?.parentElement === grid) return;
    this.last = sig;

    if (!this.layer) {
      this.layer = document.createElement("div");
      this.layer.className = "term-placeholders";
      this.layer.setAttribute("aria-hidden", "true");
    }
    if (this.layer.parentElement !== grid) grid.appendChild(this.layer); // wterm empties the grid on a resize

    const keep = new Set<string>();
    for (const u of runs) {
      const key = `${u.line.key}:${u.col}`;
      keep.add(key);
      let cv = this.canvases.get(key);
      if (!cv) {
        cv = document.createElement("canvas");
        this.layer.appendChild(cv);
        this.canvases.set(key, cv);
      }
      const w = u.n * cw;
      cv.style.left = `${u.line.el.offsetLeft + u.col * cw}px`;
      cv.style.top = `${u.line.el.offsetTop}px`;
      cv.style.width = `${w}px`;
      cv.style.height = `${ch}px`;
      cv.width = Math.max(1, Math.round(w * dpr));
      cv.height = Math.max(1, Math.round(ch * dpr));
      const g = cv.getContext("2d");
      if (!g) continue;
      g.setTransform(dpr, 0, 0, dpr, 0, 0);
      g.fillStyle = u.bg === undefined ? bg : "#" + u.bg.toString(16).padStart(6, "0"); // covers the placeholder glyphs
      g.fillRect(0, 0, w, ch);
      const d = imgs.get(u.id);
      const px = d && this.pixels(core, d.imageId, d.version);
      if (!d || !px) continue; // gone (a redraw from Rex keeps only text): just the background
      // The placement's box in cells: its c and r, else what the image
      // covers. The image fits the box, keeping its shape, centered.
      const box = this.boxes.get(`${u.id}:${u.placement}`) ?? (u.placement ? undefined : this.boxes.get(`${u.id}:0`));
      let cols = box?.cols || 0;
      let rws = box?.rows || 0;
      const pw = cell.w || cw;
      const ph = cell.h || ch;
      if (!cols && !rws) {
        cols = Math.ceil(d.width / pw);
        rws = Math.ceil(d.height / ph);
      } else if (!cols) cols = Math.max(1, Math.ceil((rws * ph * d.width) / d.height / pw));
      else if (!rws) rws = Math.max(1, Math.ceil((cols * pw * d.height) / d.width / ph));
      const bw = cols * cw;
      const bh = rws * ch;
      const s = Math.min(bw / d.width, bh / d.height);
      const dw = d.width * s;
      const dh = d.height * s;
      g.imageSmoothingEnabled = true;
      g.drawImage(px, (bw - dw) / 2 - u.imgCol * cw, (bh - dh) / 2 - u.imgRow * ch, dw, dh);
    }
    for (const [key, cv] of this.canvases) {
      if (keep.has(key)) continue;
      cv.remove();
      this.canvases.delete(key);
    }
    for (const key of this.images.keys()) {
      const [id, version] = key.split(":").map(Number);
      if (imgs.get(id)?.version !== version) this.images.delete(key);
    }
  }

  // read finds a line's runs, by kitty's rules: a cell without a row
  // diacritic carries on from the one on its left (same colors): its row,
  // the next column, its high byte; one without a column diacritic, the next
  // column if the row is the same.
  private read(line: Line): Run[] {
    const runs: Run[] = [];
    let prev: { rgb: number; placement: number; row: number; col: number; hi: number; c: number } | null = null;
    for (let c = 0; c < line.cols; c++) {
      const x = line.cell(c);
      if (x.char !== PLACEHOLDER) {
        prev = null;
        continue;
      }
      const marks = x.chars ? Array.from(x.chars.slice(2), (m) => INDEX.get(m.codePointAt(0)!) ?? -1) : [];
      const rgb = x.fgRgb ?? 0;
      const placement = x.underlineRgb ?? 0;
      const left = prev && prev.c === c - 1 && prev.rgb === rgb && prev.placement === placement ? prev : null;
      let row = marks[0] ?? -1;
      let col = marks[1] ?? -1;
      let hi = marks[2] ?? -1;
      if (row < 0 && left) row = left.row;
      if (col < 0 && left && left.row === row) col = left.col + 1;
      if (hi < 0 && left && left.row === row && left.col === col - 1) hi = left.hi;
      row = Math.max(row, 0);
      col = Math.max(col, 0);
      hi = Math.max(hi, 0) & 0xff;
      const id = ((hi << 24) | rgb) >>> 0;
      const run = runs[runs.length - 1];
      if (run && run.id === id && run.placement === placement && run.imgRow === row && run.col + run.n === c && run.imgCol + run.n === col) run.n++;
      else runs.push({ line, col: c, n: 1, id, placement, imgRow: row, imgCol: col, bg: x.bgRgb });
      prev = { rgb, placement, row, col, hi, c };
    }
    return runs;
  }

  private pixels(core: Core, id: number, version: number) {
    const key = `${id}:${version}`;
    let cv = this.images.get(key);
    if (cv) return cv;
    const data = core.getGraphicsImage(id, version);
    if (!data || !data.width || !data.height) return null;
    cv = document.createElement("canvas");
    cv.width = data.width;
    cv.height = data.height;
    const rgba = new Uint8ClampedArray(data.rgba.buffer as ArrayBuffer, data.rgba.byteOffset, data.rgba.byteLength);
    cv.getContext("2d")?.putImageData(new ImageData(rgba, data.width, data.height), 0, 0);
    this.images.set(key, cv);
    return cv;
  }

  dispose() {
    this.layer?.remove();
    this.canvases.clear();
    this.images.clear();
  }
}
