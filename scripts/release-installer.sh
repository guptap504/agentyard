#!/usr/bin/env bash
# release-installer.sh <version> <os> <arch>: the installer for one
# platform, from what release-build.sh left in dist/build-<os>-<arch>:
#   macOS:   dist/agentyard-darwin-<arch>.dmg, agentyard.app and an
#            Applications shortcut to drag it to
#   Windows: dist/agentyard-windows-<arch>-setup.exe, an NSIS installer
#            (gui/build/windows/installer.nsi): per user, no admin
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

nsis() {
  local exe=dist/agentyard-windows-$arch-setup.exe makensis
  makensis=$(command -v makensis || true)
  [ -z "$makensis" ] && [ -x "/c/Program Files (x86)/NSIS/makensis.exe" ] && makensis="/c/Program Files (x86)/NSIS/makensis.exe"
  if [ -z "$makensis" ]; then
    choco install nsis -y --no-progress >/dev/null
    makensis="/c/Program Files (x86)/NSIS/makensis.exe"
  fi
  # Absolute Windows paths: makensis works in the script's folder.
  local win="realpath"
  command -v cygpath >/dev/null && win="cygpath -wa"
  # -D, not /D: Git Bash would read /D… as a path.
  MSYS_NO_PATHCONV=1 "$makensis" -V2 \
    "-DVERSION=$v" "-DNUMVERSION=${v%%-*}" \
    "-DSRC=$($win "$out/agentyard")" "-DICON=$($win gui/build/windows/icon.ico)" \
    "-DPATHPS=$($win gui/build/windows/path.ps1)" "-DOUT=$($win dist)\\agentyard-windows-$arch-setup.exe" \
    "$($win gui/build/windows/installer.nsi)"
  echo "built $exe"
}

case $goos in
darwin) dmg ;;
windows) nsis ;;
*) echo "no installer for $goos yet" ;;
esac
