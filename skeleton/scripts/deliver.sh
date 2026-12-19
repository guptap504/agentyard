#!/usr/bin/env bash
# deliver.sh (walking-skeleton copy of spikes/02-typing-into-agent/deliver.sh; changes marked SKEL)
# deliver.sh: put one agentyard message into an agent's prompt, applying PLAN.md §3 guards.
# Spike code (P2). Needs: rex (1.0.1 tested), jq, python3. Not for import into the real project.
#
# usage: deliver.sh -s SESSION [-b BLOCK] [-f FROM] [-t TASK] [-p ask|auto|queue] [MESSAGE]
#        (MESSAGE from stdin when omitted)
#
# State comes from two places, and both must agree (part 2, real Claude 2.1.351):
#   1. agentyard hooks: hostd's state file "<state> <since_s> <seq> <event> <last_ms> <since_ms>"
#      (SM_HOOK_STATE, default ~/.agentyard-spike/agents/$SM_VM.state)
#   2. Claude's own OSC 7501 status, which Claude writes to its tty and Rex keeps as the block's
#      root program_status record (idle/working/done/blocked, app=claude-code)
#   Hooks miss Esc-interrupts (no Stop fires; the hook state stays blocked/working), OSC misses
#   nothing seen so far, but is undocumented. Rule: same state → use it; OSC idle/done set after the
#   hook state began → treat as idle (interrupt); any other disagreement → queue.
#   SM_STATE_CMD overrides both (prints "<state> <since_s>"), for the stand-in agent.
# Env:
#   SM_VM          VM name (badges: OSC 7501 written into the guest pty of the `claude` process)
#   SM_EVENTS      hostd -log JSONL; used to confirm (UserPromptSubmit carrying our task header)
#   SM_UI          claude (default: claude-box.py reads the input box) | standin (SM_PROMPT_RE)
#   SM_STABLE_IDLE seconds idle before a send (2)       SM_QUIET     seconds between input samples (1)
#   SM_CONFIRM     seconds to wait for confirmation (8) SM_MAX_INLINE bytes pasted in full (2000)
#   SM_FORCE_WRITE=1  ignore `rex send --submit` even if this rex has it
#
# exit: 0 delivered and confirmed · 75 not delivered now, queue it (reason on stderr)
#       2 sent but not confirmed (badge raised) · 3 target not running · 1 usage/other error
set -uo pipefail
HERE=$(cd "$(dirname "$0")" && pwd)

SESSION="" BLOCK="agent" FROM="unknown" TASK="t-0" POLICY="ask" KIND="a2a"  # SKEL: -k header kind ("a2a" | "a2a reply")
while getopts "s:b:f:t:p:k:" o; do
  case $o in s) SESSION=$OPTARG ;; b) BLOCK=$OPTARG ;; f) FROM=$OPTARG ;; t) TASK=$OPTARG ;; p) POLICY=$OPTARG ;; k) KIND=$OPTARG ;; *) exit 1 ;; esac
done
shift $((OPTIND - 1))
[ -n "$SESSION" ] || { echo "usage: deliver.sh -s SESSION [-b BLOCK] [-f FROM] [-t TASK] [-p ask|auto|queue] [MESSAGE]" >&2; exit 1; }
if [ $# -gt 0 ]; then MSG="$*"; else MSG=$(cat); fi

UI=${SM_UI:-claude}; PROMPT_RE=${SM_PROMPT_RE:-'^> ?$'}
STABLE_IDLE=${SM_STABLE_IDLE:-2}; QUIET=${SM_QUIET:-1}; CONFIRM=${SM_CONFIRM:-8}; MAX_INLINE=${SM_MAX_INLINE:-2000}
HOOK_STATE=${SM_HOOK_STATE:-$HOME/.agentyard-spike/agents/${SM_VM:-none}.state}

log()   { printf 'deliver: %s\n' "$*" >&2; }
queue() { log "QUEUE: $*"; exit 75; }

# ---------- target resolution (labels aren't unique in Rex: resolve once, then use full IDs) ----------
INSPECT=$(rex block inspect -s "$SESSION" "$BLOCK" --json 2>&1) || { log "no block '$BLOCK' in '$SESSION': $INSPECT"; exit 3; }
BID=$(jq -r .block.block_id <<<"$INSPECT"); WID=$(jq -r .block.window_id <<<"$INSPECT")
SID=$(jq -r .session_id <<<"$INSPECT")
bcall() { rex block call -s "$SID" -b "$BID" "$@"; }

alive() {  # rex send to a dead --keep-open pane succeeds silently, so check the child first
  bcall process | jq -e '.last_exit == null and .child != null' >/dev/null
}

# ---------- agent state (guard 1): hooks + Claude's own OSC 7501 ----------
STATE="" SINCE=0 WHY=""
osc_state() {  # "<state> <updated_ms>" of the root record Claude reports, or "none 0"
  bcall program_status | python3 -c '
import json, sys, datetime
r = [x for x in json.load(sys.stdin).get("records", []) if not x.get("id") and x.get("app") == "claude-code"]
print("none 0" if not r else "%s %d" % (r[0]["state"], datetime.datetime.fromisoformat(r[0]["updated_at"]).timestamp() * 1000))
' 2>/dev/null || echo "none 0"
}
read_state() {  # sets STATE and SINCE (epoch s)
  if [ -n "${SM_STATE_CMD:-}" ]; then read -r STATE SINCE _ <<<"$(eval "$SM_STATE_CMD" 2>/dev/null || echo unknown 0)"; return; fi
  local hs=none hsince=0 hseq hev hms=0 hsms=0 os oms
  [ -f "$HOOK_STATE" ] && read -r hs hsince hseq hev hms hsms <"$HOOK_STATE"; hsms=${hsms:-$(( (hsince + 1) * 1000 ))}
  read -r os oms <<<"$(osc_state)"
  [ "$os" = done ] && os=idle
  if [ "$hs" = none ] && [ "$os" = none ]; then STATE=unknown; SINCE=0
  elif [ "$os" = none ]; then STATE=$hs; SINCE=$hsince
  elif [ "$hs" = none ]; then STATE=$os; SINCE=$((oms / 1000))
  elif [ "$hs" = "$os" ]; then STATE=$hs; SINCE=$(( hsince > oms / 1000 ? hsince : oms / 1000 ))
  elif [ "$os" = idle ] && [ "$oms" -gt "$hsms" ] && { [ "$hs" = blocked ] || [ "$hs" = working ]; }; then
    # Esc / interrupt / auto-denied permission: Claude went idle after the hook state began, and no
    # Stop hook came. Compare with the state's start (ms), not the last hook: Notification
    # (permission_prompt) lands ~6 s after the dialog, often after the Esc.
    STATE=idle; SINCE=$((oms / 1000))
  else STATE="disagree(hook=$hs,osc=$os)"; SINCE=0; fi
}
stable_idle() {
  read_state
  [ "$STATE" = idle ] || { WHY="state=$STATE"; return 1; }
  [ $(( $(date +%s) - SINCE )) -ge "$STABLE_IDLE" ] || { WHY="idle for <${STABLE_IDLE}s"; return 1; }
}

# ---------- screen: the input box (guard 2) ----------
BOX=""
read_box() {  # sets BOX to claude-box.py's verdict; returns 0 iff empty
  local rows; rows=$(bcall size | jq -r .rows)
  if [ "$UI" = standin ]; then
    local vt row; vt=$(bcall format '{"format":"vt","extra_cursor":true,"area":{"from":{"tag":"active","x":0,"y":0}}}' | jq -r .content)
    row=$(printf '%s' "$vt" | grep -ao $'\e\\[[0-9]*;[0-9]*H$' | tail -1 | tr -dc '0-9;' | cut -d';' -f1)
    BOX=$(bcall format '{"format":"text"}' | jq -r .content | tail -n "$rows" | sed -n "${row:-1}p" | sed 's/[[:space:]]*$//')
    grep -Eq "$PROMPT_RE" <<<"$BOX"; return
  fi
  BOX=$(bcall format '{"format":"vt","extra_cursor":true}' | jq -r .content | python3 "$HERE/claude-box.py" "$rows")
}

# ---------- human presence (what Rex 1.0.1 exposes; see README) ----------
app_attached() { rex api call -s "$SID" session.list_clients | jq -e '[.clients[]? | select(.info.kind == "app")] | length > 0' >/dev/null; }
target_focused() {
  rex api call -s "$SID" session.view |
    jq -e --arg w "$WID" --arg b "$BID" '.active_window_id == $w and ([.windows[] | select(.window_id == $w) | .focused_block_id][0] == $b)' >/dev/null
}

# ---------- badge: OSC 7501 child record written into the guest pty from outside ----------
badge() {  # badge STATE MSG
  [ -n "${SM_VM:-}" ] || { log "badge (no SM_VM): $2"; return; }
  local m; m=$(printf '%s' "$2" | tr -d '\000-\037\177' | head -c 1500 | base64 | tr -d '\n')
  local kind=""; [ "$1" = blocked ] && kind=":kind=question"
  # the guest pty is claude's stdin (/dev/pts/N; each `exec -it` gets its own)
  smolvm machine exec --name "$SM_VM" -- sh -c "p=\$(readlink /proc/\$(pgrep -xo claude)/fd/0) && printf '\033]7501;state=$1$kind:id=agentyard:app=agentyard:msg=$m\033\\\\' > \"\$p\"" 2>/dev/null
  log "badge raised: $1 $2"
}

# ================================ guards ================================
alive || { log "target block is not running a program"; exit 3; }

stable_idle || {
  case $STATE in
    blocked) queue "agent is blocked (permission/question/dialog): never type into a dialog" ;;
    error)   badge error "message from $FROM waiting (agent in error)"; queue "agent in error" ;;
    *)       queue "$WHY" ;;
  esac
}

# (Claude 2.1.351 always runs on the alternate screen, so the part-1 "primary screen" guard is gone;
#  the box parser decides whether the prompt is showing.)
read_box || {
  case $BOX in
    none*) queue "no input box on screen (${BOX#none	}): a dialog or menu is up" ;;
  esac
  if app_attached && target_focused; then hu="human typing"; else hu="unsent input"; fi
  [ "$POLICY" != queue ] && [ -z "${SM_NO_BADGE:-}" ] && badge blocked "$FROM → $TASK waiting (input box not empty)"  # SKEL: auto too
  queue "$hu in input box: '${BOX#text	}'"
}
box1=$BOX

present=0; app_attached && target_focused && present=1
if [ $present = 1 ]; then
  case $POLICY in
    queue) queue "pane focused by a Rex app client; inbound=queue" ;;
    ask)   badge blocked "$FROM → task $TASK: $(printf '%s' "$MSG" | head -c 80)"
           queue "pane focused by a Rex app client; inbound=ask (accept to deliver)" ;;
    auto)  sleep "$QUIET"; read_box; [ "$BOX" = "$box1" ] || queue "input box changed in the last ${QUIET}s (typing)" ;;
  esac
fi

# ---------- envelope (guard 3) and size (guard 6) ----------
body=$(printf '%s' "$MSG" | tr '\t\r' '  ' | tr -d '\000-\010\013-\037\177')   # keep \n only
body=$(printf '%s' "$body" | LC_ALL=C sed $'s/\xc2[\x80-\x9f]//g')               # C1 controls
ENV="[$KIND · from $FROM · task $TASK] $body"  # SKEL: kind
if [ "$(printf '%s' "$ENV" | wc -c)" -gt "$MAX_INLINE" ]; then
  ENV="[$KIND · from $FROM · task $TASK] New message ($(printf '%s' "$body" | wc -c | tr -d ' ') bytes). Run a2a_check_inbox for the full text."
fi
HDR="· task $TASK]"
# prebuild the write payload so the gap between the last check and the write is one rex call
if bcall modes | jq -e '.modes[] | select(.name == "bracketed_paste") | .set' >/dev/null; then
  DATA=$(jq -nc --arg d $'\e[200~'"$ENV"$'\e[201~\r' '{data:$d}')
else
  DATA=$(jq -nc --arg d "${ENV//$'\n'/ }"$'\r' '{data:$d}')   # no bracketed paste: one line only
fi

# ---------- last-moment re-check (guard 1 again, guard 2 again) ----------
HAS_SUBMIT=0; [ -z "${SM_FORCE_WRITE:-}" ] && rex send --help 2>&1 | grep -q -- '--submit' && HAS_SUBMIT=1
stable_idle || queue "re-check: $WHY"
read_box || queue "re-check: input box now '$BOX'"

# ---------- one-step send (guard 4) ----------
send_once() {
  if [ $HAS_SUBMIT = 1 ]; then
    printf '%s' "$ENV" | rex send --submit -s "$SID" -b "$BID"; return
  fi
  # Rex 1.0.1 has no --submit and no terminal `input` method. One `write` call is one input:
  # bracketed-paste markers + text + CR, so nothing can land between paste and Enter.
  bcall write "$DATA" >/dev/null
}

submitted() {  # a UserPromptSubmit carrying our header was logged after the send (line-count based)
  [ -n "${SM_EVENTS:-}" ] && [ -f "$SM_EVENTS" ] || return 2
  tail -n +"$((EV_BEFORE + 1))" "$SM_EVENTS" | jq -e --arg h "$HDR" --arg a "${SM_AGENT:-${SM_VM:-}}" '
    select(.event == "UserPromptSubmit" and (.agent == $a or $a == "") and ((.input.prompt // "") | contains($h)))' >/dev/null 2>&1
}
confirm() {
  local i
  for ((i = 0; i < CONFIRM * 4; i++)); do
    submitted; case $? in 0) return 0 ;; 2) read_state; [ "$STATE" = working ] && return 0 ;; esac
    sleep 0.25
  done
  return 1
}

EV_BEFORE=$( [ -f "${SM_EVENTS:-/nonexistent}" ] && wc -l < "$SM_EVENTS" || echo 0); send_once
confirm && { log "delivered and confirmed ($(printf '%s' "$ENV" | wc -c | tr -d ' ') bytes)"; exit 0; }
# Retry once, only if nothing of ours reached Claude: no UserPromptSubmit with our header, the box is
# empty, and Claude isn't working. (Pastes over 3 lines or ~1000 chars show as "[Pasted text #N]",
# so the header is NOT visible on screen; the part-1 screen check would have double-sent.)
read_state
if ! submitted && read_box && [ "$STATE" != working ]; then
  log "not confirmed and input box empty: retrying once"
  send_once; confirm && { log "delivered on retry"; exit 0; }
fi
badge error "delivery of $TASK from $FROM not confirmed"
exit 2
