#!/usr/bin/env bash
# mkrepo.sh DIR: a tiny git project with one commit and the sample hooks git installs.
set -euo pipefail
d=$1; rm -rf "$d"; mkdir -p "$d"; cd "$d"
git init -q -b main .
git config user.name p11; git config user.email p11@invalid
echo hello > a.txt; git add a.txt; git commit -qm init
echo "repo at $d: $(git rev-parse --short HEAD)"
