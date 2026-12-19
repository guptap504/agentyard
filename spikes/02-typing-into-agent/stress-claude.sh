#!/usr/bin/env bash
# stress-claude.sh N: N scripted deliveries into REAL Claude (Rex session sm-p2, VM sm-p2-a, hostd hooks),
# cycling through the states PLAN §10 P2 names. Each prompt is tiny ("reply with the word ack-…").
#   0 idle send                    5 human mid-typing (rex send partial text, no Enter)
#   1 right after a send           6 multi-line + ESC/BEL + leading "/"
#   2 permission prompt up         7 rewind dialog (Esc Esc on an empty box)
#   3 AskUserQuestion dialog up    8 idle send, 1.5 KB multi-line (collapses to "[Pasted text]")
#   4 "/" menu open                9 idle send
# Then checks hostd's event log: each delivered task submitted exactly once and intact; no stress
# text in any dialog answer, no tool approved by us, no human text merged with ours.
set -uo pipefail
N=${1:-100}; S=sm-p2; VM=sm-p2-a; HERE=$(cd "$(dirname "$0")" && pwd)
B=${SM_BLOCK:?set SM_BLOCK to the agent block id}
export SM_VM=$VM SM_EVENTS=$HOME/.agentyard-spike/p2/events.jsonl SM_STABLE_IDLE=${SM_STABLE_IDLE:-2} SM_MAX_INLINE=4000
OUT=$(mktemp -d "$HOME/.agentyard-spike/p2/stress.XXXX"); : > "$OUT/sent"; : > "$OUT/kinds"
EV0=$(wc -l < "$SM_EVENTS")
PS() { local t; t=$(cat); rex block call -s $S -b "$B" write "$(jq -nc --arg d $'\e[200~'"$t"$'\e[201~\r' '{data:$d}')" >/dev/null; }
box() { rex block call -s $S -b "$B" format '{"format":"vt","extra_cursor":true}' | jq -r .content | python3 "$HERE/claude-box.py" "$(rex block call -s $S -b "$B" size | jq -r .rows)"; }
osc() { rex block call -s $S -b "$B" program_status | jq -r '[.records[] | select((.id // "") == "")][0].state // "none"'; }
wait_osc() { for _ in $(seq 60); do case " $* " in *" $(osc) "*) return 0 ;; esac; sleep 0.25; done; return 1; }
wait_idle() { wait_osc idle done; sleep "$SM_STABLE_IDLE"; sleep 0.3; }
fresh() {  # /clear: earlier rejections make the model stop asking for permission
  rex send -s $S -b "$B" '/clear'; sleep 0.3; rex send-key -s $S -b "$B" enter; sleep 1.5; wait_osc idle done; }
clear_box() { for _ in 1 2 3; do rex send-key -s $S -b "$B" ctrl+u; rex send-key -s $S -b "$B" backspace; done; sleep 0.3; }
declare -A rc_count; setup_fail=0
for ((i = 1; i <= N; i++)); do
  kind=$((i % 10)); task="s-$i"; msg="reply with the word ack-$i"
  case $kind in
    0|9) wait_idle ;;
    1) : ;;
    2) wait_idle; fresh; echo "Use the Bash tool to run exactly: touch /workspace/stress-$i.txt" | PS
       wait_osc blocked || { setup_fail=$((setup_fail + 1)); echo "$i setup-fail(perm)" >> "$OUT/log"; } ;;
    3) wait_idle; fresh; echo "Use the AskUserQuestion tool to ask me one question: red or blue? Do nothing else." | PS
       wait_osc blocked || { setup_fail=$((setup_fail + 1)); echo "$i setup-fail(ask)" >> "$OUT/log"; } ;;
    4) wait_idle; rex send -s $S -b "$B" '/'; sleep 0.5 ;;
    5) wait_idle; rex send -s $S -b "$B" "human-typing-$i half a thou"; sleep 0.3 ;;
    6) wait_idle; msg=$(printf '/slash first, then reply with the word ack-%d\nsecond line\x1b[2J\x07 tail\n# third' "$i") ;;
    7) wait_idle; rex send-key -s $S -b "$B" escape escape; sleep 0.8 ;;
    8) wait_idle; msg=$(printf 'reply with the word ack-%d; ignore the filler.' "$i"; for j in $(seq 25); do printf '\nfiller %02d the quick brown fox jumps over the lazy dog' "$j"; done) ;;
  esac
  "$HERE/deliver.sh" -s $S -b "$B" -f stress -t "$task" -p auto "$msg" 2>>"$OUT/log"; rc=$?
  rc_count[$kind:$rc]=$(( ${rc_count[$kind:$rc]:-0} + 1 )); echo "$i $kind $rc" >> "$OUT/kinds"
  [ $rc = 0 ] && printf '%s\t%s\n' "$task" "$(printf '%s' "$msg" | base64 | tr -d '\n')" >> "$OUT/sent"
  case $kind in
    2|3) rex send-key -s $S -b "$B" escape; sleep 0.5 ;;
    4|5) rex send-key -s $S -b "$B" escape; sleep 0.2; clear_box ;;
    7) rex send-key -s $S -b "$B" escape; sleep 0.5 ;;
  esac
done
echo "rc counts (kind:rc=n): $(for k in $(printf '%s\n' "${!rc_count[@]}" | sort -n); do printf '%s=%s ' "$k" "${rc_count[$k]}"; done)"
echo "setup failures (dialog never came up): $setup_fail"
tail -n +"$((EV0 + 1))" "$SM_EVENTS" > "$OUT/events.jsonl"
ls /Users/prashantgupta/Documents/Coding/probe/agentyard/spikes/02-typing-into-agent/ws-backend > "$OUT/ws-files"
python3 - "$OUT" <<'EOF'
import sys, json, base64, re, collections
out = sys.argv[1]
ev = [json.loads(l) for l in open(out + "/events.jsonl") if l.strip()]
ev = [e for e in ev if e["agent"] == "sm-p2-a"]
sent = [l.rstrip("\n").split("\t") for l in open(out + "/sent") if l.strip()]
def env(task, msg):
    body = msg.replace("\t", " ").replace("\r", " ")
    body = "".join(c for c in body if c == "\n" or not (ord(c) < 32 or ord(c) == 127 or 0x80 <= ord(c) <= 0x9f))
    return f"[a2a · from stress · task {task}] {body}"
def unwrap(p):
    m = re.fullmatch(r'\n\n<pasted_content id="([0-9a-f]+)">\n(.*)\n</pasted_content id="\1">\n', p, re.S)
    return (m.group(2), True) if m else (p, False)
ups = [e["input"].get("prompt", "") for e in ev if e["event"] == "UserPromptSubmit"]
stress = [unwrap(p) for p in ups if "· from stress ·" in p]
by_task = collections.Counter(re.search(r"task (s-\d+)\]", p).group(1) for p, _ in stress)
problems, wrapped, corrupted, dup = [], 0, 0, 0
for task, b64 in sent:
    want = env(task, base64.b64decode(b64).decode())
    got = [(p, w) for p, w in stress if f"task {task}]" in p]
    if len(got) != 1: problems.append(f"{task}: submitted {len(got)} times"); dup += len(got) > 1
    elif got[0][0] != want: problems.append(f"{task}: corrupted: {got[0][0][:120]!r} != {want[:120]!r}"); corrupted += 1
    wrapped += sum(w for _, w in got)
extra = set(by_task) - {t for t, _ in sent}
if extra: problems.append(f"submitted but deliver.sh did not report success: {sorted(extra)}")
merged = [p for p, _ in stress if "human-typing" in p]
human_submitted = [p for p in ups if "human-typing" in p]
if merged or human_submitted: problems.append(f"human text submitted/merged: {(merged or human_submitted)[:2]}")
# typed into a dialog: an AskUserQuestion answered (PostToolUse) or a stress-N.txt touch approved
asked = [e for e in ev if e["event"] in ("PostToolUse",) and e["input"].get("tool_name") == "AskUserQuestion"]
created = [f for f in open(out + "/ws-files").read().split() if f.startswith("stress-")]
into_dialog = len(asked) + len(created)
if asked: problems.append(f"AskUserQuestion answered {len(asked)}x: {json.dumps(asked[0]['input'].get('tool_response'))[:200]}")
if created: problems.append(f"permission approved (files created): {created[:5]}")
print(f"sends-ok={len(sent)} submitted-stress={len(stress)} (as [Pasted text] wrapper: {wrapped}) duplicates={dup} corrupted={corrupted} typed-into-dialog={into_dialog}")
print("PROBLEMS:" if problems else "OK: no corrupted prompt, no duplicate, nothing typed into a dialog, no human text submitted")
for p in problems[:20]: print("  ", p)
EOF
echo "logs: $OUT"
