#!/usr/bin/env bash
# release-build.sh <version> <os> <arch>: builds agentyard for one platform
# as the release ships it, in dist/agentyard-<os>-<arch>.zip:
#   macOS:          agentyard.app (CLI in Contents/MacOS, guests in Resources)
#   Linux, Windows: agentyard/ (the app, the CLI, the Linux guests and the
#                   Windows build; linux-builds.txt says what those are for)
# Every install root carries release.json, which the self-updater needs.
# Run it from the repo root, on that OS (the app needs cgo there); the
# frontend must be built first (gui/frontend/dist).
set -euo pipefail
v=$1 goos=$2 arch=$3
ld="-s -w -X github.com/guptap504/agentyard/internal/cli.Version=$v"
# A local end-to-end test of the updater builds with a throwaway key; a
# release never sets this.
if [ -n "${AGENTYARD_TEST_PUBKEY:-}" ]; then
  ld="$ld -X github.com/guptap504/agentyard/internal/update.publicKey=$AGENTYARD_TEST_PUBKEY"
fi
exe=""; [ "$goos" = windows ] && exe=.exe
out=dist/build-$goos-$arch
rm -rf "$out" && mkdir -p "$out" dist

if [ "$goos" = darwin ]; then
  root=$out/agentyard.app
  bin=$root/Contents/MacOS
  res=$root/Contents/Resources
  mkdir -p "$bin" "$res"
else
  root=$out/agentyard
  bin=$root
  res=$root
  mkdir -p "$root"
fi

# The CLI, and the static Linux builds: agents' VMs run the host's own
# architecture's, and Add a machine copies a Linux machine's own to it. On
# Linux the CLI is that static build already (the daemon and host add use
# it), so only the other architecture's is added.
GOOS=$goos GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "$ld" -o "$bin/agentyard$exe" ./cmd/agentyard
for a in amd64 arm64; do
  [ "$goos" = linux ] && [ "$a" = "$arch" ] && continue
  mkdir -p "$res/linux-$a"
  GOOS=linux GOARCH=$a CGO_ENABLED=0 go build -trimpath -ldflags "$ld" -o "$res/linux-$a/agentyard" ./cmd/agentyard
done
# And Windows on x86_64, which Add a machine copies to a Windows PC (a
# Windows x86_64 download's CLI is that build already).
if [ "$goos-$arch" != windows-amd64 ]; then
  mkdir -p "$res/windows-amd64"
  GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$ld" -o "$res/windows-amd64/agentyard.exe" ./cmd/agentyard
fi
cat > "$res/linux-builds.txt" <<'TXT'
The linux-amd64 and linux-arm64 folders hold agentyard's command for Linux,
built for that architecture, whatever this download is for, and
windows-amd64 holds its command for Windows on x86_64:

- Agents' VMs run Linux on this computer's own architecture, and mount
  its build at /opt/agentyard.
- "Add a machine" (agentyard host add) copies a Linux machine's own
  architecture's build to it, an x86_64 server or an arm64 one alike,
  and the Windows build (with the x86_64 Linux one for its VMs) to a
  Windows PC.

A Linux download leaves out its own architecture's folder, and a Windows
x86_64 one the windows-amd64 folder: its agentyard command is that build
already.
TXT

# The app. On Windows: a GUI program (no console window), with its icon
# and manifest compiled in.
appld=$ld
if [ "$goos" = windows ]; then
  appld="$ld -H windowsgui"
  # The file's version properties: this release's, numbers only (a
  # manifest takes no -rc1).
  num=${v%%-*}
  stamp=$(mktemp -d)
  sed "s/\"0\.1\.0\"/\"$num\"/g" gui/build/windows/info.json > "$stamp/info.json"
  sed "s/version=\"0\.1\.0\"/version=\"$num\"/" gui/build/windows/wails.exe.manifest > "$stamp/wails.exe.manifest"
  (cd gui/build && ../.bin/wails3 generate syso -arch "$arch" -icon windows/icon.ico -manifest "$stamp/wails.exe.manifest" -info "$stamp/info.json" -out "../wails_windows_$arch.syso")
  rm -rf "$stamp"
fi
(cd gui && GOOS=$goos GOARCH=$arch CGO_ENABLED=1 go build -tags production -trimpath -ldflags "$appld" -o "../$bin/agentyard-gui$exe" .)
rm -f gui/wails_windows_*.syso

if [ "$goos" = darwin ]; then
  cp gui/build/darwin/Info.plist "$root/Contents/"
  cp gui/build/darwin/icons.icns "$res/"
  /usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $v" -c "Set :CFBundleVersion $v" "$root/Contents/Info.plist"
fi
go run ./tools/release stamp "$root" "$v" "$goos-$arch"
if [ "$goos" = darwin ]; then
  codesign --force --deep --sign - "$root"
fi
go run ./tools/release pack "$root" "dist/agentyard-$goos-$arch.zip"
echo "built dist/agentyard-$goos-$arch.zip"
