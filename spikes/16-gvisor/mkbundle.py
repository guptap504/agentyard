#!/usr/bin/env python3
"""Write an OCI bundle config.json for rootless runsc (P16).

mkbundle.py BUNDLE_DIR --rootfs DIR [--rw HOST:GUEST]... [--ro HOST:GUEST]...
            [--uid N --gid N] [--cwd /workspace] [--env K=V]... [--tty] [--hostname H] -- ARGS...

Run on the host with python3 -I. Stdlib only.
"""
import argparse, json, os, sys

ap = argparse.ArgumentParser()
ap.add_argument("bundle")
ap.add_argument("--rootfs", required=True)
ap.add_argument("--rootfs-ro", action="store_true", help="root.readonly=true (no overlay writes at all)")
ap.add_argument("--rw", action="append", default=[])
ap.add_argument("--ro", action="append", default=[])
ap.add_argument("--uid", type=int, default=0)
ap.add_argument("--gid", type=int, default=0)
ap.add_argument("--cwd", default="/")
ap.add_argument("--env", action="append", default=[])
ap.add_argument("--tty", action="store_true")
ap.add_argument("--hostname", default="sandbox")
ap.add_argument("args", nargs="+")
a = ap.parse_args()

env = ["PATH=/usr/local/go/bin:/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
       "HOME=/root" if a.uid == 0 else "HOME=/home/agent", "TERM=xterm-256color", "LANG=C.UTF-8"] + a.env

mounts = [
    {"destination": "/proc", "type": "proc", "source": "proc"},
    {"destination": "/dev", "type": "tmpfs", "source": "tmpfs", "options": ["nosuid", "strictatime", "mode=755", "size=65536k"]},
    {"destination": "/dev/pts", "type": "devpts", "source": "devpts", "options": ["nosuid", "noexec", "newinstance", "ptmxmode=0666", "mode=0620"]},
    {"destination": "/dev/shm", "type": "tmpfs", "source": "shm", "options": ["nosuid", "noexec", "nodev", "mode=1777", "size=65536k"]},
    {"destination": "/sys", "type": "sysfs", "source": "sysfs", "options": ["nosuid", "noexec", "nodev", "ro"]},
    {"destination": "/tmp", "type": "tmpfs", "source": "tmpfs", "options": ["nosuid", "nodev", "mode=1777"]},
]
for spec, mode in [(s, "rw") for s in a.rw] + [(s, "ro") for s in a.ro]:
    host, guest = spec.split(":", 1)
    mounts.append({"destination": guest, "type": "bind", "source": os.path.abspath(host), "options": ["rbind", mode]})

cfg = {
    "ociVersion": "1.0.0",
    "process": {
        "terminal": a.tty,
        "user": {"uid": a.uid, "gid": a.gid},
        "args": a.args,
        "env": env,
        "cwd": a.cwd,
        "capabilities": {k: [] for k in ("bounding", "effective", "inheritable", "permitted", "ambient")}
        if a.uid != 0 else
        {k: ["CAP_CHOWN", "CAP_DAC_OVERRIDE", "CAP_FOWNER", "CAP_FSETID", "CAP_KILL", "CAP_SETGID", "CAP_SETUID",
             "CAP_SETPCAP", "CAP_NET_BIND_SERVICE", "CAP_SYS_CHROOT", "CAP_AUDIT_WRITE"] for k in ("bounding", "effective", "permitted")},
        "rlimits": [{"type": "RLIMIT_NOFILE", "hard": 65536, "soft": 65536}],
        "noNewPrivileges": True,
    },
    "root": {"path": os.path.abspath(a.rootfs), "readonly": a.rootfs_ro},
    "hostname": a.hostname,
    "mounts": mounts,
    "linux": {
        "namespaces": [{"type": t} for t in ("pid", "network", "ipc", "uts", "mount")],
    },
}
os.makedirs(a.bundle, exist_ok=True)
with open(os.path.join(a.bundle, "config.json"), "w") as f:
    json.dump(cfg, f, indent=1)
