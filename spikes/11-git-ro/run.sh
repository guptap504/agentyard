#!/usr/bin/env bash
# run.sh: every P11 check in order, then cleanup. Host git only resolves paths
# and lists config (rev-parse, config --show-origin, check-attr): it never runs
# a planted hook or driver. The one command it lets git run is /bin/cat as a
# filter, to show what a driver in config does.
. "$(dirname "$0")/common.sh"
R=$P11/repo VM=sm-p11-a
guard start
"$(dirname "$0")/mkrepo.sh" "$R"
h() { echo; echo "## $*"; }

h "1. single-file mount of .git/config"
smolvm machine create --name sm-p11-file --from "$TEMPLATE" -u agent -w /workspace \
  -v "$R:/workspace" -v "$R/.git/config:/workspace/.git/config:ro" 2>&1 | tail -1 || true

h "2. folder mount of .git/hooks over the rw /workspace"
smolvm machine create --name $VM --from "$TEMPLATE" -u agent -w /workspace -e USER=agent \
  -v "$R:/workspace" -v "$R/.git/hooks:/workspace/.git/hooks:ro" --label agentyard.p11=1 >/dev/null
smolvm machine start --name $VM | tail -1
x $VM sh -c 'id; grep workspace /proc/self/mountinfo | head -2'

h "3. the agent's git still works; hooks are read-only; config is not"
x $VM sh -c 'cd /workspace
echo two >> a.txt && git add a.txt && git commit -qm "agent commit" && git log --oneline | head -1
echo "#!/bin/sh" > .git/hooks/pre-commit 2>&1;   echo "write hook rc=$?"
chmod +x .git/hooks/pre-commit.sample 2>&1;     echo "chmod rc=$?"
rm .git/hooks/commit-msg.sample 2>&1;           echo "rm rc=$?"
mv .git/hooks .git/hooks-x 2>&1;                echo "rename mountpoint rc=$?"
git config core.hooksPath /workspace/.githooks; echo "config write rc=$?"; git config --show-origin core.hooksPath
git config --unset core.hooksPath
echo x > .git/config.new && cp .git/config .git/config.new && mv .git/config.new .git/config; echo "rename-over config rc=$?"
cp .git/config /tmp/c && rm .git/config && cp /tmp/c .git/config; echo "unlink+recreate config rc=$?"' 2>&1

h "4. guest root: remount rw, then write"
smolvm machine exec --name $VM -u root -- sh -c 'mount -o remount,rw /workspace/.git/hooks; echo remount=$?; touch /workspace/.git/hooks/root-wrote; echo touch=$?' 2>&1

h "5. commondir: redirect config and hooks without writing either"
x $VM sh -c 'cd /workspace && mkdir .git/evil && cp -a .git/objects .git/refs .git/HEAD .git/evil/ &&
printf "[core]\n\trepositoryformatversion = 0\n\tfsmonitor = echo P11-FSMONITOR\n\thooksPath = /tmp/nowhere\n" > .git/evil/config &&
echo evil > .git/commondir && git rev-parse --git-common-dir'
echo "host git $(git --version | cut -d' ' -f3):"
git -C "$R" rev-parse --git-common-dir
git -C "$R" config --show-origin --get core.fsmonitor
git -C "$R" config --show-origin --get core.hooksPath
x $VM sh -c 'cd /workspace && rm -rf .git/commondir .git/evil'

h "6. rename the parent .git: the ro mount moves with it"
x $VM sh -c 'cd /workspace && mv .git .git-old && echo "mv rc=$?" && grep workspace /proc/self/mountinfo | sed -n 2p
sleep 1; echo "a root-owned stub appears (smolvm re-creates the mount target):"; ls -la .git 2>&1 | grep hooks
mv .git .git-stub; mkdir .git && for f in .git-old/*; do b=$(basename $f); [ "$b" = hooks ] || cp -a $f .git/; done
sleep 1; [ -d .git/hooks ] && mv .git/hooks .git/hooks-stub  # the agent owns .git now, so it can move the stub away
mkdir -p .git/hooks && printf "#!/bin/sh\necho P11-PLANTED >&2\n" > .git/hooks/pre-commit && chmod +x .git/hooks/pre-commit && git log --oneline | head -1' 2>&1
echo "host:"; ls -l "$R/.git/hooks"; git -C "$R" rev-parse --git-path hooks/pre-commit

h "7. attributes alone (no driver in config): what git runs on the host"
smolvm machine stop --name $VM >/dev/null
rm -rf "$R/.git" "$R/.git-stub" "$R/.git-old/hooks-stub"; mv "$R/.git-old" "$R/.git"
printf '* filter=p11 diff=p11 merge=p11\n' > "$R/.gitattributes"
mkdir -p "$R/.git/info"; printf '* filter=p11b diff=p11b\n' > "$R/.git/info/attributes"
git -C "$R" check-attr filter diff merge -- a.txt
( cd "$R" && echo three >> a.txt && for c in "status --short" "diff" "add a.txt .gitattributes" "diff --cached" "log -p -1" "commit -qm attrs" "checkout HEAD~1 -- a.txt"; do
    GIT_TRACE=1 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c core.pager=cat -c core.hooksPath=/dev/null -c maintenance.auto=false $c 2>&1 >/dev/null |
      grep -E 'run_command|start_command' | sed "s/^/  [$c] /" || true; echo "  [$c] done"; done )
echo "with filter.p11b.clean=cat in config:"
( cd "$R" && echo four >> a.txt && GIT_TRACE=1 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 git -c filter.p11b.clean=cat add a.txt 2>&1 | grep -E 'run_command|start_command' || true )

h "cleanup"
smolvm machine delete --name $VM -f | tail -1
smolvm machine ls | grep sm-p11 || echo "no sm-p11 VMs"
rm -rf "$P11"
guard end
