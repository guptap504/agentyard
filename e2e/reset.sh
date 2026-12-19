#!/bin/sh
# reset.sh <run> [base|base-slow]: archive what the last run left in each fixture
# (archive/<run>/<branch>), reset main to the base tag, drop agentyard/* branches,
# and wipe both agents' state (agentyard reset). Agents must be stopped.
set -eu
. "$(dirname "$0")/env.sh"
RUN=$1; BASE=${2:-base}
for P in backend frontend; do
  cd "$E2E_PROJECTS/$P"
  if [ -n "$(git status --porcelain)" ]; then git add -A; git -c user.name=reset -c user.email=reset@x commit -qm "wip left by $RUN"; fi
  for br in $(git for-each-ref --format='%(refname:short)' refs/heads/); do
    case $br in archive/*) continue ;; esac
    [ "$(git rev-parse "$br")" = "$(git rev-parse "$BASE")" ] || [ "$(git rev-parse "$br")" = "$(git rev-parse base)" ] || git branch -f "archive/$RUN/$br" "$br"
  done
  git checkout -q main; git reset -q --hard "$BASE"; git clean -qfdx
  for br in $(git for-each-ref --format='%(refname:short)' refs/heads/agentyard/); do git branch -qD "$br"; done
  for r in $(git for-each-ref --format='%(refname)' refs/agentyard/); do git update-ref -d "$r"; done
  echo "$P: reset to $BASE ($(git rev-parse --short HEAD))"
done
"$SM" reset backend --yes
"$SM" reset frontend --yes
