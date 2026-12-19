#!/bin/sh
# keytest.sh <widget>: the same key sequence into the keylog windows (legacy,
# then kitty protocol) and app shortcuts between them; prints what the
# programs received and which app actions fired.
set -eu
cd "$(dirname "$0")/.."
P=$HOME/.agentyard-spike/p15
: > "$P/keylog.txt"; : > "$P/keylog-kitty.txt"
./p15.sh run WAILSGUI_WIDGET="$1" WAILSGUI_DEMO=1 >/dev/null; sleep 3
ORD="text:A1 ctrl+c ctrl+b esc up down left right alt+x alt+b shift+return return ctrl+[ ctrl+\\ ctrl+i tab text:é text:Z9"
./p15.sh keys cmd+k sleep:400 text:"keylog" sleep:300 return sleep:1200 $ORD sleep:300 \
  cmd+1 sleep:400 cmd+k sleep:400 text:"b kitty" sleep:300 return sleep:1200 $ORD sleep:300 \
  cmd+j sleep:300 "cmd+[" "cmd+]" "cmd+shift+]" "cmd+shift+[" cmd+down cmd+up cmd+2 sleep:500
./p15.sh js 'window.__p15.actions'
echo "legacy:"; tr '\n' ' ' < "$P/keylog.txt"; echo
echo "kitty:";  tr '\n' ' ' < "$P/keylog-kitty.txt"; echo
