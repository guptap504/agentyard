# Sourced by the e2e scripts: everything lives in throwaway places.
#   AGENTYARD_HOME  /tmp/e2e-sm            (mesh.yaml, templates, state, sockets, audit.db)
#   projects       /tmp/e2e-sm-projects   (copies of skeleton/projects, two demo repos that are not in git:
#                                          they exist only where the Phase 1 prototype was run; never touched)
#   Rex            /tmp/e2e-rex/rx.sock   (a throwaway server; never the default one)
E2E_DIR=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$E2E_DIR/.." && pwd)
export AGENTYARD_HOME=/tmp/e2e-sm
export E2E_PROJECTS=/tmp/e2e-sm-projects
export E2E_REX_DIR=/tmp/e2e-rex
export AGENTYARD_REX_SERVER=unix://$E2E_REX_DIR/rx.sock
# Claude auth: the daemon reuses the host login itself (PLAN §6); set
# AGENTYARD_CLAUDE_TOKEN_FILE only to test with a projected token file.
SM="${AGENTYARD_BIN:-$REPO/bin/agentyard}"
R() { rex -S "$AGENTYARD_REX_SERVER" --autostart=false "$@"; }
ts() { python3 -c 'import datetime;print(datetime.datetime.now().strftime("%H:%M:%S.%f")[:-3])'; }
log() { echo "$(ts) $*" | tee -a "${RUNLOG:-/dev/null}"; }
