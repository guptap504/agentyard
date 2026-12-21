#!/usr/bin/env python3
"""P18 program side: what a modern-terminal program sends, run in the
app's terminal. Results go to $P18_OUT (default ./out)."""
import base64, os, struct, sys, termios, time, tty, zlib, select

OUT = os.environ.get("P18_OUT", os.path.expanduser("~/.agentyard-spike/p18/out"))
w = sys.stdout.write

def png(wd, ht, rgb):
    raw = b"".join(b"\x00" + bytes(rgb) * wd for _ in range(ht))
    def chunk(t, d):
        c = struct.pack(">I", len(d)) + t + d
        return c + struct.pack(">I", zlib.crc32(t + d) & 0xFFFFFFFF)
    return b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", wd, ht, 8, 2, 0, 0, 0)) + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b"")

def keys(flags, secs):
    """Turn on kitty keyboard flags, read raw input, write it as hex."""
    fd = sys.stdin.fileno(); old = termios.tcgetattr(fd)
    w(f"\x1b[>{flags}u"); sys.stdout.flush()
    tty.setraw(fd); got = b""; end = time.time() + secs
    try:
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.05)
            if r: got += os.read(fd, 1024)
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        w("\x1b[<u"); sys.stdout.flush()
    open(f"{OUT}/keys-{flags}.txt", "w").write(got.hex(" ") + "\n" + repr(got) + "\n")
    w(f"KEYS-DONE {len(got)}\r\n")

def img():
    """A 64x32 red PNG by the kitty graphics protocol (direct, chunked)."""
    data = base64.b64encode(png(64, 32, (230, 60, 60))).decode()
    parts = [data[i:i + 4096] for i in range(0, len(data), 4096)]
    for i, p in enumerate(parts):
        m = 1 if i < len(parts) - 1 else 0
        ctl = f"a=T,f=100,i=7,q=2,m={m}" if i == 0 else f"m={m}"
        w(f"\x1b_G{ctl};{p}\x1b\\")
    w("\r\nIMG-DONE\r\n")

def link():
    w("\x1b]8;;https://example.com/p18\x1b\\P18LINK\x1b]8;;\x1b\\ and https://example.org/plain\r\nLINK-DONE\r\n")

def osc52():
    w("\x1b]52;c;" + base64.b64encode(b"p18 clipboard").decode() + "\x07OSC52-DONE\r\n")

def styles():
    w("\x1b[4:3mcurly\x1b[0m \x1b[4:3;58:2::255:0:0mred-curly\x1b[0m \x1b[21mdouble\x1b[0m \x1b[9mstrike\x1b[0m "
      "👩‍👩‍👧 🇮🇳 नमस्ते e\u0301\r\nSTYLES-DONE\r\n")

def sync():
    """Synchronized output: a frame drawn in pieces inside 2026."""
    for n in range(50):
        w("\x1b[?2026h\x1b[H\x1b[2J")
        for r in range(20): w(f"frame {n:03d} row {r:02d} " + "#" * 60 + "\r\n")
        w("\x1b[?2026l"); sys.stdout.flush(); time.sleep(0.02)
    w("SYNC-DONE\r\n")

def mouse(secs=3.0, alt=True):
    """Alternate screen with SGR mouse tracking on (as Claude Code, vim, less --mouse): record the reports."""
    fd = sys.stdin.fileno(); old = termios.tcgetattr(fd)
    w("\x1b[?1049h\x1b[?1000h\x1b[?1006h" + "\r\n".join(f"line {i}" for i in range(30))); sys.stdout.flush()
    tty.setraw(fd); got = b""; end = time.time() + secs
    try:
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.05)
            if r: got += os.read(fd, 1024)
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        w("\x1b[?1006l\x1b[?1000l\x1b[?1049l"); sys.stdout.flush()
    open(f"{OUT}/mouse.txt", "w").write(repr(got) + "\n")
    w("MOUSE-DONE\r\n")

def altnomouse(secs=3.0):
    """Alternate screen, no mouse tracking (less without --mouse): the wheel should come as arrow keys."""
    fd = sys.stdin.fileno(); old = termios.tcgetattr(fd)
    w("\x1b[?1049h" + "\r\n".join(f"line {i}" for i in range(30))); sys.stdout.flush()
    tty.setraw(fd); got = b""; end = time.time() + secs
    try:
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.05)
            if r: got += os.read(fd, 1024)
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
        w("\x1b[?1049l"); sys.stdout.flush()
    open(f"{OUT}/altnomouse.txt", "w").write(repr(got) + "\n")
    w("ALT-DONE\r\n")

def winsize():
    """Ask for the window's size in pixels (CSI 14 t) and a cell's (CSI 16 t): Rex answers, the app must not."""
    fd = sys.stdin.fileno(); old = termios.tcgetattr(fd); tty.setraw(fd)
    try:
        os.write(1, b"\x1b[14t\x1b[16t"); got = b""; end = time.time() + 1.5
        while time.time() < end:
            r, _, _ = select.select([fd], [], [], 0.05)
            if r: got += os.read(fd, 1024)
    finally:
        termios.tcsetattr(fd, termios.TCSADRAIN, old)
    open(f"{OUT}/winsize.txt", "w").write(repr(got) + "\n")
    w("WINSIZE-DONE\r\n")

cmd = sys.argv[1]
if cmd == "keys": keys(int(sys.argv[2]), float(sys.argv[3]))
else: globals()[cmd]()
sys.stdout.flush()
