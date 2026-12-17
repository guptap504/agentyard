#!/bin/sh
# egress-drive.sh <machine> <rex-label> <logfile> : scripted interactive Claude session for the egress survey
# Phases are stamped (UTC) in <logfile> so egress-events can be attributed.
M="$1"; B="$2"; L="$3"; S=sm-p6
mark(){ echo "$(date -u +%H:%M:%S) $*" >> "$L"; }
say(){ rex send -s $S -b $B "$1"; sleep 0.4; rex send-key -s $S -b $B enter; }
cap(){ rex capture -s $S -b $B --trim | grep -v '^\s*$' | tail -${1:-12} >> "$L"; }
: > "$L"
mark start; rex run -s $S --label $B --focus=false -- smolvm machine exec -it --name $M -- claude --model haiku >/dev/null
sleep 1; rex block call -s $S -b $B resize '{"columns":120,"rows":40}' >/dev/null; sleep 20; cap 6
mark tooluse; say 'Run ls -la /workspace with the Bash tool, then read README.md, then summarise it in one line.'; sleep 30; cap 10
mark webfetch; say 'Use the WebFetch tool to fetch https://example.com and tell me the page title.'; sleep 40; cap 12
mark websearch; say 'Use the WebSearch tool to search for "smolvm" and give one result title.'; sleep 30; cap 10
mark login; say '/login'; sleep 10; cap 20; rex send-key -s $S -b $B escape; sleep 2; rex send-key -s $S -b $B escape; sleep 1
mark idle; sleep 30
mark exit; say '/exit'; sleep 3; mark done
