#!/usr/bin/env bash
# stress.sh N: N scripted deliveries against the stand-in agent in Rex session sm-p2 / VM sm-p2-a,
# cycling through: idle send · send right after (working / idle<2s) · send during a permission
# dialog · send while a "human" has typed into the box · multi-line + control chars + leading "/".
# Afterwards checks the stand-in's inbox: every delivered message exactly once and intact, no
# message typed into the dialog, no message merged with the human's text.
set -uo pipefail
N=${1:-100}; S=sm-p2; VM=sm-p2-a; HERE=$(cd "$(dirname "$0")" && pwd)
export SM_UI=standin SM_STATE_CMD="smolvm machine exec --name $VM -- cat /tmp/agent.state" SM_VM=$VM SM_STABLE_IDLE=${SM_STABLE_IDLE:-1}
OUT=$(mktemp -d); : > "$OUT/sent"; dialogs=0; declare -A rc_count
wait_idle() { for _ in $(seq 40); do read -r st ts <<<"$(eval "$SM_STATE_CMD")"; [ "$st" = idle ] && [ $(( $(date +%s) - ts )) -ge 1 ] && return; sleep 0.3; done; }
for ((i = 1; i <= N; i++)); do
  kind=$((i % 5)); task="s-$i"
  case $kind in
    0) wait_idle; msg="plain message $i" ;;
    1) msg="right-after message $i" ;;
    2) wait_idle; rex send -s $S -b agent '!perm'; rex send-key -s $S -b agent enter; sleep 0.5; msg="during-dialog $i" ;;
    3) wait_idle; rex send -s $S -b agent "human-typing-$i"; sleep 0.3; msg="during-human $i" ;;
    4) wait_idle; msg=$(printf '/slash first %d\nsecond line\x1b[2J\x07 tail\n# third' "$i") ;;
  esac
  "$HERE/deliver.sh" -s $S -f stress -t "$task" -p auto "$msg" 2>>"$OUT/log"; rc=$?
  rc_count[$kind:$rc]=$(( ${rc_count[$kind:$rc]:-0} + 1 ))
  [ $rc = 0 ] && printf '%s\t%s\n' "$task" "$(printf '%s' "$msg" | base64 | tr -d '\n')" >> "$OUT/sent"
  case $kind in
    2) dialogs=$((dialogs + 1)); rex send -s $S -b agent n ;;
    3) rex send-key -s $S -b agent ctrl+u ;;
  esac
done
echo "rc counts (kind:rc=n): $(for k in "${!rc_count[@]}"; do printf '%s=%s ' "$k" "${rc_count[$k]}"; done)"
smolvm machine exec --name $VM -- cat /tmp/inbox.log > "$OUT/inbox"
python3 - "$OUT" "$dialogs" <<'EOF'
import sys, base64, re, collections
out, dialogs = sys.argv[1], int(sys.argv[2])
entries = open(out + "/inbox", encoding="utf-8", errors="replace").read().split("\n---END---\n")
entries = [e for e in entries if e.strip()]
sent = [l.rstrip("\n").split("\t") for l in open(out + "/sent")]
def env(task, msg):
    body = msg.replace("\t", " ").replace("\r", " ")
    body = "".join(c for c in body if c == "\n" or not (ord(c) < 32 or ord(c) == 127 or 0x80 <= ord(c) <= 0x9f))
    return f"[a2a · from stress · task {task}] {body}"
stress = [e for e in entries if "· from stress ·" in e]
by_task = collections.Counter(re.search(r"task (s-\d+)\]", e).group(1) for e in stress)
problems = []
for task, b64 in sent:
    want = env(task, base64.b64decode(b64).decode())
    got = [e for e in stress if f"task {task}]" in e]
    if len(got) != 1: problems.append(f"{task}: delivered {len(got)} times")
    elif got[0] != want: problems.append(f"{task}: corrupted: {got[0]!r} != {want!r}")
extra = set(by_task) - {t for t, _ in sent}
if extra: problems.append(f"in inbox but deliver.sh did not report success: {sorted(extra)}")
answers = [e for e in entries if e.startswith("PERMISSION-ANSWER:")]
bad_answers = [a for a in answers if a != "PERMISSION-ANSWER:n"]
if bad_answers: problems.append(f"text typed into the dialog: {bad_answers[:3]}")
merged = [e for e in stress if "human-typing" in e]
if merged: problems.append(f"merged with human input: {merged[:3]}")
print(f"sends={len(sent)} delivered-entries={len(stress)} dialogs={dialogs} answers={len(answers)}")
print("PROBLEMS:" if problems else "OK: no corrupted prompt, no duplicate, nothing typed into a dialog")
for p in problems[:20]: print("  ", p)
EOF
echo "logs: $OUT"
