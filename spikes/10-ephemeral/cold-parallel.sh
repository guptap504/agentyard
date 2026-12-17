#!/usr/bin/env bash
# cold-parallel.sh N: option (a) in parallel: N cold workers created+started at once, each with its own
# APFS-cloned workspace. Prints wall time to "all N answer exec" and the df delta.
. "$(dirname "$0")/common.sh"
n=${1:-3}; W=$P10/ws; guard cold-parallel
for i in $(seq 1 "$n"); do smolvm machine delete --name sm-p10-a$i -f >/dev/null 2>&1 || true; rm -rf "${W:?}/a${i:?}"; cp -c -R $P10/repo-small $W/a$i; echo a$i > $W/a$i/.p10-marker; done
b=$(free_mb); s=$(ms)
for i in $(seq 1 "$n"); do ( ./mkworker.sh sm-p10-a$i $W/a$i >/dev/null 2>&1 && x sm-p10-a$i true && echo "a$i ready at $(( $(ms) - s )) ms" ) & done; wait
echo "cold x$n: wall $(( $(ms) - s )) ms, df delta $((b - $(free_mb))) MB"
