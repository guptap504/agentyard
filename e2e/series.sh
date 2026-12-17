#!/bin/sh
# series.sh <name> <count> [base] [watch args…]: <count> runs in a row; stops at the first failure.
. "$(dirname "$0")/env.sh"
NAME=$1; N=$2; BASE=${3:-base}; shift 2; [ $# -gt 0 ] && shift
for i in $(seq "$N"); do
  start=$(date +%s)
  "$E2E_DIR/run.sh" "$NAME$i" "$BASE" "$@" > "$E2E_DIR/logs/$NAME$i.out" 2>&1; rc=$?
  echo "$(ts) $NAME$i: exit $rc in $(( $(date +%s) - start )) s" | tee -a "$E2E_DIR/logs/series.txt"
  [ $rc -eq 0 ] || exit $rc
done
