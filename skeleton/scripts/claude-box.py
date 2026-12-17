#!/usr/bin/env python3
"""claude-box.py: read Claude Code's input box from a Rex VT capture (P2 spike).

usage: rex block call -s S -b B format '{"format":"vt","extra_cursor":true}' | jq -r .content \
         | claude-box.py ROWS

Prints one line and exits:
  empty                 box is one line, "❯\u00a0" then nothing (or only dim/grey hint text), cursor on it at col 3
  text<TAB><content>    something is typed (or a "[Pasted text #N]" chip, or a "/" or "@" menu prefix)
  none<TAB><reason>     no input box on screen: a dialog (permission, question, trust, menu) has replaced it
Exit 0 only for "empty".

What the screen looks like (Claude Code 2.1.351, fullscreen/alternate-screen TUI, observed):
  ────────────────────  full-width rule (U+2500)            <- box top
  ❯ <input line 1>       prompt glyph U+276F, then a NO-BREAK SPACE in text captures (a plain space in vt), typed text fg white
    <input line 2..>     continuation lines indented 2
  ────────────────────  full-width rule                     <- box bottom
    ⏸ manual mode on · ? for shortcuts                      <- footer (mode, hints, "ctrl+c again to exit", …)
Dialogs (permission, AskUserQuestion, trust) draw ONE rule above themselves and no box under it.
"""
import re
import sys

CSI = re.compile(r"\x1b\[([0-9;?]*)([A-Za-z@])")
OSC = re.compile(r"\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)")


def parse_line(raw):
    """Return [(char, faint)] for one VT line; faint = dim or grey (hint/placeholder) foreground."""
    raw = OSC.sub("", raw).replace("\r", "")
    out, faint, pos = [], False, 0
    for m in CSI.finditer(raw + "\x1b[0m"):
        for ch in raw[pos:m.start()]:
            out.append((ch, faint))
        pos = m.end()
        params, cmd = m.group(1), m.group(2)
        if cmd == "C":
            out.extend([(" ", faint)] * int(params or 1))
        elif cmd == "m":
            ps = [int(p) if p.isdigit() else 0 for p in (params or "0").split(";")]
            i = 0
            while i < len(ps):
                p = ps[i]
                if p in (0, 22, 39):
                    faint = False
                elif p == 2:
                    faint = True
                elif p == 38 and i + 1 < len(ps) and ps[i + 1] == 2 and i + 4 < len(ps):
                    r, g, b = ps[i + 2:i + 5]
                    faint = max(r, g, b) - min(r, g, b) < 16 and max(r, g, b) < 200  # grey, not white
                    i += 4
                elif p == 38 and i + 1 < len(ps) and ps[i + 1] == 5 and i + 2 < len(ps):
                    faint = 240 <= ps[i + 2] <= 250 or ps[i + 2] == 8
                    i += 2
                elif p == 90:
                    faint = True
                i += 1
    return out


def main():
    rows = int(sys.argv[1])
    data = sys.stdin.read()
    cur = re.search(r"\x1b\[(\d+);(\d+)H\s*$", data)
    crow, ccol = (int(cur.group(1)), int(cur.group(2))) if cur else (0, 0)
    if cur:
        data = data[:cur.start()]
    lines = data.split("\n")
    lines = lines[-rows:] if len(lines) >= rows else lines
    cells = [parse_line(l) for l in lines]
    text = ["".join(c for c, _ in l).rstrip() for l in cells]
    rules = [i for i, t in enumerate(text) if len(t) >= 20 and set(t) == {"─"}]
    if len(rules) < 2:
        print("none\tno input box (dialog or menu up)"); return 1
    top, bot = rules[-2], rules[-1]
    box = list(range(top + 1, bot))
    if not box or not re.match("❯[ \u00a0]|❯$", text[box[0]]):
        print("none\tlast two rules don't frame the prompt"); return 1
    # anything after the rules that isn't footer-like? a dialog under the box would show more rules or a ❯ list
    if any("❯" in text[i] for i in range(bot + 1, len(text))):
        print("none\tmenu/selection list below the box"); return 1
    if len(box) > 1:
        print("text\t" + " / ".join(text[i] for i in box)); return 1
    first = cells[box[0]][2:]  # after "❯\u00a0"
    typed = "".join(c for c, f in first if not f).strip()
    hint = "".join(c for c, f in first if f).strip()
    if typed:
        print("text\t" + text[box[0]][2:].strip()); return 1
    row1 = len(lines) - rows + 1 if len(lines) > rows else 1  # screen row of lines[0] (1-based)
    if crow and (crow != box[0] + row1 or ccol != 3):
        # cursor elsewhere: Claude is mid-redraw, or focus left the input
        print(f"none\tcursor {crow};{ccol} not at the prompt start (box row {box[0] + row1})"); return 1
    print("empty" + (f"\t(hint: {hint})" if hint else "")); return 0


if __name__ == "__main__":
    sys.exit(main())
