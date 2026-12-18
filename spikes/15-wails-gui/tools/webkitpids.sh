#!/bin/sh
# webkitpids.sh <before-file>: WebKit helper processes that weren't running
# when <before-file> was written (ours: started with the app).
pgrep -f 'com.apple.WebKit' | sort > "$1.now"
comm -13 "$1" "$1.now"
