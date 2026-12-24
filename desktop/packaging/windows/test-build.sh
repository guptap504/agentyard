#!/bin/bash
# test-build.sh DIR: what test.ps1 needs, made in DIR, an empty folder: the
# setup of a 9.0.0 that looks for updates on this computer
# (http://127.0.0.1:8765), and the updates 9.0.1 and 9.0.2, and a 9.0.3
# that ends as it starts. They are signed
# with a key made here and thrown away, and look like no release. It builds
# from a copy of HEAD; makensis must be on the PATH.
set -euo pipefail
out=$(cd "$1" && pwd)
repo=$(git -C "$(dirname "$0")" rev-parse --show-toplevel)
src=$(mktemp -d)
trap 'rm -rf "$src"' EXIT
git -C "$repo" archive HEAD | tar x -C "$src"
# The canvas is built, not in git.
[ -f "$repo/desktop/ui/canvas/built/canvas.html" ] || { echo "run make canvas first" >&2; exit 1; }
rm -rf "$src/desktop/ui/canvas/built"
cp -R "$repo/desktop/ui/canvas/built" "$src/desktop/ui/canvas/built"
cd "$src/desktop"
mkdir "$src/desktop/key"
cat > key/main.go <<'GO'
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"regexp"
)

func main() {
	pub, priv, _ := ed25519.GenerateKey(nil)
	b, _ := os.ReadFile("mygo.json")
	b = regexp.MustCompile(`"publicKey": "[^"]*"`).ReplaceAll(b, []byte(`"publicKey": "`+base64.StdEncoding.EncodeToString(pub)+`"`))
	os.WriteFile("mygo.json", b, 0o644)
	os.WriteFile("key/seed", []byte(base64.StdEncoding.EncodeToString(priv.Seed())), 0o600)
}
GO
go run ./key
AGENTYARD_SIGNING_KEY=$(cat key/seed)
export AGENTYARD_SIGNING_KEY MYGO_LDFLAGS="-X github.com/egoist/mygo.packageUpdateFeed=http://127.0.0.1:8765/update-windows-amd64.json"
for v in 9.0.0 9.0.1 9.0.2 9.0.3; do
  if [ $v = 9.0.3 ]; then # judged, it ends before it shows a window
    sed 's,^\thost := &shell.Host,\tos.Exit(3)\n&,' main.go > main.new
    grep -q '^.os.Exit(3)' main.new
    mv main.new main.go
  fi
  rm -rf dist/release
  go run ./packaging build -signed -version $v -platform windows/amd64
  if [ $v = 9.0.0 ]; then
    cp dist/release/agentyard-windows-amd64-setup.exe "$out/setup.exe"
    continue
  fi
  mkdir "$out/$v"
  # Whole archives: a delta would need the version before from GitHub.
  (cd dist/release && for f in *; do case $f in *setup.exe | *.json) ;; *) cp "$f" "$out/$v/" ;; esac; done)
  sed 's,https://github.com/[^"]*/,http://127.0.0.1:8765/,g' dist/release/update-windows-amd64.json > "$out/$v/update-windows-amd64.json"
done
cp packaging/windows/test.ps1 "$out/"
ls -R "$out"
