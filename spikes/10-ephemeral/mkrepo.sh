#!/usr/bin/env bash
# mkrepo.sh DIR TRACKED UNTRACKED: a synthetic project, TRACKED committed files (~4 KB each, 100 per dir)
# plus UNTRACKED ignored files under node_modules/ (~1 KB each), one uncommitted edit, one untracked file.
set -euo pipefail
dir=$1 tracked=$2 untracked=$3
rm -rf "${dir:?}"; mkdir -p "$dir"; cd "$dir"
git init -q -b main
python3 - "$tracked" "$untracked" <<'PY'
import os, sys
t, u = int(sys.argv[1]), int(sys.argv[2])
blob = ("x" * 63 + "\n") * 64
for i in range(t):
    d = f"src/d{i//100:04d}"; os.makedirs(d, exist_ok=True)
    open(f"{d}/f{i}.txt", "w").write(f"{i}\n" + blob)
for i in range(u):
    d = f"node_modules/m{i//200:04d}"; os.makedirs(d, exist_ok=True)
    open(f"{d}/i{i}.js", "w").write(f"module.exports={i};\n" + "y" * 1000)
open(".gitignore", "w").write("node_modules/\n")
open("README.md", "w").write("synthetic p10 repo\n")
PY
git add -A; git -c user.name=p10 -c user.email=p10@x commit -qm base
echo "uncommitted edit" >> README.md; echo new > untracked.txt
echo "repo $dir: $(git ls-files | wc -l | tr -d ' ') tracked, $(find node_modules -type f | wc -l | tr -d ' ') ignored, $(du -sh . | cut -f1)"
