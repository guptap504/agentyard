#!/bin/sh
# reset.sh <run-name>: archive what the last run left in each fixture (branch archive/<run>/…), then reset
# main to the `base` tag and delete agentyard/* branches. Also wipes the agents' state dirs (fresh sessions).
set -eu
SK="$(cd "$(dirname "$0")/.." && pwd)"; RUN="$1"; BASE="${BASE:-base}"
for P in backend frontend; do
  cd "$SK/projects/$P"
  cur=$(git rev-parse --abbrev-ref HEAD)
  if [ -n "$(git status --porcelain)" ]; then git add -A; git -c user.name=reset -c user.email=reset@x commit -qm "wip left by $RUN"; fi
  for br in $(git for-each-ref --format='%(refname:short)' refs/heads/); do
    case $br in archive/*) continue ;; esac
    [ "$(git rev-parse "$br")" = "$(git rev-parse "$BASE")" ] || [ "$(git rev-parse "$br")" = "$(git rev-parse base)" ] || git branch -f "archive/$RUN/$br" "$br"
  done
  git checkout -q main; git reset -q --hard "$BASE"; git clean -qfdx
  for br in $(git for-each-ref --format='%(refname:short)' refs/heads/agentyard/); do git branch -qD "$br"; done
  echo "$P: reset to base ($(git rev-parse --short HEAD)); archives: $(git branch --list "archive/$RUN/*" | tr -d ' ' | tr '\n' ' ')"
done
rm -rf "$HOME/.agentyard-spike/state/sk-frontend-agent" "$HOME/.agentyard-spike/state/sk-backend-agent"
