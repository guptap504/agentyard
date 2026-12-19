#!/bin/sh
# project-claude-cred.sh <dest .credentials.json> [expiresAt-ms]
# Build a Claude Code credentials file that holds the ACCESS TOKEN ONLY (no refreshToken),
# from the host projection in ~/.agentyard-spike/secrets (written once by the main session):
#   claude-access-token            the access token (0600, no newline)
#   claude-access-token.expiresAt  its expiry, epoch ms
#   claude-oauth-meta.json         non-secret fields (scopes, subscriptionType, rateLimitTier, ...)
# The token goes from file to file through jq --rawfile; it is never printed or put on a command line.
# Optional 2nd arg overrides expiresAt (to fake a near expiry). Env TOKEN_FILE= points at another token file.
# The file is written to a temp file (0600) in the same dir and renamed over the destination.
set -eu
[ $# -ge 1 ] || { sed -n '2,10p' "$0"; exit 2; }
DEST="$1"; S="$HOME/.agentyard-spike/secrets"
TOKEN_FILE="${TOKEN_FILE:-$S/claude-access-token}"
EXP="${2:-$(cat "$S/claude-access-token.expiresAt")}"
umask 077
mkdir -p "$(dirname "$DEST")"
TMP="$(mktemp "$(dirname "$DEST")/.cred.XXXXXX")"
jq -n --rawfile tok "$TOKEN_FILE" --argjson exp "$EXP" --slurpfile meta "$S/claude-oauth-meta.json" '
  {claudeAiOauth: (($meta[0] | del(.refreshToken, .refreshTokenExpiresAt, .expiresAt))
                   + {accessToken: ($tok | rtrimstr("\n")), expiresAt: $exp})}' > "$TMP"
chmod 600 "$TMP"; mv -f "$TMP" "$DEST"
# shape only
jq -c '.claudeAiOauth | with_entries(.value |= (if type=="string" then "<str \(length)>" else . end))' "$DEST" >&2
