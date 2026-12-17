#!/bin/sh
# egress-summary.sh <machine> : denied egress grouped by destination (count, first, last)
smolvm machine egress-events --name "$1" --limit 10000 --json |
  jq -r 'group_by(.dest) | map({dest: .[0].dest, op: ([.[].operation]|unique|join(",")), n: length, first: .[0].timestamp, last: .[-1].timestamp})
         | sort_by(.first)[] | "\(.first)  \(.op)\t\(.n)\t\(.dest)"'
