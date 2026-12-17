#!/bin/sh
# tabs-test.sh <vm> [session]: the core P8 done-when, driven from the host CLI.
# Opens blocks the way a person or the app would (no command, no cwd; a split; an explicit cwd;
# a command) in a session on the Rex server inside <vm>, then asks each one where it is.
set -eu
VM="$1"; S="${2:-sm-p8}"
HERE="$(cd "$(dirname "$0")" && pwd)"
rx() { "$HERE/rx" "$VM" "$@"; }
blocks() { rx block ls -s "$S" --json | python3 -I -c 'import json,sys
d=json.load(sys.stdin); d=d.get("blocks",d) if isinstance(d,dict) else d
for x in d: print(x.get("block_id") or x.get("id"))'; }
rx ls --json 2>/dev/null | grep -q "\"$S\"" || rx new "$S" --window shell >/dev/null       # rex new from the Mac (its cwd does not exist in the VM)
rx window new -s "$S" tab2 --focus=false >/dev/null                                        # "new tab", no command
rx split -s "$S" -w tab2 >/dev/null                                                         # split, no command
rx window new -s "$S" tmp --cwd /tmp --focus=false >/dev/null                               # explicit cwd is kept
rx window new -s "$S" cmd --focus=false -- sh -c 'echo "cmd-pwd=$PWD"; exec bash -l' >/dev/null  # a command
sleep 1
for b in $(blocks); do
  rx send -s "$S" -b "$b" 'echo "[os=$(uname -s) user=$(id -un) pwd=$PWD shell=$0 term=$TERM]"'
  rx send-key -s "$S" -b "$b" enter
done
sleep 0.8
for b in $(blocks); do
  printf '%s  %s\n' "$(echo "$b" | tail -c 7)" "$(rx capture -s "$S" -b "$b" --trim | grep -E '^\[os=|cmd-pwd' | tr '\n' ' ')"
done
