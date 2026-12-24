#!/bin/bash
# test-build.sh DIR: what a try of the updates needs, made in DIR, an empty folder: the
# AppImage of a 9.0.0 that looks for updates on this computer
# (http://127.0.0.1:8765), the updates 9.0.1 and 9.0.2, and 9.0.1's
# AppImage. They are signed with a key made here and thrown away, and look
# like no release. It builds from a copy of HEAD, with this tree's canvas.
set -euo pipefail
arch=${ARCH:-amd64}
out=$(cd "$1" && pwd)
repo=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT
git -C "$repo" archive HEAD | tar x -C "$src"
[ ! -d "$repo/desktop/ui/canvas/built" ] || cp -R "$repo/desktop/ui/canvas/built/." "$src/desktop/ui/canvas/built/"
cd "$src/desktop"
mkdir "$src/desktop/key"
sed -n "/^cat > key\/main.go <<'GO'/,/^GO\$/p" packaging/windows/test-build.sh | sed '1d;$d' > key/main.go
go run ./key
AGENTYARD_SIGNING_KEY=$(cat key/seed)
export AGENTYARD_SIGNING_KEY MYGO_LDFLAGS="-X github.com/egoist/mygo.packageUpdateFeed=http://127.0.0.1:8765/update-linux-$arch.json"
for v in 9.0.0 9.0.1 9.0.2; do
  rm -rf dist/release
  go run ./packaging build -signed -version $v -platform linux/$arch
  cp dist/release/agentyard-linux-$arch.AppImage "$out/$v.AppImage"
  [ $v != 9.0.0 ] || continue
  mkdir "$out/$v"
  # Whole archives: a delta would need the version before from GitHub.
  (cd dist/release && for f in *; do case $f in *.json) ;; *) cp "$f" "$out/$v/" ;; esac; done)
  sed 's,https://github.com/[^"]*/,http://127.0.0.1:8765/,g' dist/release/update-linux-$arch.json > "$out/$v/update-linux-$arch.json"
done
ls -lR "$out"
