# Sourced by the e2e scripts: everything lives in throwaway places.
#   SMOLMESH_HOME  /tmp/e2e-sm            (mesh.yaml, templates, state, sockets, audit.db)
#   projects       /tmp/e2e-sm-projects   (copies of skeleton/projects; skeleton/ is never touched)
#   Rex            /tmp/e2e-rex/rx.sock   (a throwaway server; never the default one)
E2E_DIR=$(cd "$(dirname "$0")" && pwd)
REPO=$(cd "$E2E_DIR/.." && pwd)
export SMOLMESH_HOME=/tmp/e2e-sm
export E2E_PROJECTS=/tmp/e2e-sm-projects
export E2E_REX_DIR=/tmp/e2e-rex
export SMOLMESH_REX_SERVER=unix://$E2E_REX_DIR/rx.sock
export SMOLMESH_CLAUDE_TOKEN_FILE=${SMOLMESH_CLAUDE_TOKEN_FILE:-$HOME/.smolmesh-spike/secrets/claude-access-token}
SM="$REPO/bin/smolmesh"
R() { rex -S "$SMOLMESH_REX_SERVER" --autostart=false "$@"; }
ts() { python3 -c 'import datetime;print(datetime.datetime.now().strftime("%H:%M:%S.%f")[:-3])'; }
log() { echo "$(ts) $*" | tee -a "${RUNLOG:-/dev/null}"; }
