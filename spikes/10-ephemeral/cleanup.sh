#!/usr/bin/env bash
# cleanup.sh: delete every sm-p10-* VM (sources with --cascade), stop the socket logger, remove ~/.agentyard-spike/p10.
# Leaves the shared pack storage seed alone (it belongs to the e2e template, which other runs use).
set -uo pipefail
P10=$HOME/.agentyard-spike/p10
names=$(smolvm machine ls --json | python3 -c 'import json,sys;d=json.load(sys.stdin);d=d if isinstance(d,list) else d.get("machines",d);print(" ".join(m["name"] for m in d if m["name"].startswith("sm-p10-")))')
for n in $names; do smolvm machine delete --name "$n" --cascade >/dev/null 2>&1 || smolvm machine delete --name "$n" -f >/dev/null 2>&1; echo "deleted $n"; done
pkill -f 'socklog.py' 2>/dev/null || true
rm -rf "${P10:?}"
echo "left in smolvm vms cache: $(ls ~/Library/Caches/smolvm/vms | grep -v '\.lock$' | tr '\n' ' ')"
df -h /System/Volumes/Data | awk 'NR==2{print "free: "$4}'
