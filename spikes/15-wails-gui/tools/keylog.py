# keylog.py <logfile> [kitty]: a program that records the exact bytes each
# key sends. With "kitty" it turns on the kitty keyboard protocol (flags 1,
# disambiguate) as Claude Code does, and bracketed paste.
import os, sys, termios, tty
log = open(sys.argv[1], "a", buffering=1)
kitty = len(sys.argv) > 2 and sys.argv[2] == "kitty"
fd = sys.stdin.fileno()
old = termios.tcgetattr(fd)
tty.setraw(fd)
out = sys.stdout
out.write("\x1b[?2004h" + ("\x1b[>1u" if kitty else "") + "keylog ready (kitty=%s)\r\n" % kitty)
out.flush()
log.write("--- start kitty=%s\n" % kitty)
try:
    while True:
        b = os.read(fd, 4096)
        if not b:
            break
        log.write(repr(b) + "\n")
        out.write(repr(b) + "\r\n")
        out.flush()
finally:
    termios.tcsetattr(fd, termios.TCSADRAIN, old)
