#!/usr/bin/env bash
# ws-host.sh REPO N: host-side cost of a per-task workspace, N tasks per method.
#   worktree: git worktree add -b agentyard/<task> (shares REPO/.git read-write)
#   shared:   git clone --shared (own .git; borrows REPO's objects through alternates)
#   cowcopy:  cp -c -R of the whole folder (APFS clonefile per file; includes ignored + uncommitted files)
. "$(dirname "$0")/common.sh"
repo=$1 n=${2:-3}; out=$P10/ws; mkdir -p "$out"
kb() { df -k /System/Volumes/Data | awk 'NR==2{print $4}'; }
for method in worktree shared cowcopy; do
  for i in $(seq 1 "$n"); do
    t=t$i; dst=$out/$method-$(basename "$repo")-$t; rm -rf "${dst:?}"
    git -C "$repo" worktree prune; git -C "$repo" branch -D "agentyard/$method-$t" >/dev/null 2>&1 || true
    sync; b=$(kb); s=$(ms)
    case $method in
      worktree) git -C "$repo" worktree add -q -b "agentyard/$method-$t" "$dst" HEAD ;;
      shared)   git clone -q --shared "$repo" "$dst" && git -C "$dst" checkout -q -b "agentyard/$method-$t" ;;
      cowcopy)  cp -c -R "$repo" "$dst" ;;
    esac
    e=$(ms); sync; a=$(kb)
    echo "$method $(basename "$repo") $t: $((e-s)) ms, df delta $(( (b-a)/1024 )) MB, files $(find "$dst" -type f -not -path '*/.git/*' | wc -l | tr -d ' ')"
  done
done
