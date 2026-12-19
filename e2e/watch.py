#!/usr/bin/env python3
"""watch.py <run> [--action kill-exec|close-window|restart-daemon] [--after S] [--timeout S]

Watches one scenario-1 run through the real `agentyard` CLI (status --json, list),
writes a state/task timeline to e2e/logs/<run>/timeline.txt, optionally does one
disruptive action once backend has been working on its task for --after seconds,
and exits 0 when the run passed:

  default / kill-exec / restart-daemon: a frontend→backend task completed, backend
    and frontend each committed on top of base, frontend is idle again, every task
    is closed, and `agentyard list` agrees with status.
  close-window: the task failed back as "stopped by user", backend is stopped and
    stays stopped (no respawn), and frontend was told (the failure was typed in or
    read through a tool).
"""
import argparse, json, os, signal, subprocess, sys, time

E2E = os.path.dirname(os.path.abspath(__file__))
SM = os.path.join(E2E, "..", "bin", "agentyard")
PROJ = os.environ["E2E_PROJECTS"]
HOME = os.environ["AGENTYARD_HOME"]


def sh(*args, check=False):
    p = subprocess.run(args, capture_output=True, text=True)
    if check and p.returncode:
        raise RuntimeError(f"{args}: {p.stderr}")
    return p


def now():
    return time.strftime("%H:%M:%S") + f".{int(time.time()*1000)%1000:03d}"


def status():
    p = sh(SM, "status", "--json")
    if p.returncode:
        return None
    try:
        return json.loads(p.stdout)
    except ValueError:
        return None


def commits(project):
    p = sh("git", "-C", os.path.join(PROJ, project), "rev-list", "--count", "base..HEAD")
    return int(p.stdout.strip() or 0)


def rex(*args):
    return sh("rex", "-S", os.environ["AGENTYARD_REX_SERVER"], "--autostart=false", *args)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("run")
    ap.add_argument("--action", default="")
    ap.add_argument("--after", type=float, default=20)
    ap.add_argument("--timeout", type=float, default=900)
    ap.add_argument("--settle", type=float, default=20, help="frontend must stay idle this long at the end")
    a = ap.parse_args()
    out = os.path.join(E2E, "logs", a.run)
    os.makedirs(out, exist_ok=True)
    tl = open(os.path.join(out, "timeline.txt"), "a")

    def note(msg):
        line = f"{now()} {msg}"
        print(line, flush=True)
        tl.write(line + "\n")
        tl.flush()

    start = time.time()
    last = ""
    working_since = None
    acted = False
    idle_since = None
    stopped_since = None
    states_seen = {"frontend": set(), "backend": set()}
    while time.time() - start < a.timeout:
        st = status()
        if st is None:
            note("status: no daemon")
            time.sleep(1)
            continue
        live = st.get("live", {})
        tasks = st.get("tasks") or []
        line = " | ".join(
            f"{n}={live[n]['state']}{'('+live[n]['state_reason']+')' if live[n].get('state_reason') else ''}"
            f"{' task '+live[n]['task'] if live[n].get('task') else ''}"
            f"{' inbox '+str(sum(live[n]['inbox'].values())) if live[n].get('inbox') and sum(live[n]['inbox'].values()) else ''}"
            for n in sorted(live)
        )
        line += " || " + "; ".join(f"{t['task_id']} {t['from']}→{t['to']} {t['status']}{(': '+t['error']) if t.get('error') else ''}" for t in tasks)
        if line != last:
            note(line)
            last = line
        for n in states_seen:
            if n in live:
                states_seen[n].add(live[n]["state"])
        mine = [t for t in tasks if t["from"] == "frontend" and t["to"] == "backend"]
        back = live.get("backend", {}).get("state")
        front = live.get("frontend", {}).get("state")

        # The disruptive action, once backend has worked on the task a while.
        if a.action and not acted and any(t["status"] == "working" for t in mine) and back == "working":
            working_since = working_since or time.time()
            if time.time() - working_since >= a.after:
                acted = True
                if a.action == "kill-exec":
                    p = sh("pkill", "-f", "machine exec -it .*--name backend-agent -- claude")
                    note(f"ACTION kill-exec: pkill exit {p.returncode}")
                    if p.returncode:
                        note("FAIL: no backend exec to kill")
                        return 1
                elif a.action == "close-window":
                    p = rex("window", "close", "-s", "backend", "agent")
                    note(f"ACTION close-window: rex window close exit {p.returncode} {p.stderr.strip()}")
                elif a.action == "restart-daemon":
                    pid = int(open(os.path.join(HOME, "agentyardd.pid")).read().strip())
                    os.kill(pid, signal.SIGTERM)
                    note(f"ACTION restart-daemon: SIGTERM {pid}")
                    for _ in range(50):
                        if not os.path.exists(os.path.join(HOME, "agentyardd.sock")):
                            break
                        time.sleep(0.1)
                    time.sleep(2)
                    p = sh(SM, "up", "--no-wait")  # autostarts the daemon; backend is running already
                    note(f"ACTION restart-daemon: agentyard up → {p.stdout.strip()} {p.stderr.strip()}")
                    p = sh(SM, "status")
                    note("status after restart:\n" + p.stdout)

        if a.action == "close-window":
            failed = [t for t in mine if t["status"] == "failed" and "stopped by user" in (t.get("error") or "")]
            if failed and (stopped_since or back == "stopped"):
                stopped_since = stopped_since or time.time()
                tid = failed[0]["task_id"]
                ents = audit_entries()
                told = any(e.get("kind") in ("delivered", "reply_seen", "reply_returned") and e.get("task") == tid and e.get("agent") == "frontend" for e in ents)
                # No respawn on its own: after the stop, backend may start
                # again only for a new task sent to it.
                stop_id = max((e["id"] for e in ents if e.get("kind") == "stopped" and e.get("agent") == "backend"), default=0)
                after = [e for e in ents if e["id"] > stop_id]
                respawn = next((e for e in after if e.get("kind") == "spawned" and e.get("agent") == "backend"), None)
                new_task = next((e for e in after if e.get("kind") == "task_created" and (e.get("detail") or {}).get("to") == "backend"), None)
                if respawn and not (new_task and new_task["id"] < respawn["id"]):
                    note(f"FAIL close-window: backend respawned on its own: {respawn}")
                    return 1
                if time.time() - stopped_since >= 30 and told:
                    extra = f"; frontend then sent {new_task['task']} (a new task may start backend again)" if new_task else ""
                    note(f"PASS close-window: {tid} failed back ({failed[0]['error']}), backend stayed stopped 30 s with no respawn of its own, frontend was told{extra}")
                    return list_check(note, live)
        else:
            done = [t for t in mine if t["status"] == "completed"]
            all_closed = all(t["status"] in ("completed", "failed", "canceled") for t in tasks)
            if done and all_closed and front == "idle" and commits("backend") > 0 and commits("frontend") > 0:
                idle_since = idle_since or time.time()
                if time.time() - idle_since >= a.settle:
                    note(f"PASS: {done[0]['task_id']} completed; backend +{commits('backend')} commits, frontend +{commits('frontend')}; frontend idle {a.settle:.0f} s; states seen {dict((k, sorted(v)) for k, v in states_seen.items())}")
                    return list_check(note, live)
            else:
                idle_since = None
        time.sleep(1)
    note(f"FAIL: timeout after {a.timeout:.0f} s")
    return 1


def audit_entries():
    p = sh(SM, "log", "--json")
    out = []
    for l in p.stdout.splitlines():
        try:
            out.append(json.loads(l))
        except ValueError:
            pass
    return out


def list_check(note, live):
    p = sh(SM, "list")
    rows = {l.split("\t")[0]: l.split("\t")[2] for l in p.stdout.splitlines() if "\t" in l}
    bad = {n: (rows.get(n), live[n]["state"]) for n in live if rows.get(n) != live[n]["state"]}
    note("list: " + p.stdout.strip().replace("\n", " | "))
    if bad:
        note(f"list disagrees with status: {bad}")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
