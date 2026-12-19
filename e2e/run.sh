#!/bin/sh
# run.sh <run> [base|base-slow] [watch.py args…]: one scenario-1 run through the real
# agentyard binary. Stops everything, resets the fixtures and both agents' state, then
# `agentyard up` (backend is resident) and `agentyard open frontend`, types the one human
# prompt into frontend's pane, and watches until it passes or fails. Logs: e2e/logs/<run>.
set -u
. "$(dirname "$0")/env.sh"
RUN=$1; BASE=${2:-base}; shift; [ $# -gt 0 ] && shift
OUT="$E2E_DIR/logs/$RUN"; mkdir -p "$OUT"; RUNLOG="$OUT/run.txt"; : > "$RUNLOG"
PROMPT='Our user list is getting long. Make the frontend show users page by page: add a --page-size flag (default 5), fetch one page at a time from the API instead of downloading the whole list, and print a "Page N" header before each page. The backend GET /users has no pagination yet: get that done in the backend first, then build the frontend on top of what the backend actually ships.'
"$E2E_DIR/setup.sh" >> "$RUNLOG" 2>&1
log "run $RUN ($BASE): down"
"$SM" down >> "$RUNLOG" 2>&1
"$E2E_DIR/reset.sh" "$RUN" "$BASE" >> "$RUNLOG" 2>&1 || { log "reset failed"; exit 1; }
# Each run starts with an empty audit/state database (the last run's is in its logs).
rm -f "$AGENTYARD_HOME"/audit.db*
: > "$AGENTYARD_HOME/agentyardd.log"
log "up"; "$SM" up 2>&1 | tee -a "$RUNLOG"
log "open frontend"; "$SM" open frontend 2>&1 | tee -a "$RUNLOG"
"$SM" list | tee -a "$RUNLOG"
# open returns when the block exists; wait for frontend to be idle before typing.
for i in $(seq 120); do "$SM" list | grep -q "^frontend	project	idle" && break; sleep 0.5; done
sleep 3
log "human prompt"; "$E2E_DIR/human.sh" frontend "$PROMPT" | tee -a "$RUNLOG"
echo "$PROMPT" > "$OUT/human-prompt.txt"
python3 "$E2E_DIR/watch.py" "$RUN" "$@"; rc=$?
log "watch exit $rc"
# Host-side check of what the agents shipped: both test suites pass, and the flag exists.
for P in backend frontend; do
  ( cd "$E2E_PROJECTS/$P" && go test ./... ) >> "$RUNLOG" 2>&1 || { log "go test failed in $P"; [ $rc -eq 0 ] && [ -z "${E2E_NO_COMMIT_CHECK:-}" ] && rc=1; }
done
grep -q -- 'page-size' "$E2E_PROJECTS/frontend/main.go" || { log "no --page-size in frontend"; [ -z "${E2E_NO_COMMIT_CHECK:-}" ] && rc=1; }
log "result $RUN: $([ $rc -eq 0 ] && echo PASS || echo FAIL)"
"$E2E_DIR/collect.sh" "$RUN" >> "$RUNLOG" 2>&1
exit $rc
