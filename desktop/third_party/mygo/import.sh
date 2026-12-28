#!/bin/bash
# import.sh VERSION: puts the parts of MyGo that keep.txt lists here, as
# published, without our patches (PATCHES.md says how to move to a new
# version). It replaces every file but ours.
# import.sh VERSION -diff: prints our patches, as a diff from VERSION.
set -euo pipefail
cd "$(dirname "$0")"
version=${1:?usage: import.sh VERSION [-diff]}
mod=github.com/egoist/mygo
ours='import.sh|keep.txt|PATCHES.md'
src=$(cd "${TMPDIR:-/tmp}" && GOWORK=off go mod download -json "$mod@$version" | sed -n 's/^\t"Dir": "\(.*\)",$/\1/p')
[ -d "$src" ] || { echo "no $mod@$version" >&2; exit 1; }
src=${src//\\\\//}

out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
pkgs=() tests=()
: > "$out/files"
while read -r pkg opts; do
  case $pkg in
  ''|'#'*) continue ;;
  docs/*) echo "$pkg" >> "$out/files"; continue ;;
  esac
  pkgs+=("./$pkg")
  for f in README.md NOTICE.md LICENSE mygo-plugin.json; do
    [ ! -f "$src/$pkg/$f" ] || echo "$pkg/$f"
  done >> "$out/files"
  for o in $opts; do
    case $o in
    docs) echo "docs/$pkg.md" ;;
    tests) tests+=("./$pkg/...")
      (cd "$src" && find "$pkg" -name '*_test.go' -o -path '*/testdata/*' -type f) ;;
    esac
  done >> "$out/files"
done < keep.txt

# Every file the packages compile, on each platform and with the tags that
# mygo build and we use.
f='{{$d := .Dir}}{{range .GoFiles}}{{$d}}/{{.}}
{{end}}{{range .SFiles}}{{$d}}/{{.}}
{{end}}{{range .HFiles}}{{$d}}/{{.}}
{{end}}{{range .SysoFiles}}{{$d}}/{{.}}
{{end}}{{range .EmbedFiles}}{{$d}}/{{.}}
{{end}}{{$d}}/LICENSE
{{$d}}/NOTICE.md'
for os in darwin windows linux; do
  for arch in amd64 arm64; do
    for tags in none mygo_noinspector,mygo_nodownload,mygo_updates,mygo_updates_pq; do
      (cd "$src" && GOWORK=off GOFLAGS=-mod=readonly CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
        go list -tags "$tags" -deps -f "{{if .Module}}{{if eq .Module.Path \"$mod\"}}$f{{end}}{{end}}" "${pkgs[@]}")
      [ ${#tests[@]} = 0 ] || (cd "$src" && GOWORK=off GOFLAGS=-mod=readonly CGO_ENABLED=0 GOOS=$os GOARCH=$arch \
        go list -tags "$tags" -deps -test -f "{{if .Module}}{{if eq .Module.Path \"$mod\"}}{{if not .ForTest}}$f{{end}}{{end}}{{end}}" "${tests[@]}")
    done
  done
done | sed "s,\\\\,/,g; s,^$src/,," | grep -v '^/\|^$' >> "$out/files"
printf '%s\n' LICENSE go.mod go.sum >> "$out/files"

mkdir "$out/tree"
sed "s:^\./::" "$out/files" | sort -u | while read -r p; do
  [ -f "$src/$p" ] || continue
  mkdir -p "$out/tree/$(dirname "$p")"
  cp "$src/$p" "$out/tree/$p"
done
chmod -R u+w "$out/tree"
(cd "$out/tree" && find . -name '*.go' -exec chmod 644 {} + && GOWORK=off GOFLAGS=-mod=mod go mod tidy)

if [ "${2:-}" = -diff ]; then
  mkdir "$out/a" && mv "$out/tree" "$out/a/mygo" && mkdir "$out/b" && cp -R . "$out/b/mygo"
  (cd "$out/b/mygo" && rm -rf import.sh keep.txt PATCHES.md)
  (cd "$out" && git diff --no-index --no-prefix a/mygo b/mygo) || true
  exit
fi
ls -A | grep -vxE "$ours" | while read -r p; do rm -rf "./$p"; done
cp -R "$out/tree/." .
echo "$(find . -type f | wc -l) files, $(du -sk . | cut -f1) KB"
