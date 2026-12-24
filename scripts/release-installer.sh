#!/usr/bin/env bash
# release-installer.sh <version> <os> <arch>: the installer for one
# platform, from what release-build.sh left in dist/build-<os>-<arch>:
#   macOS:   dist/agentyard-darwin-<arch>.dmg, agentyard.app and an
#            Applications shortcut to drag it to
#   Windows: dist/agentyard-windows-<arch>-setup.exe, an NSIS installer
#            (gui/build/windows/installer.nsi): per user, no admin
#   Linux:   dist/agentyard-linux-<arch>.AppImage, whose AppRun
#            (gui/build/linux/appimage/AppRun) copies the app out to run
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

# The AppImage tools, pinned: appimagetool 1.9.1 and the static type 2
# runtime 20251108 (no libfuse2 needed where the AppImage runs).
appimagetool_sha_x86_64=ed4ce84f0d9caff66f50bcca6ff6f35aae54ce8135408b3fa33abfc3cb384eb0
appimagetool_sha_aarch64=f0837e7448a0c1e4e650a93bb3e85802546e60654ef287576f46c71c126a9158
runtime_sha_x86_64=2fca8b443c92510f1483a883f60061ad09b46b978b2631c807cd873a47ec260d
runtime_sha_aarch64=00cbdfcf917cc6c0ff6d3347d59e0ca1f7f45a6df1a428a0d6d8a78664d87444

fetch() { # url sha file
  curl -fsSL --retry 3 -o "$3" "$1"
  echo "$2  $3" | sha256sum -c --quiet -
}

appimage() {
  local a img=dist/agentyard-linux-$arch.AppImage tools work
  case $arch in amd64) a=x86_64 ;; arm64) a=aarch64 ;; esac
  tools=$(mktemp -d) work=$(mktemp -d)
  local tsha=appimagetool_sha_$a rsha=runtime_sha_$a
  fetch "https://github.com/AppImage/appimagetool/releases/download/1.9.1/appimagetool-$a.AppImage" "${!tsha}" "$tools/appimagetool"
  fetch "https://github.com/AppImage/type2-runtime/releases/download/20251108/runtime-$a" "${!rsha}" "$tools/runtime"
  chmod +x "$tools/appimagetool"
  local dir=$work/agentyard.AppDir
  mkdir -p "$dir/usr/lib"
  cp -a "$out/agentyard" "$dir/usr/lib/agentyard"
  install -m 755 gui/build/linux/appimage/AppRun "$dir/AppRun"
  cp gui/build/appicon.png "$dir/agentyard.png"
  ln -s agentyard.png "$dir/.DirIcon"
  # The hicolor set too, so a desktop that installs the AppImage's icon
  # (appimaged, AppImageLauncher, Gear Lever) has one for every size
  # instead of scaling the 1024px PNG. wails3 makes only the PNGs here:
  # the empty Windows and Mac outputs keep it off the tracked icons.
  gui/.bin/wails3 generate icons -input gui/build/appicon.png -windowsfilename "" -macfilename "" -linuxoutputdir "$work/icons"
  local png size
  for png in "$work"/icons/*x*.png; do
    size=$(basename "$png" .png)
    mkdir -p "$dir/usr/share/icons/hicolor/$size/apps"
    cp "$png" "$dir/usr/share/icons/hicolor/$size/apps/agentyard.png"
  done
  [ -f "$dir/usr/share/icons/hicolor/512x512/apps/agentyard.png" ] || { echo "no hicolor icons from wails3" >&2; exit 1; }
  cat > "$dir/agentyard.desktop" <<DESKTOP
[Desktop Entry]
Type=Application
Name=agentyard
Comment=Coding agents in their own sandboxes, linked across machines
Exec=agentyard-gui %u
Icon=agentyard
Categories=Development;
Terminal=false
StartupWMClass=agentyard-gui
DESKTOP
  rm -f "$img"
  # The runner has no FUSE: the tool runs extracted.
  APPIMAGE_EXTRACT_AND_RUN=1 ARCH=$a "$tools/appimagetool" --no-appstream --runtime-file "$tools/runtime" "$dir" "$img"
  rm -rf "$tools" "$work"
  echo "built $img"
}

case $goos in
darwin) dmg ;;
windows) nsis ;;
linux) appimage ;;
*) echo "no installer for $goos" ;;
esac
