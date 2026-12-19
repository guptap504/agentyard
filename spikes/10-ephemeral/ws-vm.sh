#!/usr/bin/env bash
# ws-vm.sh: each per-task workspace method end to end in a cold worker (option a): set up on the host,
# mount, `git status` + edit + commit inside the VM as agent, then land the commit as agentyard/<task> in the main repo.
#   worktree : git worktree add; the VM also mounts REPO/.git read-write at its host path (gitdir pointers are absolute)
#   shared   : git clone --shared; the VM mounts REPO/.git/objects read-only at its host path (the alternates target)
#   cowcopy  : cp -c -R of the folder, .git included
#   vmclone  : the VM mounts REPO/.git read-only at /src.git and clones it onto its own disk; result via a bundle in /out
# Results of shared/cowcopy/vmclone come back as a git bundle (data only), fetched into REPO by the host.
. "$(dirname "$0")/common.sh"
REPO=${REPO:-$P10/repo}; W=$P10/ws; guard ws-vm
gitid=(-e GIT_AUTHOR_NAME=p10 -e GIT_AUTHOR_EMAIL=p10@x -e GIT_COMMITTER_NAME=p10 -e GIT_COMMITTER_EMAIL=p10@x)
inside() { # NAME DIR: status, edit, commit inside the VM; prints timings
  x "$1" sh -c "cd $2 && s=\$(date +%s%N); git status --porcelain | wc -l > /tmp/n; t=\$(date +%s%N); echo edit-\$AGENTYARD_AGENT >> src/d0000/f0.txt && git commit -qam \"task \$AGENTYARD_AGENT\" && c=\$(date +%s%N); echo \"  in VM: git status \$(( (t-s)/1000000 )) ms (\$(cat /tmp/n) changes), commit \$(( (c-t)/1000000 )) ms, HEAD \$(git rev-parse --short HEAD) on \$(git branch --show-current)\""
}
land_bundle() { # NAME DIR TASK: bundle in the VM, fetch on the host
  local s; s=$(ms)
  x "$1" sh -c "cd $2 && git bundle create -q /out/result.bundle agentyard/$3 ^main" 
  git -C "$REPO" bundle verify -q "$W/out-$3/result.bundle" && git -C "$REPO" fetch -q "$W/out-$3/result.bundle" "agentyard/$3:agentyard/$3"
  echo "  landed agentyard/$3 = $(git -C "$REPO" rev-parse --short "agentyard/$3") via bundle in $(( $(ms)-s )) ms"
}
for m in ${METHODS:-worktree shared cowcopy vmclone}; do
  t=$m; n=sm-p10-a$(( $(echo "worktree shared cowcopy vmclone" | tr ' ' '\n' | grep -n "^$m$" | cut -d: -f1) % 3 + 1 ))
  smolvm machine delete --name $n -f >/dev/null 2>&1 || true
  git -C "$REPO" worktree prune; git -C "$REPO" branch -D agentyard/$t >/dev/null 2>&1 || true
  ws=$W/ws-$t; rm -rf "${ws:?}" "${W:?}/out-$t"; mkdir -p "$W/out-$t"; b=$(free_mb); s=$(ms)
  case $m in
    worktree) git -C "$REPO" worktree add -q -b agentyard/$t "$ws" HEAD; extra=(-v "$REPO/.git:$REPO/.git") ;;
    shared)   git clone -q --shared "$REPO" "$ws"; git -C "$ws" checkout -q -b agentyard/$t; extra=(-v "$REPO/.git/objects:$REPO/.git/objects:ro") ;;
    cowcopy)  cp -c -R "$REPO" "$ws"; git -C "$ws" checkout -q -b agentyard/$t; extra=() ;;
    vmclone)  mkdir -p "$ws"; extra=(-v "$REPO/.git:/src.git:ro") ;;
  esac
  h=$(ms)
  ./mkworker.sh $n "$ws" "${gitid[@]}" -e AGENTYARD_AGENT=$t -v "$W/out-$t:/out" "${extra[@]}"
  v=$(ms); dir=/workspace
  if [ $m = vmclone ]; then dir=/home/agent/w; x $n sh -c "git clone -q --shared /src.git $dir && cd $dir && git checkout -q -b agentyard/$t"; fi
  c=$(ms)
  echo "$m: host setup $((h-s)) ms, VM up $((v-h)) ms, in-VM clone $((c-v)) ms, df delta $((b-$(free_mb))) MB"
  inside $n $dir
  case $m in
    worktree) echo "  landed: agentyard/$t = $(git -C "$REPO" rev-parse --short agentyard/$t) directly (shared .git); host sees $(git -C "$REPO" worktree list | wc -l | tr -d ' ') worktrees" ;;
    *) land_bundle $n $dir $t ;;
  esac
done
