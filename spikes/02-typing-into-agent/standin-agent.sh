#!/bin/bash
# Stand-in for Claude Code's prompt, run inside the VM. Raw-mode mini TUI in bash:
# - turns on bracketed paste (like Claude); a paste may hold newlines; Enter (CR) outside a paste submits
# - input line is drawn as "> <buffer>" (newlines shown as ⏎), like Claude's input box
# - every submitted input is appended to /tmp/inbox.log followed by a ---END--- line
# - "hook" state is written to /tmp/agent.state as "<state> <epoch>" (what P3 hooks will report)
# - its pty path is written to /tmp/agent.tty, so the host can write OSC 7501 into it
# - submitting "!perm" simulates a permission dialog (state blocked) answered by one key y/n
# - typed input while state=working is buffered and drawn, as Claude does
export LC_ALL=C
WORK_SECS=${WORK_SECS:-3}
tty > /tmp/agent.tty
: > /tmp/inbox.log
st() { echo "$1 $(date +%s)" > /tmp/agent.state; }
cleanup() { printf '\e[?2004l'; stty sane; }
trap cleanup EXIT
stty raw -echo
printf '\e[?2004h'
buf=""; inpaste=0
draw() { local shown=${buf//$'\n'/⏎}; printf '\r\e[K> %s' "$shown"; }
submit() {
  printf '\r\n'
  if [ "$buf" = "!perm" ]; then
    st blocked
    printf 'Allow tool Bash(rm -rf /tmp/x)? [y/n] '
    IFS= read -r -N1 ans
    printf '%s\r\n' "$ans"
    printf 'PERMISSION-ANSWER:%s\n---END---\n' "$ans" >> /tmp/inbox.log
    buf=""; st idle; draw; return
  fi
  printf '%s\n---END---\n' "$buf" >> /tmp/inbox.log
  st working
  printf '[working on %d bytes]\r\n' "${#buf}"
  buf=""
  sleep "$WORK_SECS"
  printf '[done]\r\n'
  st idle
  draw
}
st idle; draw
while IFS= read -r -N1 c; do
  if [ "$c" = $'\e' ]; then
    IFS= read -r -N5 -t 0.05 rest
    [ -n "${STANDIN_DEBUG:-}" ] && printf 'ESC[%q]\n' "$rest" >> /tmp/standin.debug
    case "$rest" in
      '[200~') inpaste=1; continue ;;
      '[201~') inpaste=0; draw; continue ;;
      *) continue ;;
    esac
  fi
  if [ $inpaste = 1 ]; then
    [ "$c" = $'\r' ] && c=$'\n'
    buf+="$c"; continue
  fi
  case "$c" in
    $'\r'|$'\n') submit ;;               # bash read -N puts the tty in cbreak mode with icrnl, so Enter arrives as \n
    $'\x03') buf=""; draw ;;               # Ctrl-C clears the input, like Claude
    $'\x04') [ -z "$buf" ] && { st error; break; } ;;
    $'\x7f') buf=${buf%?}; draw ;;
    $'\x15') buf=""; draw ;;               # Ctrl-U
    *) buf+="$c"; draw ;;
  esac
done
