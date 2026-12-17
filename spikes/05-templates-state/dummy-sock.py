#!/usr/bin/env python3
"""Dummy host listener so --mount-socket has something to bind. Logs each line received, replies 'ok'."""
import os, socket, sys, threading
path = os.path.expanduser(sys.argv[1])
os.makedirs(os.path.dirname(path), mode=0o700, exist_ok=True)
if os.path.exists(path): os.unlink(path)
s = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM); s.bind(path); os.chmod(path, 0o600); s.listen(16)
print(f"listening {path}", flush=True)
def serve(c):
    with c, c.makefile("rwb") as f:
        for line in f:
            print("recv", line.decode().rstrip(), flush=True); f.write(b'{"ok":true}\n'); f.flush()
while True:
    c, _ = s.accept(); threading.Thread(target=serve, args=(c,), daemon=True).start()
