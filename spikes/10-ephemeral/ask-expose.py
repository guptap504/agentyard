#!/usr/bin/env python3
"""ask-expose.py PATH: connect to an exposed guest socket and print what answers (the guest's hostname)."""
import socket, sys
s = socket.socket(socket.AF_UNIX); s.settimeout(3)
try:
    s.connect(sys.argv[1]); print(s.recv(100).decode().strip() or "(empty)")
except Exception as e: print("error:", e)
