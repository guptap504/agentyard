# P9: Antigravity CLI (`agy`) as a agentyard agent

agy 1.5.32 (build 6473668667244544, the host's Homebrew cask version), smolvm 1.41.4, Rex (throwaway server), P5 `agent-base` template (Debian trixie), macOS arm64, 2026-12-18.

## Question

Can agy run as a agentyard agent inside a smolvm VM, the way Claude Code does? That means: install it into the template, reuse the host login without the VM ever holding a refresh token, launch it interactively in a Rex pane, get its state from hooks and its own status, and serve it the agentyard MCP tools.

**Verdict: yes, with two caveats.**
- **Working end to end:** install, `api_key` auth through `--credential`, interactive launch with no first-run screens, a hook→state map, the stdio MCP bridge with progress, one-write delivery, and OSC 7501.
- **Caveat 1: `reuse` of the host login is not done.** The host login is in the macOS Keychain. The spike didn't read the Keychain, so the hybrid projection was stopped there (below).
- **Caveat 2: no background hand-off for long MCP calls.** agy kills an MCP call at **3 minutes** by default, even while progress is arriving. A per-server `timeoutSeconds` lifts the limit, but the agent stays busy for the whole wait.

No real model call was made in this spike, so no quota was used. Every model turn went to `fakegemini`, a scripted stand-in for the Gemini API that runs inside the VM (`GOOGLE_GEMINI_BASE_URL`). The only request to Google's real model endpoint carried a dummy key, which Google rejected.

## Setup

| File | What |
|---|---|
| `template/install-agy.sh` | Runs as root in a build VM. Downloads the pinned linux-arm64 tarball (the same GCS URL and sha256 as the Homebrew cask), unpacks it to `/opt/agy`, and writes `/usr/local/bin/agy`, a wrapper that sets `AGY_CLI_DISABLE_AUTO_UPDATE=true` |
| `build-template.sh` | P5 `agent-base` + `install-agy.sh` → `out/agy-base.smolmachine`. Build egress: `storage.googleapis.com` only |
| `mkagy.sh <name> <ws>` | Instance for the tests. Created from `agent-base`, with agy installed at first start (see "Results 1" for why). Mounts: `/workspace`, `/state` (with `HOME=/state/home`, so agy's `~/.gemini` lives in host-visible agent state), `guestbin` at `/opt/agentyard`, and the agent socket at `/run/agentyard.sock`. Egress: `storage.googleapis.com` while installing, then `$EGRESS` (default: a dummy host, so every request is denied and logged) |
| `build.sh` | Assembles `guestbin/` (git-ignored): `fakegemini`, the P4 `shim`, and the `guest/*.sh` scripts |
| `cmd/fakegemini` | Scripted Gemini API v1beta stand-in (`streamGenerateContent`, `generateContent`, `countTokens`, `models`). The last user text drives it: `CALL:<tool-suffix>:<json>` replies with a functionCall, `SAY:<text>` with text, and anything else gets `PONG`. Every request is logged: path, header names, whether `x-goog-api-key` is present, declared tools |
| `guest/hook-cap.sh` | Hook stand-in. Appends `{label, stdin}` to `/state/hooks.jsonl` and prints `{}` |
| `guest/hook-brief.sh` | SessionStart hook. Captures the payload, then prints an `injectSteps` brief |
| `guest/mcp-tee.sh` | P4 shim with raw MCP stdio teed to `/state/mcp-<tag>.{in,out}.log` |
| `guest/status-probe.sh` | `agy login --status` plus the auth lines from its log (used for the token-file probes) |
| `results/` | Captured samples (named in the results below) |

Reproduce (the host needs about 1.5 GB free; a pack needs another 1.2 GB):

```bash
cd spikes/09-agy && ./build.sh
../04-mcp-bridge/bin/brokerstub -every 10s sm-p9-a &                # stub broker on ~/.agentyard-spike/agents/sm-p9-a.sock
./mkagy.sh sm-p9-a ../_fixtures/backend                              # deny-all egress after install
# api_key mode with a dummy key (machine stopped for the egress change)
smolvm machine stop --name sm-p9-a; smolvm machine update --name sm-p9-a --allow-host generativelanguage.googleapis.com
smolvm machine start --name sm-p9-a
GEMINI_API_KEY=<dummy> smolvm machine credentials add --name sm-p9-a --credential gemini=GEMINI_API_KEY@generativelanguage.googleapis.com
# (a value taken from env needs `credentials refresh` after every start; use --secret-file at create in real code)
# render, from the host (HOME=/state/home in the guest):
#   ~/.gemini/antigravity-cli/settings.json        {"modelProvider":"gemini","trustedWorkspaces":["/workspace"]}
#   ~/.gemini/antigravity-cli/cache/onboarding.json {"consumerOnboardingComplete":true,"enterpriseOnboardingComplete":false,"onboardingComplete":true}
#   ~/.gemini/config/hooks.json, ~/.gemini/config/mcp_config.json   (results/*.rendered.json)
rx() { rex -S unix://$HOME/.agentyard-spike/p9/rx.sock --autostart=false "$@"; }   # throwaway Rex server
rx new sm-p9 --window shell
rx run -s sm-p9 --label fake --focus=false -- smolvm machine exec -it --name sm-p9-a -- /opt/agentyard/fakegemini
rx run -s sm-p9 --label agy --focus=false -- smolvm machine exec -it --name sm-p9-a -e COLORTERM=truecolor \
   -e GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:8089 -- agy --dangerously-skip-permissions -i 'CALL:a2a_ping:{"toolSummary":"ping"}'
```

## Results

### 1. Install

- **Source:** the Homebrew cask (`Casks/a/antigravity-cli.rb`) builds its URL from the version pair:
  `https://storage.googleapis.com/antigravity-public/antigravity-cli/1.5.32-6473668667244544/linux-arm/cli_linux_arm64.tar.gz`, sha256 `81645d37…7fa32` (listed in the cask under `arm64_linux`).
- **Contents:** 116 MB compressed. One file, `antigravity`: a 334 MB aarch64 ELF, dynamically linked against glibc. It needs nothing beyond the P5 base.
- **Build egress:** `storage.googleapis.com` only, with 0 denials (`out/build-egress.json` = `[]`).
- **Size:** the build VM's flattened layer went from 817 MB (`agent-base`) to 1,151 MB.
- **Pack failed, on host disk only:** `pack create` stopped with `No space left on device` because the host had 1.3 GB free. That is not an agy problem, but it's why `mkagy.sh` installs at first start instead of using a packed template.
- **Runs in smolvm:** `agy --version` prints `1.5.32` under the `agent` user. The linux-arm64 TCMalloc crash reported on 39-bit-VA devices does not happen in smolvm.
- **Pinning:** the template hash includes the version pair and the sha256. Auto-update is off through the wrapper env var.
- **Not used:** the official installer, `curl … antigravity.google/cli/install.sh | bash`, per Arm's docs. It installs the latest version unless pinned, so the tarball is the better route.

### 2. Login on the host

What is on disk on the host (file names and key names only):

| Path | Keys | Secret? |
|---|---|---|
| `~/.gemini/antigravity-cli/settings.json` | `allowNonWorkspaceAccess, model, permissions.allow[], statusLine.{type,command,enabled}, trustedWorkspaces[]` | no |
| `~/.gemini/antigravity-cli/cache/onboarding.json` | `consumerOnboardingComplete, onboardingComplete` | no |
| `~/.gemini/config/config.json` | `userSettings.remoteControlHostname` | no |
| `~/.gemini/config/mcp_config.json` | empty | no |
| **token** | no file. The host log reads `keyringAuth: loaded token, expiry=…` and then `ChainedAuth: authenticated via keyring (effective: keyring)` | **macOS Keychain** (go-keyring) |

**The login is in the Keychain, so this line stopped here, as instructed.** The Keychain was not read. Nothing was put in `~/.agentyard-spike/secrets/`, and host `agy` ran only for `--version` and `--help`.

**Token lifetime, measured from the host's own log** (30 refresh lines, timestamps only):
- The access token lives exactly **3,600 s** (`token refreshed, new expiry=<refresh time + 59:59>`).
- A running host agy refreshes it **about 5 minutes before expiry** (e.g. 18:02:36 for an 18:07:36 expiry, then 18:57:55, 19:53:13, …).
- Once agy is closed, nothing refreshes it. It lapses, and the next start refreshes (`loaded token … expired=true` → `token refreshed`).
- Refresh endpoint: `POST https://oauth2.googleapis.com/token`.

**Hosts in the host's OAuth sessions** (from its `http_helpers.go` URL log lines):
- `daily-cloudcode-pa.googleapis.com/v1internal:*` (2,547 calls: `loadCodeAssist`, `fetchAvailableModels`, generation);
- `aicode.googleapis.com/v1alpha:fetchConfig`;
- `oauth2.googleapis.com`;
- `play.googleapis.com/log` (telemetry).

The header is presumably `Authorization: Bearer`, the standard for Google OAuth, but it was not observed. Host traffic was not intercepted.

**What the VM does without a keyring.** A VM has no D-Bus session bus, so agy logs `Using file-based token storage because no D-Bus session bus detected`. The changelog confirms it: "bypasses the keyring when no D-Bus session bus is present (headless hosts and containers)". strace of `agy login --status` shows the files it probes:

```
/state/home/.gemini/antigravity-cli/antigravity-oauth-token
/state/home/.gemini/antigravity-cli/antigravity-oauth-token-unified-session
```

The file is JSON (`failed to unmarshal token: invalid character 'e'` for base64). **None of these shapes is accepted** (`unrecognized saved credential format`), each tried with a dummy token:
- golang `oauth2.Token` (`access_token, token_type, expiry`), with or without a dummy `refresh_token`;
- that object wrapped as `{"token":{…}}` or `{"Token":{…}}`;
- camelCase keys (`accessToken`).

The binary is stripped, so the struct wasn't recovered. go-keyring's composite storage most likely keeps the same value in the Keychain and in the file, so **the Keychain item's key names will give the shape**.

**Other auth inputs found in the binary and changelog:**
- `GEMINI_API_KEY`, but only together with `settings.json` `"modelProvider": "gemini"`. With the key alone agy still shows the login picker.
- `AGY_ADC_AUTH` (Application Default Credentials).
- `GOOGLE_GEMINI_BASE_URL`.
- `AGY_ACCOUNT`.
- **No environment variable for a raw OAuth access token.**

**`api_key` mode, verified with a dummy key.** Setup: `--credential gemini=GEMINI_API_KEY@generativelanguage.googleapis.com`.
- The guest sees `SMOL_PLACEHOLDER_GEM…`.
- agy sends the key in the **`x-goog-api-key` header** (seen at `fakegemini`), so substitution works.
- Real endpoint: `400 API key not valid … API_KEY_INVALID`, so the placeholder was swapped for the dummy.
- The key in a query string (`?key=`) is refused by smolvm: `403 placeholders are substituted in request headers only`. agy doesn't do that.
- A value bound from env with `machine credentials add` **does not survive a restart** (`502 credential unavailable` until `credentials refresh`). Bind it with `--secret-file` at create, as P6 does.

### 3. Runtime egress (allowlist deny-all, then `generativelanguage.googleapis.com`)

| Host | What | Needed? |
|---|---|---|
| `generativelanguage.googleapis.com` | inference in `api_key` mode (`/v1beta/models/<m>:streamGenerateContent`) | **yes** (api_key) |
| `daily-cloudcode-pa.googleapis.com`, `aicode.googleapis.com` | inference and config in OAuth mode (host log) | yes, for `reuse` (unverified in a VM) |
| `oauth2.googleapis.com` | token refresh | **no: keep it denied**, so a VM can never refresh |
| `play.googleapis.com` | telemetry (`POST /log`, retried every 5 s: 180 denials in about 30 min). There's no CLI setting to turn it off: `/config` has none, and the opt-in is the account-level ToS checkbox | no |
| `www.gstatic.com` | plugin marketplace JSON at startup | no |
| `raw.githubusercontent.com` | `agy changelog` (falls back to the embedded copy) | no |
| `accounts.google.com` | the login page, opened by the host browser | `login` mode only |

All denials fail cleanly: the session keeps running.

### 4. Interactive launch

**First-run screens:**

| Situation | Screen | OSC 7501 (as Rex records it) |
|---|---|---|
| No credential | "Select login method: Continue with Google / Use enterprise SSO" | `blocked`, kind `auth`, "Sign in required" |
| `api_key`, fresh home | colour-scheme picker, then "Terms of Service & Data Use". **The data-collection checkbox defaults to checked (opted in)** | `blocked`, kind `question`, "Finish setup" |
| Seeded: `settings.json` `{modelProvider, trustedWorkspaces:["/workspace"]}` + `cache/onboarding.json` `{consumerOnboardingComplete:true, enterpriseOnboardingComplete:false, onboardingComplete:true}` | **none**: straight to the prompt | `idle` |

- **No trust dialog** appeared with `trustedWorkspaces` seeded. Not tested without it.
- **The wizard wrote only `cache/onboarding.json`.** The data-use opt-out was not stored locally.

**Flags** (`agy --help`; each was tested in the pane unless marked otherwise):

| Need | Flag | Seen |
|---|---|---|
| model | `--model <id>`, ids from `agy models` (e.g. `gemini-3.6-flash-low`; the list is built in for `api_key`) | the header showed "Gemini 3.6 Flash (Low)". Not persisted to the next start |
| initial prompt, interactive | `-i "<p>"` / `--prompt-interactive` | ran as the first turn |
| continue | `--continue` / `-c` (the most recent conversation in this cwd) | full history restored. `--continue -i "<p>"` works |
| resume by id | `--conversation=<id>` / `-r` / `--resume` | agy prints `agy --conversation=<uuid>` on exit |
| skip permissions | `--dangerously-skip-permissions` | **no warning dialog**. MCP and tools ran without prompts |
| other modes | `--mode accept-edits\|auto\|plan`; settings `agentMode` (default `auto`), `toolPermission` (default `request-review`) | not tested |
| exit | Ctrl-C twice (the same hazard as Claude) | the block exits 0 |
| headless | `-p`: never use it, as with Claude | |

The permission prompt (without the bypass) offers six choices, including "always allow … (Persist to settings.json)". So agy writes `permissions` into `settings.json` itself, and the renderer must merge keys rather than overwrite the file.

### 5. Hooks

agy has `hooks.json`: per user at `~/.gemini/config/hooks.json`, per workspace at `<ws>/.agents/hooks.json`. The format is bundled as docs in `builtin/skills/agy-customizations/docs/hooks.md`. It is **not** Claude's format: top-level keys are *named hooks*, each mapping events to handlers. Handlers run under `sh -c`, take JSON (camelCase) on stdin, must print JSON on stdout, and fail open. The rendered file is in `results/hooks.rendered.json`.

Documented events: `SessionStart`, `PreInvocation`, `PostInvocation`, `PreToolUse`, `PostToolUse`, `Stop`. There are **no `UserPromptSubmit`, `PermissionRequest`, `Notification` or `SessionEnd` hooks.** I added the last three (plus `UserPromptSubmit`) under a separate named hook. The file still loaded (`loaded 2 named hooks`), but none of them ever fired. Exit wasn't captured cleanly.

Observed order for one tool turn (`results/hooks-tool-turn.json`, from a fresh conversation):

```
SessionStart   (first prompt of a NEW conversation only; it fires when the first prompt arrives, not at launch; NOT on --continue)
PreInvocation  invocationNum=0, lastUserInput="<the whole prompt>"     ← the prompt was submitted
PreToolUse     toolCall{id,name:"mcp_agentyard_a2a_ping",args}, stepIdx
PostToolUse    same toolCall.id, error:"" (or the error text)
PostInvocation invocationNum=0
PreInvocation  invocationNum=1 … PostInvocation
Stop           terminationReason:"NO_TOOL_CALL", fullyIdle:true, error:""
```

Every payload carries `conversationId, rootConversationId, cwd, workspacePaths, transcriptPath, artifactDirectoryPath, modelName, lastUserInput, hookEventName`.

**The brief:** a `SessionStart` hook that prints `{"injectSteps":[{"systemMessage":{"systemMessage":"AGENTYARD-BRIEF: …"}}]}` puts it in the model's context, seen in the request at `fakegemini`. The step persists in the conversation. It is **not** re-injected on `--continue`, because SessionStart doesn't fire then.

Other cases:

| Case | Hooks | OSC 7501 |
|---|---|---|
| permission prompt (MCP tool) | `PreToolUse`, then nothing while the dialog is up | `blocked`, kind `permission`, "Approve McpTool: agentyard/a2a_ping" |
| `ask_question` | `PreToolUse` (`ask_question`), then nothing | `blocked`, kind `question`, "Pick one" |
| Esc during a 60 s MCP call | **nothing** (no PostToolUse, no Stop). The MCP call gets a cancel | `idle` at once. The screen says "Interrupted · What should Antigravity CLI do instead?" |
| API error (bad key) | `Stop` with `terminationReason:"ERROR"` and `error:"generating and executing: Error 400, … API key not valid…"` | `error`, with the message |
| a normal reply | `Stop` with `NO_TOOL_CALL` | `working` → `done`, with the reply's first text as `msg` |

**State map:**

| Signal | agentyard state |
|---|---|
| spawn → first OSC `idle` | `starting` → `idle`. Start check: OSC `blocked`/`auth` = no login; `blocked`/`question` "Finish setup" = an unseeded state dir |
| `PreInvocation` with `invocationNum == 0` | `working`. Confirm delivery here: `lastUserInput` contains the task header |
| `PreInvocation` n>0, `PreToolUse`, `PostToolUse`, `PostInvocation` | `working` |
| `Stop` `NO_TOOL_CALL` / `INJECTED_RESPONSE` / `TERMINAL_*` | `idle` if `fullyIdle`, else **`waiting`** (background tasks, like Claude's `background_tasks`) |
| `Stop` `ERROR` | `error`. The `error` text says whether it was auth (re-deliver after a token fix) |
| `Stop` `USER_CANCELED` | `idle` (documented; not seen, because Esc fires nothing) |
| OSC `blocked` (kind `permission` / `question` / `auth`) | **`blocked`, from OSC only.** No hook covers it |
| OSC `idle` or `done` later than the last `working` hook | `idle` (the Esc case, the same rule as Claude's) |
| block `child_exited` | `stopped` |

### 6. MCP

- **Config.** stdio servers come from `~/.gemini/config/mcp_config.json` (`{"mcpServers":{name:{command,args,env,disabled,timeoutSeconds,tools}}}`). `agy mcp add` writes the same thing.
- **Protocol.** agy speaks **MCP 2026-07-28** (`server/discover`, then `tools/list`, `subscriptions/listen`), and the P4 shim (Go SDK v1.9.1) handled it unchanged. VM → shim → `/run/agentyard.sock` → host broker worked first time (`results/mcp-agy-to-shim.head.jsonl`).
- **`_meta` on calls:** `antigravity.google/conversation_id`, `root_conversation_id` and `artifacts_dir`, worth logging in the audit trail (the equivalent of `claudecode/toolUseId`).
- **progressToken:** sent on every call (`<uuid>:<n>`). The broker's progress notifications reached agy (17 in 3 min, 19 in 3m20s; `results/mcp-progress-sample.jsonl`). The pane shows "Calling MCP tool… 1m 2s".
- **Lazy tools by default.** The model sees one generic tool, `call_mcp_tool(ServerName, ToolName, Arguments)`, and is told to read the tool's schema file first (`results/tool-decls.json`).
  - `"tools": {"a2a_ping": {"eager": true}, …}` declares each tool directly as `mcp_agentyard_a2a_ping`.
  - **An eager tool gets an extra required `toolSummary` argument.** `{"eager": true}` at the `tools` level is invalid, and the whole server is then **skipped** (`Skipping invalid MCP server config`; only the log says so).
- **Timeout: no background hand-off.**

  | Call | `timeoutSeconds` | Result |
  |---|---|---|
  | `a2a_wait` 300 s, progress every 10 s | default | at **3m0s** agy sends a cancel (the shim relays it to the broker) and the model gets `MCP tool call to server "agentyard" timed out after 3m0s: context deadline exceeded` (`PostToolUse` `error`) |
  | `a2a_wait` 200 s, progress | `600` | finished in 3m20s, 19 progress, result returned |

  Progress does **not** extend the 3-minute limit. Throughout the wait OSC says `working` and the pane can't take work. Esc cancels the call.
- **Permissions.** By default every MCP tool asks "Allow calling this tool?". `--dangerously-skip-permissions` removes the prompt. Not tested: a rendered allow rule (the changelog mentions `mcp(server/tool)` rules in `permissions`).

### 7. Delivery

One `rex block call write` of `ESC[200~ … ESC[201~\r` (deliver.sh's `send_once`) submits **exactly one prompt** each time:

| Payload | Result |
|---|---|
| 1 line with the `[a2a · from … · task t-1]` header | one turn; `PreInvocation` `invocationNum 0`, `lastUserInput` = the exact text |
| 5 lines | one turn; full text (86 chars) in `lastUserInput`. Shown in full, **not** collapsed into a chip |
| 50,543 bytes | one turn; 50,676 chars of user text reached the model. The header stays visible on screen |

agy has `queuedMessages: "queue"`: input typed while it's working is queued by agy itself. agentyard still queues on its own side (§3) and shouldn't rely on this.

### 8. Status OSC

- **agy emits OSC 7501 itself** (`app: "antigravity"`) after checking that the terminal supports it.
- The throwaway Rex server recorded it as the block's `program_status` with no setup.
- States seen: `idle`, `working`, `done` (msg = the reply), `blocked` (kinds `auth`, `question`, `permission`; msg = the prompt), `error` (msg = the error).
- Env: `AGY_CLI_OSC7501=on|off` and `AGY_CLI_OSC7501_MESSAGES`. It also emits OSC 9;4 progress (`AGY_CLI_OSC94`).

## Answers

| # | Answer |
|---|---|
| 1 Install | Pinned GCS tarball (the cask's URL, its sha256), 116 MB → one 334 MB glibc binary in `/opt/agy`, plus an auto-update-off wrapper. Build egress `storage.googleapis.com` only. Runs fine in smolvm |
| 2 Login | macOS: **Keychain** (go-keyring). **Stopped there, Keychain not read.** Linux VM: file storage at `~/.gemini/antigravity-cli/antigravity-oauth-token`; its JSON shape is unknown (oauth2.Token shapes are rejected). OAuth access token: 3,600 s, refreshed by the host agy only while it runs. Inference `daily-cloudcode-pa.googleapis.com` (Bearer, assumed), refresh `oauth2.googleapis.com`. No env var for a raw access token. **`api_key` works**: `GEMINI_API_KEY` + `modelProvider: "gemini"`, `x-goog-api-key` header, substituted by `--credential` |
| 3 Egress | api_key: `generativelanguage.googleapis.com` only. reuse: `daily-cloudcode-pa.googleapis.com`, `aicode.googleapis.com` (from host logs). Denied, harmless: `play.googleapis.com` (telemetry, can't be turned off), `www.gstatic.com`, `raw.githubusercontent.com`. Keep `oauth2.googleapis.com` denied |
| 4 Launch | Seed `settings.json` (`modelProvider`, `trustedWorkspaces`) + `cache/onboarding.json` → no first-run screens. `--model`, `-i "<p>"`, `--continue` / `--conversation=<id>`, `--dangerously-skip-permissions` (no warning dialog) |
| 5 Hooks | Yes: SessionStart, PreInvocation, PostInvocation, PreToolUse, PostToolUse, Stop (`terminationReason`, `fullyIdle`). No permission, prompt-submit or end hooks: blocked comes from OSC 7501, and "prompt submitted" is `PreInvocation invocationNum 0` |
| 6 MCP | Yes: stdio from `mcp_config.json`, MCP 2026-07-28, progressToken on every call, progress delivered. **Hard 3-minute call limit by default** (a cancel is sent). `timeoutSeconds` raises it, with no backgrounding. Tools lazy unless `tools.<name>.eager` |
| 7 Delivery | Yes: one write = one prompt at 1 line, 5 lines and 50 KB |
| 8 OSC | Yes: OSC 7501 with states and kinds (auth, question, permission), plus OSC 9;4 |

## Adapter spec: `internal/harness/agy`

**Install (template tier).**
- `toolchain.harness_version` = the cask's `"<ver>,<build>"` pair, plus its sha256 for `arm64_linux`; both go into the template hash.
- Install script: `template/install-agy.sh`, with build egress `storage.googleapis.com`.

**Config dir.** Mount `<state>/gemini` at `/home/agent/.gemini`, or set `HOME=/state/home` as here. agy has no config-dir variable: it always uses `$HOME/.gemini`. Every write goes through `os.Root`, atomically, at 0600.

**Render** (from the host, before agy starts):

| File (under `~/.gemini/`) | Keys agentyard owns | Merge rule |
|---|---|---|
| `antigravity-cli/settings.json` | `trustedWorkspaces` ∋ `/workspace`; `modelProvider: "gemini"` in `api_key` mode only (removed in `reuse`); `model` only if the spec pins one (the flag wins anyway); `permissions` from the spec | merge: agy itself writes "always allow" rules here |
| `antigravity-cli/cache/onboarding.json` | `consumerOnboardingComplete: true, enterpriseOnboardingComplete: false, onboardingComplete: true` | overwrite |
| `config/hooks.json` | the named hook `"agentyard"`: `SessionStart` (relay + brief), `PreInvocation`, `PostInvocation`, `Stop` (flat lists), `PreToolUse` / `PostToolUse` (`[{matcher:"*", hooks:[…]}]`), every handler `{type:"command", command:"/opt/agentyard/agentyard-guest hook agy <Event>", timeout:10}` | the spec owns key `"agentyard"` and keeps other named hooks. The relay must print valid JSON (`{}`, or the brief for SessionStart) |
| `config/mcp_config.json` | `mcpServers.agentyard = {command:"/opt/agentyard/agentyard-guest", args:["mcp"], timeoutSeconds:<wait cap + 60>, tools:{"a2a_list_peers":{"eager":true}, …each a2a_* tool…}}`, plus the spec's other servers | the spec owns `mcpServers` (as for Claude). **Validate before writing**: an invalid entry is silently skipped |
| `config/AGENTS.md` | the spec's instructions (the global rules file; `GEMINI.md` also works) | marker header, as for Claude's `CLAUDE.md` |
| `antigravity-cli/antigravity-oauth-token` | `reuse` only: a placeholder access token, far-future expiry, **no refresh token**, in agy's file format (still to be confirmed, see Open questions) | overwrite at every start (placeholders change per create) |

The repo's own `<ws>/.agents/hooks.json` and `AGENTS.md` / `GEMINI.md` still apply, and are left alone.

**Credentials:**
- **`api_key` (verified):** `--secret-file GEMINI_API_KEY=<host-only key file> --credential gemini=GEMINI_API_KEY@generativelanguage.googleapis.com`. The guest's `GEMINI_API_KEY` then holds only the placeholder. Egress allowlist: `generativelanguage.googleapis.com`.
- **`reuse` (proposed, not verified):** a host-only token file fed by agentyard's read of the agy Keychain item, plus `--credential agy=AGENTYARD_AGY_TOKEN@daily-cloudcode-pa.googleapis.com,cloudcode-pa.googleapis.com,aicode.googleapis.com,www.googleapis.com`.
  - The placeholder goes into the token file above.
  - Egress: those hosts, with `oauth2.googleapis.com` denied.
  - **Lifetime 1 h.** It is refreshed only while the user's host agy is running (see Open questions).
- **Chosen projection:** `api_key` whenever the spec names a key. `reuse` stays the default only once the token-file shape and the header are confirmed. Until then, an agy agent with no key fails its start check (`blocked`/`auth`) with a clear message.
- **`login`:** `agy login --no-browser` in the agent pane (a paste-code flow). It is an independent grant stored in the VM's state dir, so the secret is in the VM. Egress during login: add `accounts.google.com` and `oauth2.googleapis.com`.

**Launch** (§2.1 step 5):

```text
smolvm machine exec -it -e COLORTERM=truecolor -e TZ=<host tz> --name <p>-agent -- \
  agy [--model <id>] [--dangerously-skip-permissions | --mode <accept-edits|auto|plan>] \
      [--continue | --conversation=<id>] [-i "<envelope>"]
```

- Track the conversation id from any hook's `conversationId` to get `--conversation`.
- Exit and relaunch exactly as for Claude (`--continue`).
- Never `-p`. Never send Ctrl-C or Esc.

**State:** the map in Results 5. The combining rules of §3 apply, with **OSC 7501 as the only source of `blocked`**. The start check reads OSC directly (`auth`, or `question` "Finish setup"), with no screen parsing needed.

**Delivery:** unchanged (one write). Confirm via `PreInvocation` `invocationNum == 0` whose `lastUserInput` contains the task header.

## Proposed plan changes

1. **§6 agy hosts:** replace "`accounts.google.com`, `oauth2.googleapis.com`, model endpoints; not yet captured" with the table in Results 3. `api_key`: `generativelanguage.googleapis.com`. `reuse`: `daily-cloudcode-pa.googleapis.com`, `aicode.googleapis.com` (+ `www.googleapis.com` for userinfo, inferred). Never allow `oauth2.googleapis.com` except in `login` mode. Telemetry (`play.googleapis.com`) is denied and can't be turned off.
2. **§6 recommended projection for agy:** "`api_key`, verified via `x-goog-api-key` substitution. `reuse` = placeholder in `~/.gemini/antigravity-cli/antigravity-oauth-token`, file storage chosen because the VM has no D-Bus; the format is pending. The access token lives 1 h and only the running host agy refreshes it." Replace P6's "agy: keyring-only, no file fallback" (wrong: there is a file fallback).
3. **§4.2 long calls, per harness:** agy has no background hand-off and a 3-minute default per-call MCP limit that progress doesn't extend. Render `timeoutSeconds` ≥ the wait cap. For agy, default `a2a_send_task(wait=true)` to a cap of about 2 minutes, then return `{status:"working", task_id}` so the turn ends and the reply comes back typed in (§3). A longer cap locks the pane for the whole wait.
4. **§3 state sources:** add agy's hook map (Results 5) and the rule "agy has no permission hook: `blocked` comes from OSC 7501 alone (`kind` permission/question/auth)". agy's OSC carries a `kind`, so the start check needs no screen parse.
5. **§4.1 brief:** agy's SessionStart fires on the first prompt of a new conversation, never on `--continue`, and its output is `injectSteps` (not stdout text). The brief persists in the conversation. For changes, inject with `PreInvocation` at `invocationNum == 0`. MCP tools are lazy (`call_mcp_tool`) unless rendered `eager`. Render the `a2a_*` tools eager and name them `mcp_agentyard_a2a_*` in the brief.
6. **§2.1 rule "never mount a harness's config dir":** also holds for agy. Its host token is in the Keychain anyway, and `~/.gemini/config/hooks.json` would be a host-escape vector.
7. **§10:** add P9 to the Phase 0 table. `reuse` for agy stays open until the Keychain projection is done.

## Open questions

- **The token-file format.** Read the agy Keychain item on the host (the user or the main session) and record its key names. Write that shape with a placeholder access token and no refresh token, then check that `agy login --status` exits 0. Then verify the header and hosts with `--credential` against the real login, using one cheap call.
- **What a VM agy does at expiry with no refresh token.** Does it send the stale token anyway (as Claude does) or try `oauth2.googleapis.com`? With that host denied, the only risk is a failed turn, not a rotated login. Google refresh tokens normally don't rotate, but that's unverified for this client.
- **Who refreshes after the 1-hour mark.** A running host agy refreshes every 55 minutes; a closed one doesn't. Options:
  - (a) ask the user to keep agy open, or show `stale` in `agentyard status`;
  - (b) `api_key`;
  - (c) `login` in the VM;
  - (d) agentyard refreshes from the Keychain refresh token on the host. This is ruled out by the current rule, and it needs a decision because Google's token endpoint doesn't rotate.
- Which `toolPermission` / `permissions` values pre-approve the agentyard MCP tools without `--dangerously-skip-permissions` (`mcp(agentyard/*)`?).
- Does `SessionEnd` exist (it's in the binary's strings) and fire on exit? Not captured.
- Does the trust dialog appear when `trustedWorkspaces` isn't seeded, and what is its default? Not tested, because it was always seeded.
- The pack step didn't run on this host (disk). `build-template.sh` is written but its pack is untested.

## Addendum (main session): the host login's format
Read by the main session with `security find-generic-password -s gemini -a antigravity -w` (no dialog; shape only, values never printed):
`go-keyring-base64:` + base64 of `{"token":{"access_token":str,"token_type":str,"refresh_token":str,"expiry":str(RFC 3339),"expires_in":int},"auth_method":str,"id_token_email":str}`.
The VM file `antigravity-oauth-token` most likely takes the same JSON (with or without the `go-keyring-base64:` wrapper): the placeholder needs `token.access_token` = placeholder, no `refresh_token`, and `auth_method` copied. Untested.
