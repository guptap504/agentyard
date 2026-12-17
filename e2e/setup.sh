#!/bin/sh
# setup.sh: the throwaway Rex server, the temp SMOLMESH_HOME with its mesh.yaml,
# and the fixture copies (reset to `base`). Safe to run again.
set -eu
. "$(dirname "$0")/env.sh"
mkdir -p "$E2E_REX_DIR" "$SMOLMESH_HOME" "$E2E_PROJECTS"
if ! R api call server.status >/dev/null 2>&1; then
  echo '-- smolmesh e2e: no config' > "$E2E_REX_DIR/init.lua"
  nohup rex server run --listen "$SMOLMESH_REX_SERVER" --state-dir "$E2E_REX_DIR/state" \
    --config "$E2E_REX_DIR/init.lua" >> "$E2E_REX_DIR/server.log" 2>&1 &
  echo $! > "$E2E_REX_DIR/server.pid"
  sleep 1
fi
R api call server.status >/dev/null
for p in backend frontend; do
  if [ ! -d "$E2E_PROJECTS/$p/.git" ]; then
    git clone -q "$REPO/skeleton/projects/$p" "$E2E_PROJECTS/$p"
    git -C "$E2E_PROJECTS/$p" fetch -q --tags origin
  fi
done
sed "s#@PROJECTS@#$E2E_PROJECTS#g" "$E2E_DIR/mesh.yaml" > "$SMOLMESH_HOME/mesh.yaml"
echo "setup: home $SMOLMESH_HOME, rex $SMOLMESH_REX_SERVER, projects $E2E_PROJECTS"
