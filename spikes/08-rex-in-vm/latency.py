#!/usr/bin/env python3 -I
"""latency.py <endpoint> [n]: Rex control-API latency through an endpoint.

Measures, n times each:
  call    `rex api call server.status` (a CLI process per call, as the agentyard driver does)
  osc     host write -> shell prints OSC 7501 -> program_status_changed seen on `rex events --json`
  echo    host write of a bracketed paste -> its output visible in `rex capture`
Uses its own session `sm-p8-lat` on that server and kills it afterwards.
"""
import json, subprocess, sys, time, statistics, threading, queue

ep = sys.argv[1]; n = int(sys.argv[2]) if len(sys.argv) > 2 else 20
REX = ["rex", "-S", ep, "--autostart=false"]

def rex(*a, stdin=None):
    return subprocess.run(REX + list(a), input=stdin, capture_output=True, text=True, check=True).stdout

def med(xs): return f"median {statistics.median(xs):.1f} ms, p90 {sorted(xs)[int(len(xs)*0.9)-1]:.1f} ms (n={len(xs)})"

calls = []
for _ in range(n):
    t = time.perf_counter(); rex("api", "call", "server.status", "-", stdin="{}"); calls.append((time.perf_counter() - t) * 1000)
print("call  ", med(calls))

s = json.loads(rex("new", "sm-p8-lat", "--json", "--", "bash", "--norc", "--noprofile", "-i"))
sid = s["session_id"]; bid = s["initial_windows"][0]["block_ids"][0]
time.sleep(0.5)
ev = subprocess.Popen(REX + ["events", "-s", sid, "--json"], stdout=subprocess.PIPE, text=True)
q = queue.Queue()
threading.Thread(target=lambda: [q.put((time.perf_counter(), l)) for l in ev.stdout], daemon=True).start()
time.sleep(0.5)

def write(data):
    rex("api", "call", "block.method", "-", stdin=json.dumps({"session_id": sid, "block_id": bid, "method": "write", "args": {"data": data}}))

osc = []
for i in range(n):
    while not q.empty(): q.get()
    t = time.perf_counter()
    write("printf '\\033]7501;state=working:id=lat%d\\033\\\\'\r" % i)
    while True:
        ts, l = q.get(timeout=5)
        if "program_status_changed" in l and f'"lat{i}"' in l: osc.append((ts - t) * 1000); break
print("osc   ", med(osc))

echo = []
for i in range(n):
    t = time.perf_counter()
    write("\x1b[200~echo mark-%d-$((6*7))\x1b[201~\r" % i)
    while f"mark-{i}-42" not in rex("capture", "-s", sid, "-b", bid, "--trim"): pass
    echo.append((time.perf_counter() - t) * 1000)
print("echo  ", med(echo))
ev.terminate(); rex("kill", sid)
