# Shared helpers for P10. Source it: . ./common.sh
set -euo pipefail
P10=${P10:-$HOME/.agentyard-spike/p10}
TEMPLATE_SRC=${TEMPLATE_SRC:-/tmp/e2e-sm/templates/5754b1d78f08.smolmachine}
TEMPLATE=$P10/template.smolmachine          # an APFS clone (cp -c) of TEMPLATE_SRC: same content hash, same storage seed
mkdir -p "$P10" "$P10/agents" "$P10/state" "$P10/log"
[ -e "$TEMPLATE" ] || cp -c "$TEMPLATE_SRC" "$TEMPLATE"

# free space on the data volume, in MB
free_mb() { df -m /System/Volumes/Data | awk 'NR==2{print $4}'; }
# stop if under 2.5 GB
guard() { local f; f=$(free_mb); echo "df: ${f} MB free ($*)"; if [ "$f" -lt 2500 ]; then echo "STOP: under 2.5 GB free" >&2; exit 3; fi; }
ms() { python3 -c 'import time;print(int(time.time()*1000))'; }
vmls() { smolvm machine ls --json; }
# one machine's record from ls --json
vmrec() { smolvm machine ls --json | python3 -c 'import json,sys;n=sys.argv[1];d=json.load(sys.stdin);d=d if isinstance(d,list) else d.get("machines",d);print(json.dumps([m for m in d if m.get("name")==n][0] if [m for m in d if m.get("name")==n] else {},indent=1))' "$1"; }
x() { smolvm machine exec --name "$1" -- "${@:2}"; }
