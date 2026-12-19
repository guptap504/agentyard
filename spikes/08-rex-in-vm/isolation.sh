#!/bin/sh
# isolation.sh <vm>: what can the VM (and the Rex server inside it) reach?
# Starts a throwaway HTTP listener on the host's loopback (empty dir, random port) as a stand-in
# for any host service, then probes from the guest as `agent`. Never touches the user's Rex server:
# it only checks whether its socket path is visible inside the guest.
set -u
VM="$1"
SCR="$HOME/.agentyard-spike/p8/iso-www"; mkdir -p "$SCR"
PORT=$(python3 -I -c 'import socket;s=socket.socket();s.bind(("127.0.0.1",0));print(s.getsockname()[1])')
( cd "$SCR" && exec python3 -I -m http.server --bind 127.0.0.1 "$PORT" >/dev/null 2>&1 ) &
HTTPD=$!
sleep 0.5
echo "host loopback listener: 127.0.0.1:$PORT (pid $HTTPD)"
smolvm machine exec --name "$VM" -u agent -e PORT="$PORT" -- sh -c '
  probe() { printf "%-48s " "$1"; out=$(curl -sS -m 4 -o /dev/null -w "%{http_code}" "$2" 2>&1); echo "$out" | tail -1 | cut -c1-90; }
  h=$(awk "\$2==\"00000000\"{print \$3}" /proc/net/route | head -1); gw=""; [ -n "$h" ] && gw=$(printf "%d.%d.%d.%d" 0x$(echo $h|cut -c7-8) 0x$(echo $h|cut -c5-6) 0x$(echo $h|cut -c3-4) 0x$(echo $h|cut -c1-2))
  echo "guest default gw: ${gw:-none}"; echo "resolv: $(grep nameserver /etc/resolv.conf | head -2 | tr "\n" " ")"
  probe "host loopback 127.0.0.1:$PORT"            "http://127.0.0.1:$PORT/"
  probe "host.docker.internal:$PORT"               "http://host.docker.internal:$PORT/"
  [ -n "${gw:-}" ] && case "$gw" in *.*) probe "gateway $gw:$PORT" "http://$gw:$PORT/";; esac
  probe "https://example.com"                      "https://example.com/"
  probe "https://api.anthropic.com"                "https://api.anthropic.com/"
  probe "https://pkgs.superlogical.com"            "https://pkgs.superlogical.com/rex/install.sh"
  echo "--- host Rex socket visible in guest?"
  ls -la "/Users" 2>&1 | head -2
  find / -xdev -type s 2>/dev/null | grep -v "^/proc" | head
  grep -E "virtiofs|9p|fuse" /proc/mounts
  echo "--- in-VM rex: hosts and reachable servers"
  rex hosts list 2>&1 | head -5
  rex -S "unix:///Users/$(id -un)/Library/Application Support/rex/server.sock" --autostart=false ls 2>&1 | head -2
  rex -S "127.0.0.1:7297" --autostart=false --timeout 3s ls 2>&1 | head -2
'
kill "$HTTPD" 2>/dev/null
