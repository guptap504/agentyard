# Shared helpers for P11. Source it: . ./common.sh
set -euo pipefail
P11=${P11:-$HOME/.agentyard-spike/p11}
TEMPLATE_SRC=${TEMPLATE_SRC:-/tmp/e2e-sm/templates/5754b1d78f08.smolmachine}
TEMPLATE=$P11/template.smolmachine   # an APFS clone (cp -c): same content hash, so smolvm reuses the existing storage seed
mkdir -p "$P11"
[ -e "$TEMPLATE" ] || cp -c "$TEMPLATE_SRC" "$TEMPLATE"
free_mb() { df -m /System/Volumes/Data | awk 'NR==2{print $4}'; }
guard() { local f; f=$(free_mb); echo "df: ${f} MB free ($*)"; if [ "$f" -lt 2500 ]; then echo "STOP: under 2.5 GB free" >&2; exit 3; fi; }
x()  { smolvm machine exec --name "$1" -- "${@:2}"; }                  # as the workload user
xa() { smolvm machine exec --name "$1" -u agent -- "${@:2}"; }         # explicitly as agent
