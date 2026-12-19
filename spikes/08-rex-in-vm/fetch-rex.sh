#!/bin/sh
# Download the Rex 1.0.1 linux/arm64 .deb into its own directory on the host and check it.
# Nothing is installed on the Mac; the file is mounted read-only into the build VM.
set -eu
DL="$HOME/.agentyard-spike/p8/dl-deb"
SHA=17e27134ab9568cac696ab0661597b4d7789d606fb035dc684b6e2d9e86f280a
mkdir -p "$DL"
[ -f "$DL/rex_1.0.1_arm64.deb" ] || curl -fsSL -o "$DL/rex_1.0.1_arm64.deb" \
  https://pkgs.superlogical.com/rex/apt/pool/main/r/rex/rex_1.0.1_arm64.deb
echo "$SHA  $DL/rex_1.0.1_arm64.deb" | shasum -a 256 -c -
