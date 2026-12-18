#!/bin/sh
# P13: layered templates (base + harness, then toolchain) vs today's flat one.
# Everything smolvm keeps goes under $P/smolvm (--state-dir): measured exactly,
# removed with rm -rf. Usage: run.sh <work dir>
set -eu
P=${1:?work dir}; SD=$P/smolvm; O=$P/out; B=$(cd "$(dirname "$0")" && pwd)/scripts
mkdir -p "$SD" "$O"
sv() { sub=$1; shift; smolvm $sub "$@" ; }
m() { smolvm machine "$@" --state-dir "$SD"; }
now() { python3 -c 'import time;print(time.time())'; }
free() { df -k "$P" | awk 'NR==2{print $4}'; }
REPORT=$P/report.tsv; printf 'step\tseconds\tdisk_used_mb\tstate_mb\tout_mb\n' > "$REPORT"
step() { # name, then the commands as one string
  name=$1; shift; f0=$(free); t0=$(now)
  [ "$f0" -gt 2097152 ] || { echo "stopping: under 2 GB free"; exit 1; }
  echo "=== $name"; sh -c "$*" > "$P/$name.log" 2>&1 || { echo "FAILED: $name (see $P/$name.log)"; tail -20 "$P/$name.log"; exit 1; }
  t1=$(now); f1=$(free)
  printf '%s\t%.1f\t%d\t%d\t%d\n' "$name" "$(echo "$t1 - $t0" | bc)" $(( (f0 - f1) / 1024 )) $(( $(du -sk "$SD" | cut -f1) / 1024 )) $(( $(du -sk "$O" | cut -f1) / 1024 )) | tee -a "$REPORT"
}
M="smolvm machine"; S="--state-dir $SD"
build() { # name, base (-I image | --from pack), script
  echo "$M create $S --name $1 $2 --net -v $B:/b:ro --init 'sh /b/$3' && $M start $S --name $1 && $M stop $S --name $1 && smolvm pack create $S --from-vm $1 -o $O/$1 && $M delete $S --name $1 -f"
}
step l1-base-claude "$(build l1 '-I debian:trixie-slim' base.sh)"
step l2-go          "$(build l2go "--from $O/l1.smolmachine" go.sh)"
step l2-node        "$(build l2node "--from $O/l1.smolmachine" node.sh)"
step flat-go        "$(build flatgo '-I debian:trixie-slim' flat.sh)"
for a in a1:l2go a2:l2go a3:l2node a4:flatgo; do
  n=${a%%:*}; t=${a#*:}
  step "agent-$n-from-$t" "$M create $S --name $n --from $O/$t.smolmachine -u agent && $M start $S --name $n && $M exec $S --name $n -- sh -c 'claude --version; cat /etc/layer-l1 /etc/layer-l2 2>/dev/null; go version 2>/dev/null; node --version 2>/dev/null' && $M stop $S --name $n"
done
ls -la "$O" > "$P/packs.txt"
echo "report: $REPORT"
