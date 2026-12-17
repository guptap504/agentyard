#!/bin/sh
# Inspect a .smolmachine for secrets/logins. A .smolmachine is a zstd-compressed tar
# (agent-rootfs.tar, layers/<digest>.tar, storage.ext4) followed by a JSON manifest and a "SMOLPACK" trailer.
# Usage: check-template-secrets.sh out/agent-base.smolmachine
set -eu
PACK="$(cd "$(dirname "$1")" && pwd)/$(basename "$1")"
W="$(mktemp -d "${TMPDIR:-/tmp}/smpack.XXXXXX")"; trap 'rm -rf "$W"' EXIT
cd "$W"
zstd -dcq "$PACK" 2>/dev/null > pack.tar || true          # zstd warns about the trailing manifest; the tar is intact
tar -xf pack.tar 'layers/*' 2>/dev/null
mkdir rootfs; for l in layers/*.tar; do tar -xf "$l" -C rootfs 2>/dev/null; done
echo "== manifest env (baked into every instance) =="
tail -c 65536 "$PACK" | strings | grep -A20 '"env"' | sed -n '1,/]/p'
echo "== credential-shaped files =="
find rootfs \( -name '.claude' -o -name '.claude.json' -o -name '.credentials.json' -o -name '.netrc' \
  -o -name '.git-credentials' -o -name 'id_rsa*' -o -name 'id_ed25519*' -o -name '*.token' -o -name 'auth.json' \) -print | grep -v 'go/telemetry/local/upload.token' || true   # Go telemetry: an empty file, not a credential
echo "== secret-shaped strings outside binaries/docs/testdata =="
grep -rIlE 'sk-ant-[a-z0-9]|"(accessToken|refreshToken)"|oauthAccount|CLAUDE_CODE_OAUTH_TOKEN=|ANTHROPIC_API_KEY=|PRIVATE KEY-----|ghp_[A-Za-z0-9]{20}|github_pat_' rootfs 2>/dev/null \
  | grep -vE '^rootfs/(usr/share|usr/lib|usr/local/go/(src|test|misc|lib))/' || true
echo "== home dirs =="
find rootfs/root rootfs/home -maxdepth 3 | sed 's|^rootfs||'
echo "== raw grep of the whole pack (incl. storage.ext4) =="
# Real Anthropic keys/tokens look like sk-ant-<kind>NN-<40+ chars>; the claude binary only holds short prefixes.
printf 'token-shaped sk-ant- hits (want 0): '; grep -aoE 'sk-ant-[a-z]+[0-9]{2}-[A-Za-z0-9_-]{40,}' pack.tar | wc -l
