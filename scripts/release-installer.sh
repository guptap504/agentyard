#!/usr/bin/env bash
# release-installer.sh <version> <os> <arch>: the installer for one
# platform, from what release-build.sh left in dist/build-<os>-<arch>:
#   macOS:   dist/agentyard-darwin-<arch>.dmg, agentyard.app and an
#            Applications shortcut to drag it to
# The zips stay what the self-updater installs; an installer only puts
# the same install root in its place the first time.
# Run it from the repo root, on that OS, after release-build.sh.
set -euo pipefail
v=$1 goos=$2 arch=$3
out=dist/build-$goos-$arch

dmg() {
  local stage img=dist/agentyard-darwin-$arch.dmg
  stage=$(mktemp -d)
  ditto "$out/agentyard.app" "$stage/agentyard.app"
  ln -s /Applications "$stage/Applications"
  rm -f "$img"
  hdiutil create -quiet -volname agentyard -srcfolder "$stage" -fs HFS+ -format UDZO -ov "$img"
  rm -rf "$stage"
  # Ad-hoc, like the app inside it (release-build.sh): no Developer ID yet.
  codesign --force --sign - "$img"
  echo "built $img"
}

case $goos in
darwin) dmg ;;
*) echo "no installer for $goos yet" ;;
esac
