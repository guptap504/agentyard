# P6: Auth & egress

smolvm 1.41.4, Claude Code 2.1.351 (in the P5 template), Rex 1.0.1, macOS arm64, 2026-12-17.

## Question

Can each harness reuse the host's existing login inside a VM, with no setup by the user and without logging either side out? Which hosts does it really contact? This round tests Claude end to end. The other harnesses get documentation and file-shape checks only.

## Setup

Inputs (written once by the main session from the macOS Keychain item `Claude Code-credentials`; this spike never read the Keychain):

| File (`~/.agentyard-spike/secrets/`, 0600) | Shape |
|---|---|
| `claude-access-token` | 108 chars, `sk-ant-oat01-…`, no newline. **Access token only** |
| `claude-access-token.expiresAt` | epoch ms. Expires 2026-12-18 00:49 IST, about 8 h after the host's last refresh |
| `claude-oauth-meta.json` | `expiresAt`, `refreshTokenExpiresAt` (2027-01-05: the login's fixed end), `scopes[7]`, `subscriptionType`, `subscriptionTypeSource`, `rateLimitTier`. No token |

The spike worked on its own 0600 copy, `~/.agentyard-spike/p6/tok`, so it could swap in garbage without disturbing other spikes. Every "garbage" token below is random bytes in the `sk-ant-oat01-` shape. The only refresh token ever put in a VM was a **dummy** (`sk-ant-ort01-DUMMY…`).

Helpers in this folder:

| File | What |
|---|---|
| `project-claude-cred.sh <dest> [expiresAt-ms]` | Builds a `.credentials.json` `{claudeAiOauth:{accessToken, expiresAt, scopes, subscriptionType, subscriptionTypeSource, rateLimitTier}}` with **no refreshToken**. The token goes file to file via `jq --rawfile` and only its shape is printed. `TOKEN_FILE=` picks the source; the write is atomic (temp + rename, 0600) |
| `mkclaude-hybrid.sh <name> <ws>` | **The recommended projection** (below). Runs `mkagent.sh` with the token bound by `--credential`, reads the placeholder from the guest, and writes it as the `accessToken` of `/state/claude/.credentials.json` |
| `egress-summary.sh <machine>` | `smolvm machine egress-events --json`, grouped by destination |
| `egress-drive.sh <machine> <label> <log>` | Scripted interactive session in Rex for the egress survey (start, tool use, WebFetch, WebSearch, `/login`, idle, exit), with each phase timestamped |
| `../05-templates-state/mkagent.sh` | New knob `WITH_CLAUDE_CRED=1`: `--secret-file CLAUDE_CODE_OAUTH_TOKEN=<token file> --credential claude=CLAUDE_CODE_OAUTH_TOKEN@api.anthropic.com` |

Reproduce the main paths:

```bash
cd spikes/05-templates-state
# 1. --secret-file timing (dummy secret)
printf dummy-v1 > ~/.agentyard-spike/p6/dummy.txt
NO_SOCKET=1 ./mkagent.sh sm-p6-s ../_fixtures/backend --secret-file DUMMY=$HOME/.agentyard-spike/p6/dummy.txt --allow-host example.com
smolvm machine exec --name sm-p6-s -- sh -c 'echo $DUMMY'      # change the file, exec again, stop/start, delete the file …

# 4. token as a credential placeholder (env form)
WITH_CLAUDE_CRED=1 NO_SOCKET=1 ./mkagent.sh sm-p6-k ../_fixtures/backend --allow-host api.anthropic.com
rex new sm-p6 --window shell
rex run -s sm-p6 --label k --focus=false -- smolvm machine exec -it --name sm-p6-k -- claude --model haiku

# 2. access-token-only credentials file
../06-auth-egress/project-claude-cred.sh ~/.agentyard-spike/state/sm-p6-f/claude/.credentials.json
NO_SOCKET=1 ./mkagent.sh sm-p6-f ../_fixtures/backend --allow-host api.anthropic.com

# recommended: placeholder inside the credentials file
cd ../06-auth-egress && NO_SOCKET=1 ./mkclaude-hybrid.sh sm-p6-y ../_fixtures/backend
./egress-summary.sh sm-p6-y
```

To skip the first-run wizard, the state dirs were seeded with a non-secret `.claude.json`: `{hasCompletedOnboarding, lastOnboardingVersion, projects: {"/workspace": {hasTrustDialogAccepted: true}}}`. Without it, the first interactive run shows the theme picker, the security notes and the folder-trust prompt. On the trust prompt the default highlighted choice is **"No, exit"**.

## Results

### 1. When `--secret-file` is resolved (dummy secret)

```
exec1: dummy-v1
exec2 after change: dummy-v2                       # new exec sees the new file content
/proc/1 init DUMMY=dummy-v1                        # (as root) guest init kept the value from machine start
bg process sees: dummy-v2; new exec sees: dummy-v3 # a running process keeps its env
after restart: dummy-v4
file deleted → Error: config operation failed: resolve secret 'DUMMY': file_read_failed   (exec refused, exit 1)
```

The value is resolved **on every `machine exec`**, and also at `machine start`. It is **plaintext in the guest**, readable in `/proc/*/environ` by root, including guest PID 1. A running process never sees a change. If the file is missing, the exec fails.

### 4. `--credential` substitution (dummy values first, then Claude)

Mechanics, with dummy httpbin credentials (`u1:p1` base64 in a host file):

```
guest HB=SMOL_PLACEHOLDER_HB_BF55…                             # all the guest holds
placeholder in Authorization: 200   wrong literal: 401          # swapped in on egress
smolvm credentials: placeholders are substituted in request headers only <- placeholder in query: 403
after host file rotated to u2: u1 endpoint 401; u2 endpoint 200 # file re-read per request, no restart
set-header binding, guest sends no auth: 200 (HTTP/1.1)          # :set-header=authorization variant
echo of the injected header: "Authorization":"[smolvm-redacted]"; an echoed substituted placeholder comes back as the placeholder
interceptor forces "Accept-Encoding: identity"; cert issuer = "smolvm sm-p6-c credential CA"
```

The guest gets `SSL_CERT_FILE`, `NODE_EXTRA_CA_CERTS`, `CURL_CA_BUNDLE`, … pointing at `/run/smolvm/ca-bundle.pem` (system roots plus the machine CA, which is name-constrained to the bound hosts).

Claude with the real token bound (`--secret-file CLAUDE_CODE_OAUTH_TOKEN=<host file> --credential claude=CLAUDE_CODE_OAUTH_TOKEN@api.anthropic.com`):

```
guest sees: SMOL_PLACEHOLDER_… len 56
claude auth status → {"loggedIn":true,"authMethod":"oauth_token",…}
claude -p --model haiku "Reply with exactly: PONG-CRED" → PONG-CRED
interactive: header "Haiku 5.5 · Claude API"; prompt, tool use, WebSearch and /usage (session 15 %, week 7 %) all work
root in guest: processes with sk-ant-oat in env: 0; files under /run /etc /tmp /home /state containing it: 0
```

**Claude's runtime trusts smolvm's interception CA with no extra setup.** It picks up the variables smolvm sets.

Live rotation in one interactive session, nothing restarted:

```
❯ Remember the codeword BLUE-HERON. Reply with just: noted
● noted
                      # host: token file → garbage
❯ What is 2+2? Reply with just the number.
∷ Please run /login · API Error: 401 OAuth access token is invalid.
❯ Once fixed, resend your message                         (input placeholder)
                      # host: token file → real again
❯ What was the codeword? Reply with just the codeword.
● 4
  BLUE-HERON
```

**`machine update` is not needed.** A `--secret-file` that feeds a `--credential` binding is read by the host process on every request (smolvm docs: "rotating the file needs no restart"). `smolvm machine credentials refresh|add|remove` also exists, for values taken from env. When the host file is missing, `exec` still works and the request gets `502 smolvm credentials: credential unavailable`.

### 2. Credentials file with the access token only

`project-claude-cred.sh` wrote `/state/claude/.credentials.json` (0600, keys `accessToken, expiresAt, rateLimitTier, scopes, subscriptionType, subscriptionTypeSource`, no `refreshToken`). The VM had no token env var and egress to `api.anthropic.com` only:

```
claude auth status → {"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max","planTier":"max_5x","storedClaudeAiLogin":true,…}
claude -p … → PONG-FILE
egress-events: resolve mcp-proxy.anthropic.com ×16         # claude.ai connectors (see 6)
```

Expiry handling (egress allowlist `api.anthropic.com` only, so any refresh attempt shows up as a denial):

| `.credentials.json` | Result | Refresh attempt? |
|---|---|---|
| no refreshToken, `expiresAt` = now + 2 min | PONG-NEAR | none (no platform.claude.com denial) |
| no refreshToken, `expiresAt` = now − 1 min | PONG-PAST, still `loggedIn` | none |
| **dummy** refreshToken, `expiresAt` = now − 1 min | PONG-DUMMYRT, still `loggedIn` | **yes**: `resolve platform.claude.com` ×5 denied, then it **fell back to the access token it had** and the file was left unchanged |

So Claude refreshes only when a `refreshToken` is present. Without one, it sends the access token whatever `expiresAt` says, and the server decides.

The host rewrote the file while interactive Claude ran (no restart):

```
(file = garbage)  ❯ Remember codeword GREEN-OTTER …   ∷ Please run /login · API Error: 401 OAuth access token is invalid.
(file = real)     ❯ Second try: what is the codeword? ● GREEN-OTTER
(file = garbage)  ❯ Third: reply with just: three     ∷ Please run /login · API Error: 401 …
(file = real)     ❯ Fourth: reply with just: four     ● three
```

Claude re-reads `.credentials.json` for each request in both directions. It does not cache the token across requests.

### Combined: a placeholder inside the credentials file (`mkclaude-hybrid.sh`)

The binding uses a variable Claude doesn't read (`AGENTYARD_CLAUDE_TOKEN`). Its placeholder becomes the `accessToken` of the credentials file, with `expiresAt` one year out:

```
placeholder shape: SMOL_PLACEHOLDER_CLAUDE_<32hex> len 56     → accessToken "<str 56>"
claude auth status → {"loggedIn":true,"authMethod":"claude.ai","subscriptionType":"max","planTier":"max_5x"}
claude -p … → PONG-HYBRID / PONG-Y;   interactive: "Haiku 5.5 · Claude Max", Bash tool → aarch64
host token file → garbage: "Failed to authenticate. API Error: 401 OAuth access token is invalid."; → real: RESTORED
egress-events (allowlist api.anthropic.com, with the two env vars below): none
```

This gives the full subscription identity (plan, rate tier) with **no secret in the VM**, live rotation from the host, and one allowed host.

### 3. Expired or invalid token (what an agent hits at the 8 h mark)

- **Interactive:** the turn ends with `∷ Please run /login · API Error: 401 OAuth access token is invalid.` and the input placeholder `Once fixed, resend your message`. **The session survives**: no crash, no logout, the transcript is kept. The failed prompt stays in context, so after the fix the next turn answers both (`● 4 / BLUE-HERON`). Claude does **not retry by itself**. The agent sits idle until it gets another message.
- **`-p`:** `Failed to authenticate. API Error: 401 OAuth access token is invalid.`
- With an access-token-only file, nothing was deleted or rewritten, and `auth status` still says `loggedIn: true`. That status is local and does not prove the token is valid.

So agentyard has to (i) refresh the host-side token file before expiry, and (ii) if an agent hit a 401 anyway, re-deliver its last message once the token is fresh. It can detect that from the pane text or a hook (open: which hook event fires on an API error).

### 5. `api_key` mode (dummy key)

`--secret-file ANTHROPIC_API_KEY=<dummy file> --credential anthropic=ANTHROPIC_API_KEY@api.anthropic.com,httpbin.org`:

```
guest: SMOL_PLACEHOLDER_ANTHROPIC_…
forged placeholder → api.anthropic.com/v1/models:  smolvm credentials: unknown placeholder [403]
minted placeholder → {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"},"request_id":"req_…"} [401]
claude -p → Invalid API key · Fix external API key
claude auth status → {"loggedIn":true,"authMethod":"api_key","apiKeySource":"ANTHROPIC_API_KEY"}
httpbin echo of x-api-key → SMOL_PLACEHOLDER_ANTHROPIC_… (the value echoed back is scrubbed to the placeholder)
```

The interceptor recognises the minted placeholder, swaps it, and Anthropic rejects the dummy key. The Basic-auth test in 4 proves the swap carries the real value. With a real key this is the whole of mode 1. Not checked: interactive Claude asks once to approve a custom API key, keyed on the last 20 characters, which here are the placeholder's. That changes on every recreate, so agentyard would pre-seed `customApiKeyResponses.approved` in `.claude.json`.

### 6. Egress

**How smolvm reports it:** `smolvm machine egress-events --name M [--json] [--limit N]` gives `[{timestamp, operation:"resolve", dest}]`. Denials show up at DNS resolution, and the guest only sees `getaddrinfo ENOTFOUND <host>`. Nothing in the guest says "denied by policy", so the host has to read `egress-events`.

Survey: two VMs with allowlist `api.anthropic.com` only, the token bound via `--credential`, and the same scripted interactive session (`egress-drive.sh`): startup, Bash+Read tool use, WebFetch `https://example.com`, WebSearch, `/login` screen (opened, then cancelled), 30 s idle, exit.

```
== sm-p6-e1  (template env: CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1, DISABLE_AUTOUPDATER=1)
12:18:21Z  resolve  2   downloads.claude.ai          # startup
12:18:21Z  resolve  6   github.com                   # startup
12:19:16Z  resolve  2   example.com                  # WebFetch
== sm-p6-e0  (both variables set empty)
12:18:21Z  resolve  8   downloads.claude.ai
12:18:21Z  resolve  6   github.com
12:18:21Z  resolve  2   raw.githubusercontent.com
12:18:36Z  resolve  12  http-intake.logs.us5.datadoghq.com   # telemetry
12:19:15Z  resolve  8   example.com
== sm-p6-e2 / sm-p6-y  (+ CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1 [+ ENABLE_CLAUDEAI_MCP_SERVERS=false])
(none)
```

| Host | Who | Needed? |
|---|---|---|
| `api.anthropic.com` | inference, WebSearch (server-side tool), `/usage`, policy limits, remote settings | **yes, the only one** in `reuse` and `api_key` modes |
| `github.com`, `downloads.claude.ai` (+ `raw.githubusercontent.com` without the nonessential flag) | official plugin-marketplace auto-install at startup. Not covered by `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC`; stopped by `CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1` | no |
| `http-intake.logs.us5.datadoghq.com` | telemetry; off with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` | no |
| `mcp-proxy.anthropic.com` | claude.ai connectors, only with a `claude.ai`-type login (credentials file). Allowing it would hand the agent the user's claude.ai connectors (mail, drive, …). Off with `ENABLE_CLAUDEAI_MCP_SERVERS=false` | **no, keep it denied** |
| `platform.claude.com` | OAuth token refresh, tried only when a refreshToken is present | no (we never give one); `login` mode only |
| `claude.ai`, `claude.com` | never contacted in these sessions. The `/login` screen opened without any network | `login` mode only |
| WebFetch targets | user content (`example.com` here) | per spec. WebFetch fails cleanly (`getaddrinfo ENOTFOUND`) and Claude says so |

**Minimal allowlist for Claude in `reuse` or `api_key` mode: `api.anthropic.com`**, with `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`, `DISABLE_AUTOUPDATER=1`, `CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1` and `ENABLE_CLAUDEAI_MCP_SERVERS=false`. **`login` mode** adds `platform.claude.com`, `claude.ai` and `claude.com` (the docs also list `sso.claude.com`, hCaptcha and Cloudflare challenges, which the host browser loads, not the guest; unverified), and only while logging in.

### 7. Login and history survive recreation (P5, pending part)

Recorded in `../05-templates-state/README.md` "Part 2". Short version: after `RECREATE=1 mkagent.sh` (twice), `claude --continue` and `claude --resume <id>` continued the conversation, still logged in, with no onboarding.

### Projection (c), full credential copy: not tested, by design

Testing (c) with the real login could rotate the host's refresh token and log out the host Claude, including the session running these spikes. The docs confirm the rotation: "A refresh token works once, because the exchange replaces it". **How to test it safely:** use a throwaway grant that the host never holds. Log in **inside VM A** with `login` mode (`/login`, a new and independent OAuth grant), copy A's `/state/claude/.credentials.json` (with its refreshToken) into VM B, then force a refresh in A (`expiresAt` in the past, `platform.claude.com` allowed), and then in B. Expected from the rotation docs: B's refresh fails with `invalid_grant` and B is logged out, or A is if B goes first. If so, (c) is ruled out for Claude. The host login is never involved. Not run in this round (it needs a human click for the login).

### Other harnesses (docs and file shapes only)

Host file shapes (key names and types only):

```
~/.pi/agent/auth.json (0600):
  anthropic:   {type:"oauth" (str 5), refresh: str 108, access: str 108, expires: number}   # expired 5414 h ago, stale
  opencode-go: {type:"api_key" (str 7), key: str 67}
~/.local/share/opencode/opencode.db (opencode v2.0.28): table credential(id, integration_id, label, value, connector_id, method_id, active, …): 0 rows
```

From the official docs and source (a sub-agent read the current default branches):

| Harness | macOS login store | Linux login store | Kind / rotation | Token / key inputs | Auth + inference hosts |
|---|---|---|---|---|---|
| Claude Code | Keychain `Claude Code-credentials` | `$CLAUDE_CONFIG_DIR/.credentials.json` | OAuth, **rotating** refresh, fixed login end date; `setup-token` = 1-year token, no refresh | `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, credentials file | measured above |
| pi | `~/.pi/agent/auth.json` | same (`PI_CODING_AGENT_DIR`) | Anthropic and openai-codex OAuth **rotate**; copilot = long-lived GitHub token + short Copilot token; API keys static | `ANTHROPIC_OAUTH_TOKEN` (access token only), `ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `GEMINI_API_KEY`, `COPILOT_GITHUB_TOKEN` | platform.claude.com (refresh), api.anthropic.com, auth.openai.com, github.com, api.github.com, *.githubcopilot.com |
| opencode | SQLite `~/.local/share/opencode/opencode.db` (XDG on macOS too), plaintext | same | OpenAI OAuth (refresh), Copilot `gho_` (static), keys static; Anthropic via the Claude Agent SDK (uses Claude's login) | provider `*_API_KEY`, `OPENCODE_API_KEY`; `opencode auth export/import` | auth.openai.com, chatgpt.com, github.com, api.githubcopilot.com, … |
| codex | `$CODEX_HOME/auth.json` (store default `file`) | same | ChatGPT OAuth, **rotating** (`refresh_token_reused`); API key; `CODEX_ACCESS_TOKEN` (PAT / agent identity, no refresh) | `CODEX_API_KEY`, `OPENAI_API_KEY`, `CODEX_ACCESS_TOKEN` | auth.openai.com, chatgpt.com/backend-api, api.openai.com |
| Copilot CLI | Keychain `copilot-cli` | Secret Service, else plaintext `~/.copilot/config.json` (asks) | `gho_` OAuth token, no rotation documented; fine-grained PAT | `COPILOT_GITHUB_TOKEN` > `GH_TOKEN` > `GITHUB_TOKEN` | github.com, api.github.com, *.githubcopilot.com |
| Gemini CLI | `~/.gemini/oauth_creds.json` (plaintext default; Keychain if forced) | same | Google OAuth, refresh **does not rotate**; API key / Vertex | `GEMINI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_CLOUD_ACCESS_TOKEN` + `GOOGLE_GENAI_USE_GCA` (access token only) | accounts.google.com, oauth2.googleapis.com, cloudcode-pa.googleapis.com, generativelanguage.googleapis.com |
| agy | OS keyring | Secret Service, no file fallback documented | Google OAuth (rotation unconfirmed); API key with `modelProvider: gemini`; ADC | `GEMINI_API_KEY`, `AGY_ADC_AUTH` | unconfirmed |

## Answers (PLAN.md §10, P6 checks)

| Check | Answer |
|---|---|
| Where Claude keeps its login | macOS: Keychain (`Claude Code-credentials`). Linux: `$CLAUDE_CONFIG_DIR/.credentials.json`, which Linux Claude accepts **without a refreshToken** (`authMethod: claude.ai`, plan shown) |
| (a) access token only, lifetime | Works three ways: env via `--secret-file`, credentials file, or `--credential` placeholder. The token lives about 8 h from the host's last refresh. **With no refreshToken, Claude never tries to refresh**, even past `expiresAt`. With one present it calls `platform.claude.com` |
| When `--secret-file` is resolved | At `machine start` and **at each `machine exec`**, as plaintext env. Running processes never see a change, so env-only (a) needs a Claude restart (`--continue`) per token |
| Host rewrites the token while Claude runs | **Picked up on the next request, no restart**: for `--credential` (file read per request by the host) and for `.credentials.json` (Claude re-reads it) |
| (c) full copy | Not tested, by design (rotation is documented; a safe protocol is written above). Not needed: (a) with host-side rotation covers the 8 h problem |
| `--credential` for Claude traffic | **Works.** Header substitution on `api.anthropic.com`. Claude trusts the machine CA via the env smolvm sets. HTTP/1.1 is enough. The value is updated live by rewriting the host file; `machine credentials refresh` covers env-sourced values |
| `api_key` mode | Mechanics confirmed with a dummy key (placeholder → swapped → `401 invalid x-api-key` from Anthropic; forged placeholder → `403` from smolvm) |
| Hosts contacted | Measured with `egress-events`: **only `api.anthropic.com` is needed**, given the four env vars. Table in 6 |
| Expired token behaviour | The turn fails with `Please run /login · API Error: 401`, the session and transcript survive, no auto-retry. Resending after the fix works |
| Done when | **Claude: done.** Chosen projection below, with evidence that the host is never at risk (no refresh token in the VM, no refresh attempted) and real egress hosts. Other harnesses: documented, a projection proposed, no runtime evidence yet (not installed) |

### Recommended projection per harness

| Harness | Default `reuse` projection | Why | Status |
|---|---|---|---|
| **Claude** | **Placeholder in `.credentials.json` + `--credential …@api.anthropic.com`** fed by a host-only token file (`mkclaude-hybrid.sh`). Fallback: `CLAUDE_CODE_OAUTH_TOKEN` placeholder (`WITH_CLAUDE_CRED=1`), which shows "Claude API" instead of the plan | No secret in the VM at all, live rotation, full subscription UX, one egress host, no refresh token anywhere near the guest | **verified** |
| pi | Anthropic: the Claude token again, as `ANTHROPIC_OAUTH_TOKEN` placeholder bound to api.anthropic.com (pi's own Anthropic OAuth rotates and is stale on this host). Static keys: `--credential <ENV>@<provider host>` | Never copy pi's refresh token. pi is Node, so it should trust the CA via `NODE_EXTRA_CA_CERTS` | proposed, untested |
| opencode | Static keys and Copilot `gho_`: `--credential` placeholders. Anthropic: through Claude's projection (opencode drives the Claude Agent SDK). OpenAI OAuth: `login` mode in the VM | OpenAI refresh rotates | proposed |
| codex | `api_key` via `--credential CODEX_API_KEY@api.openai.com`, or `login` (`codex login --device-auth`) in the VM: an independent grant, so no conflict with the host | ChatGPT refresh rotates; whether codex accepts an access-token-only `auth.json` is unknown | proposed |
| Copilot | `COPILOT_GITHUB_TOKEN` placeholder bound to `api.github.com`, `*.githubcopilot.com` | `gho_` doesn't rotate (per docs). The macOS Keychain is read by agentyard on the host like Claude's | proposed |
| Gemini CLI | Host keeps refreshing; `GOOGLE_CLOUD_ACCESS_TOKEN` placeholder + `GOOGLE_GENAI_USE_GCA`; or (c) full copy, since the refresh doesn't rotate (but it is a long-lived secret in the VM) | (a) via substitution keeps the refresh token on the host | proposed |
| agy | `api_key` (`GEMINI_API_KEY`) or `login`. A Linux VM has no Secret Service to hold a login | keyring-only login | proposed |

**How the 8 h expiry is handled with no restart (Claude):** agentyard owns a host-only file per login (e.g. `~/.agentyard/secrets/claude.token`, 0600, never mounted). Before the access token expires it re-reads the host login (Keychain, after the host Claude has refreshed) and rewrites that file atomically. smolvm reads it on the next request; the agent never notices. The open gap: if the host Claude isn't used for more than 8 h, nobody refreshes the Keychain item. Options are in the open questions.

## Proposed plan changes

1. **§6 mode 2 (`reuse`), "Secret in VM?": No (for Claude, and for any harness whose token travels in a header to fixed hosts).** Replace "project only that credential into the agent's state dir" with: agentyard keeps the credential in a **host-only** file and binds it with `--secret-file VAR=<file> --credential name=VAR@<hosts>`. The guest gets a placeholder. For Claude, the placeholder is written as `accessToken` in `$CLAUDE_CONFIG_DIR/.credentials.json`, with the subscription fields, no `refreshToken`, and a far-future `expiresAt`. Writing a real token into the state dir becomes the fallback for harnesses that can't use substitution (body-signed requests, WebSocket or gRPC on the credential host, pinned trust stores).
2. **§6 projection (a), last sentence:** "smolvm can refresh the value while running" is **confirmed**. A `--secret-file` feeding a `--credential` is re-read on every request. Rewrite (a) as: "agentyard refreshes the host-side file; no restart". Plain `--secret-file` env is resolved per `exec` only, so it is not enough on its own.
3. **§6 "The secret is read on the host, at spawn":** change to "read on the host by agentyard, at spawn and again before each expiry, and written only to a host-only 0600 file that smolvm reads per request. Never into the state dir, a template, a command line or a log."
4. **§6 Claude Code hosts:** replace the four-host list with **`api.anthropic.com` only** for `reuse` and `api_key`, and add `platform.claude.com`, `claude.ai` and `claude.com` only for `login`, only while logging in. Add the required env next to `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`: `DISABLE_AUTOUPDATER=1`, **`CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1`** (otherwise `github.com` + `downloads.claude.ai` at every start) and **`ENABLE_CLAUDEAI_MCP_SERVERS=false`** (otherwise `mcp-proxy.anthropic.com`, which would expose the user's claude.ai connectors to the agent).
5. **§6 rules, add:** "Never give a VM a refresh token. Claude refreshes only when one is present, so an access-token-only login can never rotate the host's." And: "Denied egress is visible only on the host (`smolvm machine egress-events`); the guest sees `ENOTFOUND`. agentyard surfaces denials in `agentyard status`."
6. **§6 mode 1 (`api_key`):** confirmed as written. Add: pre-approve the key in `.claude.json` (`customApiKeyResponses`) using the placeholder's last 20 characters, re-rendered on every create because placeholders are minted at create.
7. **§2.1 step 4 (render config):** add a non-secret `.claude.json` seed, `hasCompletedOnboarding`, `lastOnboardingVersion`, and `projects["/workspace"].hasTrustDialogAccepted`, or the first interactive start stops on wizard screens (the trust prompt defaults to "No, exit").
8. **§3 delivery / guardrails:** a 401 ends the turn with `Please run /login · API Error: 401…` and Claude does not retry. agentyard should detect it (pane text or hook), refresh the token, and re-deliver the last message.
9. **§10 P6 "Done when":** Claude is met. Keep pi/opencode/codex/copilot/agy as "projection proposed, runtime check when installed".

## Open questions

- **Who refreshes when the host Claude is idle for more than 8 h?** Options, in order: (1) agentyard notices the Keychain token is stale and asks the user to run any `claude` command (one-off), or runs a host `claude` command itself, if one is found that refreshes without starting a session (untested; host `claude` was off-limits here); (2) `agentyard login claude` → `setup-token` (projection (b), a 1-year token, but claude.ai connectors don't work with it, which we disable anyway); (3) agentyard refreshes the Keychain login itself and writes both tokens back, acting as the host Claude would. That races with the host Claude's own refresh lock, so it is risky; don't, unless Claude's lock protocol is documented.
- The login has a fixed end (`refreshTokenExpiresAt`, 2027-01-05 for this login); after that the host user has to log in again. agentyard should show it in `status`.
- Which hook event (if any) fires on an API 401, so agentyard can re-deliver without screen-scraping? (P3 follow-up.)
- Does the credential interceptor's HTTP/1.1-only limit bite any Claude feature? None seen in prompts, tools, WebSearch or `/usage`. Not checked: very long streams, image uploads (8 MiB request buffer), Remote Control.
- When the host file is missing, requests get `502 credential unavailable`. How does interactive Claude present that, and how long does it retry? (Not observed; atomic rename avoids the window.)
- pi/codex/copilot/gemini: confirm at runtime that each Node/Rust/Go client trusts `/run/smolvm/ca-bundle.pem` and that its auth traffic is header-only (codex is Rust and may use its own roots: needs `SSL_CERT_FILE` or `--extra-ca-roots`).
- Projection (c) for Claude via the throwaway-grant protocol above, if anyone still wants it.
