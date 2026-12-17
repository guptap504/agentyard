#!/bin/sh
# SessionStart: capture like hook-cap.sh, then inject the smolmesh brief (agy's injectSteps contract).
/opt/smolmesh/hook-cap.sh SessionStart-brief >/dev/null
printf '%s' '{"injectSteps":[{"systemMessage":{"systemMessage":"SMOLMESH-BRIEF: You are sm-p9-a in a smolmesh mesh. Peers: backend (idle). Use a2a_send_task to ask a peer."}}]}'
