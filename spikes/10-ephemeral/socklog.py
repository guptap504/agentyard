#!/usr/bin/env python3
"""Listen on several Unix sockets; log every line as '<socket basename> <line>' and reply ok.
Usage: socklog.py LOGFILE SOCK [SOCK...]. Stands in for the broker: the socket a line arrives on is the sender's identity."""
import os, socket, sys, threading, time
log = open(sys.argv[1], "a", buffering=1)
def serve(name, c):
    with c, c.makefile("rwb") as f:
        for line in f:
            log.write(f"{time.time():.3f} {name} {line.decode().rstrip()}\n"); f.write(b'{"ok":true}\n'); f.flush()
def listen(path):
    if os.path.exists(path): os.unlink(path)
    s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.bind(path); os.chmod(path, 0o600); s.listen(16)
    name = os.path.basename(path)
    while True:
        c, _ = s.accept(); threading.Thread(target=serve, args=(name, c), daemon=True).start()
for p in sys.argv[2:]:
    threading.Thread(target=listen, args=(p,), daemon=True).start()
log.write(f"{time.time():.3f} - listening {' '.join(sys.argv[2:])}\n")
while True: time.sleep(3600)
