#!/bin/sh
# P16 Q4: egress allowlist + token swap for a --network=none gVisor sandbox.
# Runs on the Linux host (orb) as the ssh user, from ~/agentyard-spikes/gvisor.
# Nothing real: the "real" token is fake, the upstream is local and self-signed.
set -eu
cd "$(dirname "$0")"
G=$PWD/bin/g16
R="$PWD/bin/runsc --rootless --network=none --host-uds=open --platform=${PLATFORM:-systrap}"
A=eg1
RUN=$PWD/run/$A
mkdir -p "$RUN" secrets logs certs
chmod 700 secrets
: > logs/proxy.jsonl; : > logs/upstream.jsonl

# 1. Host-only secret (fake), its placeholder, and the CAs.
printf 'sk-ant-api03-FAKE-P16-NOT-A-REAL-KEY-0123456789' > secrets/token; chmod 600 secrets/token
PH=SMOL_PLACEHOLDER_CLAUDE_$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
[ -f certs/ca.pem ] || $G certs certs api.fake-anthropic.test api.anthropic.com
# The sandbox's CA bundle: the image's system roots + our CA (per sandbox, mounted over the image's file).
cat images/golang/etc/ssl/certs/ca-certificates.crt certs/ca.pem > "$RUN/ca-bundle.pem"
cp certs/ca.pem "$RUN/agentyard-ca.pem"

# 2. Fake upstream and the proxy (both outside the sandbox).
pkill -f "g16 upstream" 2>/dev/null || true; pkill -f "g16 proxy --listen unix:$RUN" 2>/dev/null || true
$G upstream --listen 127.0.0.1:8443 --cert certs/upstream.pem --key certs/upstream.key --want-file secrets/token --log logs/upstream.jsonl &
UP=$!
$G proxy --listen "unix:$RUN/egress.sock" \
  --allow api.fake-anthropic.test,api.anthropic.com,example.com \
  --swap api.fake-anthropic.test,api.anthropic.com \
  --placeholder "$PH" --token-file secrets/token --ca certs \
  --resolve api.fake-anthropic.test=127.0.0.1:8443 --upstream-ca certs/upstream.pem \
  --log logs/proxy.jsonl &
PX=$!
trap 'kill $UP $PX 2>/dev/null; $R delete -force $A >/dev/null 2>&1 || true' EXIT
sleep 0.3

# 3. The sandbox: no network, one Unix socket out, a loopback forwarder, HTTPS_PROXY.
cat > "$RUN/inside.sh" <<'EOF'
#!/bin/sh
/opt/g16/g16 fwd 127.0.0.1:3128 /run/agentyard/egress.sock 2>/dev/null &
sleep 0.2
echo "--- env the sandbox holds:"; env | grep -E 'PROXY|ANTHROPIC|CA_|CERT' | sort
c() { rm -f /tmp/body; curl -sS -o /tmp/body -w "%{http_code}" --max-time 10 "$@"; echo " $(head -c 200 /tmp/body 2>/dev/null | tr '\n' ' ')"; }
echo "--- 1 allowed, swap host, x-api-key placeholder:";     c https://api.fake-anthropic.test/v1/messages -H "x-api-key: $ANTHROPIC_API_KEY" -d '{}'
echo "--- 2 allowed, swap host, Bearer placeholder:";        c https://api.fake-anthropic.test/v1/models -H "Authorization: Bearer $ANTHROPIC_API_KEY"
echo "--- 3 swap host, literal wrong token:";               c https://api.fake-anthropic.test/v1/models -H "x-api-key: sk-ant-guess"
echo "--- 4 swap host, forged placeholder:";                c https://api.fake-anthropic.test/v1/models -H "x-api-key: SMOL_PLACEHOLDER_CLAUDE_forged"
echo "--- 5 swap host, placeholder in the query only:";     c "https://api.fake-anthropic.test/v1/models?key=$ANTHROPIC_API_KEY"
echo "--- 6 allowed, spliced (example.com):";               c https://example.com/
echo "--- 7 not allowed (github.com):";                     c https://github.com/ || true
echo "--- 8 not allowed (IP literal 1.1.1.1):";             c https://1.1.1.1/ || true
echo "--- 9 plain http through the proxy:";                 c http://example.com/ || true
echo "--- 10 real api.anthropic.com, placeholder -> FAKE key:"; c https://api.anthropic.com/v1/models -H "x-api-key: $ANTHROPIC_API_KEY" -H "anthropic-version: 2023-06-01"
echo "--- 11 no proxy at all:"
/opt/g16/g16 probe
echo "--- 12 does the real (fake) token appear anywhere the sandbox can see?"
printf '%s%s\n' NOT-A- REAL-KEY > /dev/shm/pat   # pattern in a file (not searched), so no argv or script matches
grep -rlFf /dev/shm/pat /proc/[0-9]*/environ /proc/[0-9]*/cmdline /etc /tmp /root /workspace /run /opt 2>/dev/null | head; echo "matches: $(grep -rlFf /dev/shm/pat /proc/[0-9]*/environ /proc/[0-9]*/cmdline /etc /tmp /root /workspace /run /opt 2>/dev/null | wc -l)"
if [ -x /opt/claude/claude ]; then
  echo "--- 13 claude -p through the proxy (placeholder api key -> FAKE key at api.anthropic.com)"
  cd /workspace && timeout 60 /opt/claude/claude -p --model haiku "say hi" 2>&1 | head -5; echo "rc=$?"
fi
EOF
chmod +x "$RUN/inside.sh"
python3 -I mkbundle.py bundles/$A --rootfs images/golang \
  --rw ws/proj:/workspace --ro g16bin:/opt/g16 --ro layers/claude:/opt/claude --rw "$RUN:/run/agentyard" \
  --ro "$RUN/ca-bundle.pem:/etc/ssl/certs/ca-certificates.crt" \
  --cwd /workspace \
  --env HTTPS_PROXY=http://127.0.0.1:3128 --env https_proxy=http://127.0.0.1:3128 \
  --env HTTP_PROXY=http://127.0.0.1:3128 --env http_proxy=http://127.0.0.1:3128 --env NO_PROXY=localhost,127.0.0.1 \
  --env NODE_EXTRA_CA_CERTS=/run/agentyard/agentyard-ca.pem --env SSL_CERT_FILE=/etc/ssl/certs/ca-certificates.crt \
  --env ANTHROPIC_API_KEY="$PH" --env IS_SANDBOX=1 \
  --env CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1 --env DISABLE_AUTOUPDATER=1 \
  --env CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1 --env ENABLE_CLAUDEAI_MCP_SERVERS=false \
  -- /run/agentyard/inside.sh
$R run --bundle bundles/$A $A
echo "=== proxy log (host side)"; cat logs/proxy.jsonl
echo "=== upstream log (host side; what the API received)"; cat logs/upstream.jsonl
