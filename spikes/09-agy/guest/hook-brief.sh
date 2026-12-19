#!/bin/sh
# SessionStart: capture like hook-cap.sh, then inject the agentyard brief (agy's injectSteps contract).
/opt/agentyard/hook-cap.sh SessionStart-brief >/dev/null
printf '%s' '{"injectSteps":[{"systemMessage":{"systemMessage":"AGENTYARD-BRIEF: You are sm-p9-a in a agentyard mesh. Peers: backend (idle). Use a2a_send_task to ask a peer."}}]}'
