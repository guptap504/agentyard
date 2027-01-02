-- The OpenAI Codex CLI, for every isolation.
--
-- Codex keeps everything in CODEX_HOME, which agentyard points at
-- <state>/codex: the agent's state, so it survives a new instance, and on the
-- host never the user's own ~/.codex. Before Codex starts, render writes into
-- it:
--
--   config.toml: agentyard's keys merged in (Codex writes its own into this
--     file too: trust answers, dismissed notices), the rest kept. Update
--     checks, analytics, feedback, OpenTelemetry, its daemon, plugins and
--     ChatGPT apps are off; the workdir is trusted; agentyard's MCP server (and
--     the spec's) with a time limit past the longest wait and no approval
--     prompt; agentyard's hooks trusted by their hashes, so Codex runs them
--     without asking.
--   hooks.json: agentyard's hooks.
--   AGENTS.md: the spec's instructions (the repo's own is still read).
--   auth.json: the login Codex sees. For the host's ChatGPT login it has the
--     placeholder as its access token, no refresh token, and an unsigned
--     id_token with what's no secret of the login; with an API key, the
--     placeholder as the key. The real one is swapped in on the way out.
--
-- The brief goes in through the SessionStart hook's additionalContext, which
-- Codex runs at the first prompt. It fires no hook at launch, so its window
-- title stands for its status: a spinner while it works, "[ ! ] Action
-- Required" when it asks.

connector {
  api = 6,
  version = 2,
  kind = "harness",
  name = "codex",
  title = "Codex CLI",
  about = "OpenAI's coding agent",
  hosts = {
    "chatgpt.com", "api.openai.com", "auth.openai.com",
    "github.com", "api.github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com",
  },
  reads = {
    files = { "~/.codex/config.toml", "~/.codex/auth.json", "$CODEX_HOME/config.toml", "$CODEX_HOME/auth.json" },
    items = { "Codex Auth" },
    env = { "CODEX_HOME" },
    keys = { "CODEX_ACCESS_TOKEN" },
  },
}

-- The pinned version (its release tag is rust-v<version>), and the oldest
-- agentyard runs: the config keys, the hooks' trust hashes and the title are
-- as checked for it.
local VERSION, MIN_VERSION = "0.180.0", "0.179.0"

-- Each platform's Rust target in the package names.
local release = "https://github.com/openai/codex/releases/download/rust-v"
local triples = {
  ["linux/amd64"] = "x86_64-unknown-linux-musl",
  ["linux/arm64"] = "aarch64-unknown-linux-musl",
  ["darwin/arm64"] = "aarch64-apple-darwin",
  ["darwin/amd64"] = "x86_64-apple-darwin",
  ["windows/amd64"] = "x86_64-pc-windows-msvc",
  ["windows/arm64"] = "aarch64-pc-windows-msvc",
}

-- Their checksums: the release's codex-package_SHA256SUMS (the same as
-- GitHub's digests). The package is what Codex's own installers install:
-- bin/codex and its helpers.
local pins = {
  ["0.180.0"] = {
    ["linux/amd64"] = "2cb8bcc392ab7d5a18e767bbd7350fbd88d499ada25d6ba7baaf33dc10b70cb2",
    ["linux/arm64"] = "bb96fb69894e0047233cb116a231cb14048c48245dd3a78cc4133925e5c580d8",
    ["darwin/arm64"] = "5f97f7d00c22de7823bfd2da5561a0f76c444749b7b0917fd6ffaa33831934b1",
    ["darwin/amd64"] = "e3f772f590c2faf3bfee44c96b3c24f6491cc5b142356a32a567110afede27de",
    ["windows/amd64"] = "d2a45511115ca306fe7827d55e202af3ac25a200962a6ac4cdbb35a621dcfa8b",
    ["windows/arm64"] = "9cffd269f31e71f7910ce3f1517a272a931cd9a57fedc087a6e31dbae67130bd",
  },
  ["0.179.0"] = {
    ["linux/amd64"] = "415bdd1152999b6d54c36986fb8f0b6fcf0ed6dfd1fdeab6f3137273cf1eb3cf",
    ["linux/arm64"] = "2e03124a73bd05e332fca1d82beccdcdc05890ec3629fba919aa4044bec7d179",
    ["darwin/arm64"] = "f5ddaf7d46079c0129c96a7f338aaa45720dc01ff0c27354c211e7beeecc9333",
    ["darwin/amd64"] = "5010d99ff76640592280ef1a9af4b784ea7dd035baddca03894bc32892c03f61",
    ["windows/amd64"] = "8de841b1c6a3615a95f573ea20825d8b1f7f3c545a8dc6ebc5c1e0fcb0c1cf16",
    ["windows/arm64"] = "0e5247554fdec87255c6c3d660e9f73ed5ed2d5728480d93fc808a7c3778ce6c",
  },
}

local function package_name(platform) return "codex-package-" .. triples[platform] .. ".tar.gz" end

local function build(version, platform)
  local sum = install.sum(pins, version, platform)
  if sum == "" or not triples[platform] then return nil, false end
  local name = package_name(platform)
  return { url = release .. version .. "/" .. name, name = name, sum = sum }, true
end

local function artifacts()
  local out = {}
  for v, sums in pairs(pins) do
    out[v] = {}
    for p in pairs(sums) do out[v][p] = build(v, p) or {} end
  end
  return out
end

local function release_of(get, version)
  local builds = {}
  for p in pairs(triples) do builds[p] = package_name(p) end
  return install.github(get, "openai/codex", "rust-v", builds, version)
end

local HOME = "CODEX_HOME" -- it points Codex at its config home

-- Rendered files, in CODEX_HOME.
local CONFIG = "config.toml"
local HOOKS = "hooks.json"
local INSTRUCTIONS = "AGENTS.md"
local AUTH = "auth.json"
-- Where a login made in the sandbox goes when reuse or an API key replaces it,
-- so changing modes never loses it.
local BACKUP = AUTH .. ".agentyard-login-backup"
-- It starts the AGENTS.md agentyard writes, so only that one is ever removed.
local MARK = "<!-- agentyard: the spec's instructions -->\n"

local CHATGPT = "chatgpt.com"     -- a ChatGPT login's inference (backend-api/codex) and account calls
local API = "api.openai.com"      -- an API key's inference
local SIGN_IN = "auth.openai.com" -- login and refresh: only ever allowed in login mode

-- Where on chatgpt.com a reused ChatGPT login goes: inference
-- (codex/responses, codex/models) and account calls (wham/accounts/check,
-- usage, settings…). Nothing else there gets the token, so an agent can't use
-- it for the rest of ChatGPT (conversations, files, connectors); plugins and
-- apps, under ps/, are off.
local PATHS = { "/backend-api/codex", "/backend-api/wham" }

local TOKEN_ENV = "AGENTYARD_CODEX_TOKEN"   -- the reused ChatGPT login's placeholder
local KEY_ENV = "AGENTYARD_CODEX_KEY"       -- the API key's
local LOGIN_FILE_ENV = "AGENTYARD_CODEX_LOGIN_FILE" -- an auth.json to use instead of the user's (dev and tests)
local TOKEN_FILE = "codex-access-token"     -- the host login's access token, in the secrets folder
local KEY_FILE = ".openai-api-key"          -- an agent's API key, there
local KEY_PREFIX = "sk-"                    -- starts the swap proxy's placeholder, so it looks like a key

local HOOK_EVENTS = { "SessionStart", "UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "PostModelRequest", "Stop", "Interrupt", "SessionEnd" }

-- Seconds, which the trust hash covers too. SessionEnd and Interrupt allow at
-- most 3.
local HOOK_TIME = { SessionStart = 10, SessionEnd = 2, Interrupt = 2 }

-- What agentyard's MCP server needs of the agent's environment: Codex starts
-- servers with only a few variables of its own, and those it's told to pass.
local GUEST_VARS = { "AGENTYARD_SOCK", "AGENTYARD_STATE", "AGENTYARD_AGENT" }

-- Past the longest a2a_send_task wait (60 minutes). Codex's own default is
-- 300 s, and progress doesn't extend it.
local MCP_TIME = 3720

local CONTINUE = { "resume", "--last" } -- with no session in the folder, Codex starts a new one

local function config_dir(state) return path.join(state, "codex") end

---- Install

local function pinned(version) return { pins = "Codex", name = "Codex", version = version, artifact = later("build") } end

-- macOS and Linux (sh, $1 the version).
local function host_script(version)
  return install.sh(pinned(version), path.to_slash(install.folder(version)), '"$d"', "download.tar.gz") .. [[
tar -xzf "$t" -C "$d" --exclude=codex-resources/voice
rm -f "$t"
"$d/bin/codex" --version >/dev/null
]]
end

-- Windows: PowerShell, a script block the version is put after. The package is
-- a tar.gz, which Windows' own tar unpacks.
local function win_script(version)
  return install.powershell(pinned(version), install.folder(version), false) .. [[
New-Item -ItemType Directory -Force -Path $d | Out-Null
$t = Join-Path $d 'download.tar.gz'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t
if ((Get-FileHash -Algorithm $alg $t).Hash.ToLower() -ne $sha) { Remove-Item $t; throw 'the Codex download does not match its checksum' }
& tar.exe -xzf $t -C $d --exclude=codex-resources/voice
if ($LASTEXITCODE -ne 0) { throw 'unpacking Codex failed' }
Remove-Item $t
Get-ChildItem -Recurse $d | Unblock-File
& (Join-Path $d 'bin\codex.exe') --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Codex $v doesn't run" }
} ]]
end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local dir = install.folder(version)
  local via = "the package from OpenAI's GitHub releases (checked against its published checksum)"
  return {
    layer = install.linux { title = "Codex CLI", binary = "codex", artifact = later("build"), program = "bin/codex", exclude = "codex-resources/voice" },
    -- A codex the user has already (on the PATH) is used instead only when
    -- it's on this version's release line: the hooks' trust hashes and the
    -- config keys may be others on the next.
    host = {
      version = version,
      script = host_script(version),
      win_script = win_script(version),
      via = via, win_via = via,
      ["local"] = path.join(dir, "bin"),
      link = "codex",
      same_line = true,
      sign_in = "agents reuse this account's Codex login (sign in with codex once, if you haven't), or set auth: { codex: { api_key: keychain:<service> } }",
      download = path.join(dir, "*download*"), -- the scripts download to download*, or <name>.download
      package = later("package", version),
    },
  }
end

---- The agent's own auth.json

-- is_ours: an auth.json with agentyard's placeholder in it. Also whether that
-- stands for an API key.
local function is_ours(b)
  local v, e = json.read(b, {
    auth_mode = "string", OPENAI_API_KEY = "secret", last_refresh = "string",
    tokens = { id_token = "secret", access_token = "secret", refresh_token = "secret", account_id = "string" },
  })
  if e or not v then return false end
  local t = v.tokens
  if v.OPENAI_API_KEY and v.OPENAI_API_KEY:placeholder()
    or t and t.access_token and t.access_token:placeholder() and (not t.refresh_token or t.refresh_token:is("")) then
    return true, v.auth_mode == "apikey"
  end
  return false
end

-- login_state looks at the agent's auth.json: "ours" is agentyard's placeholder
-- for reuse, "sandbox" a login made in its window, nil none.
local function login_state(state)
  local f = path.join(config_dir(state), AUTH)
  local at = files.look(f)
  if not at or at.kind ~= "file" or at.size > 1 << 20 then return nil end
  local b = try(files.read, f)
  if not b or b:blank() then return nil end
  local ours, key = is_ours(b)
  if not ours then return "sandbox" end
  -- An API key's placeholder says nothing about the default: the key is no
  -- longer named.
  if key then return nil end
  return "ours"
end

-- auth_mode is Codex's auth mode in a sandbox, with a note when it's a default.
-- A default stays: a state dir with a login made in the window keeps login, and
-- one with agentyard's placeholder keeps reuse. Only a first start asks the
-- host.
local function auth_mode(auth, state)
  if not auth.default then return auth.mode, "" end
  local is = login_state(state)
  if is == "sandbox" then return "login", "default: the agent's own Codex login (made in its window) is kept" end
  if is == "ours" then
    return "reuse", "default: reusing the host's Codex login, as at the first start (run codex on the host to keep it fresh)"
  end
  if auth.host_login and auth.host_login() then
    return "reuse", "default: the host's Codex login is fresh, so it's reused"
  end
  return "login", "default: no fresh host Codex login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { codex: { api_key: keychain:<service> } }"
end

---- Configure

-- host_key: the host login agentyard last read is an API key.
local function host_key(auth)
  if not auth.host_meta then return false end
  local m, ok = auth.host_meta()
  return ok and m.kind == "api_key"
end

-- has_conversation: sessions/YYYY/MM/DD/rollout-*.jsonl.
local function has_conversation(state)
  return #files.glob(path.join(config_dir(state), "sessions", "*", "*", "*", "rollout-*.jsonl")) > 0
end

local function secret_file(inp, name) return path.join(inp.home, "secrets", name) end

-- The bindings: of the API key that mesh.yaml names, of the host Codex's own,
-- and of the host's ChatGPT sign-in. Each placeholder is rendered into
-- auth.json, never put in the environment that Codex's tools see.
local function spec_key(inp)
  return {
    env = KEY_ENV, binding = "openai", hosts = { API },
    source = inp.auth.api_key .. " (from mesh.yaml auth)", file = secret_file(inp, inp.name .. KEY_FILE),
  }
end

local function reused_key(inp)
  return {
    env = KEY_ENV, binding = "codex", hosts = { API }, host_login = true,
    source = "the host Codex's API key (its auth.json or OS store), re-read from the host at every start", file = secret_file(inp, TOKEN_FILE),
  }
end

local function reused_token(inp, source)
  return {
    env = TOKEN_ENV, binding = "codex", hosts = { CHATGPT }, host_login = true, paths = { [CHATGPT] = PATHS },
    source = source, file = secret_file(inp, TOKEN_FILE),
  }
end

local ONLY_THERE = CHATGPT .. table.concat(PATHS, ", ") .. " (other paths there are refused)"

-- credentials are a sandbox's: smolvm swaps in a VM, the daemon's proxy in a
-- dev container or gVisor.
local function credentials(inp, mode)
  local vm = inp.isolation == "vm"
  local swaps = "smolvm swaps"
  if not vm then swaps = "the daemon's swap proxy swaps" end
  local function key(c, what)
    c.in_vm = "a placeholder (the OPENAI_API_KEY in " .. AUTH .. "); " .. swaps .. what .. API
    if not vm then c.prefix = KEY_PREFIX end
    return { c }
  end
  if mode == "api_key" then return key(spec_key(inp), " in the key on requests to ") end
  if mode ~= "reuse" then return {} end
  if host_key(inp.auth) then return key(reused_key(inp), " in the host Codex's key on requests to ") end
  local c = reused_token(inp, "the host's Codex login (~/.codex/auth.json): access token only, never the refresh token; rewritten when the host Codex refreshes it")
  c.in_vm = "a placeholder (the access_token in " .. AUTH .. ", with no refresh token); " .. swaps .. " in the token on requests to "
    .. (vm and CHATGPT .. " (smolvm can't keep it to " .. table.concat(PATHS, ", ") .. ")" or ONLY_THERE)
  return { c }
end

-- host_auth is how an unisolated Codex signs in. Its home is the agent's state
-- dir, never ~/.codex, so it can't use the account's login in place (two
-- Codexes refreshing one login would sign the user out: its refresh tokens are
-- good once). With an API key, or the account's own Codex login reused, it has
-- a placeholder the daemon's swap proxy replaces. With neither, it shows its
-- sign-in screen, and that login stays in the agent's state dir.
local function host_auth(inp, c)
  local auth = inp.auth
  local function nothing(what, where)
    return "nothing secret: the " .. what .. " in " .. AUTH .. " is a placeholder the daemon's swap proxy replaces on requests to " .. where
  end
  if auth.mode == "api_key" and auth.api_key ~= "" then
    c.auth_mode, c.auth_note = "api_key", "the API key mesh.yaml names, swapped in by the daemon's proxy; Codex holds a placeholder"
    local cr = spec_key(inp)
    cr.prefix, cr.in_vm = KEY_PREFIX, nothing("key", API)
    c.credentials = { cr }
  elseif auth.mode == "login" then
    c.auth_mode, c.auth_note = "login", "Codex's own login: sign in once in the agent's window (kept in its state dir)"
  elseif host_key(auth) then
    c.auth_mode, c.auth_note = "reuse", "this account's own Codex API key, swapped in by the daemon's proxy; Codex holds a placeholder"
    local cr = reused_key(inp)
    cr.prefix, cr.in_vm = KEY_PREFIX, nothing("key", API)
    c.credentials = { cr }
  else
    c.auth_mode = "reuse"
    c.auth_note = "this account's own Codex login (~/.codex/auth.json), its access token swapped in by the daemon's proxy; Codex holds a placeholder and never refreshes it"
    local cr = reused_token(inp, "this account's Codex login: access token only, never the refresh token; rewritten when your own Codex refreshes it")
    cr.in_vm = nothing("access_token", ONLY_THERE)
    c.credentials = { cr }
  end
end

-- egress is the harness's own hosts. auth.openai.com is there only in login
-- mode, so a sandbox can never refresh a reused login.
local function egress(mode)
  return ({ api_key = { API }, reuse = { CHATGPT } })[mode] or { CHATGPT, SIGN_IN, API }
end

local function hook_command(exe, event) return exe .. " guest hook --harness codex " .. event end

local function handler(exe, event)
  return { type = "command", command = hook_command(exe, event), timeout = HOOK_TIME[event] or 5 }
end

-- snake is an event's name in a trust key: SessionStart is session_start.
local function snake(event) return text.lower(re.replace("(.)([A-Z])", event, "${1}_$2")) end

-- trust_hash is the hash Codex trusts a hook by (its hook_hash): of the
-- compact JSON, its names sorted, of the event and its handler. A group with a
-- matcher would have that in it too; agentyard's have none.
local function trust_hash(event, h)
  return "sha256:" .. hash.sha256(json.encode {
    event_name = snake(event),
    hooks = { { type = h.type, command = h.command, timeout = h.timeout, async = false } },
  })
end

-- hooks_json has one group for each event, with one handler, so each is
-- trusted as "<file>:<event>:0:0".
local function hooks_json(exe)
  local hooks = {}
  for _, ev in ipairs(HOOK_EVENTS) do hooks[ev] = { { hooks = { handler(exe, ev) } } } end
  return json.file { hooks = hooks }
end

local function trust(exe, hooks_path)
  local state = {}
  for _, ev in ipairs(HOOK_EVENTS) do
    state[hooks_path .. ":" .. snake(ev) .. ":0:0"] = { trusted_hash = trust_hash(ev, handler(exe, ev)) }
  end
  return state
end

-- seen_at is a path as Codex names it: with the links on its way followed (an
-- agentyard home behind one), else it asks about hooks that agentyard trusts.
-- What isn't there yet has none.
local function seen_at(inp, at)
  if inp.isolation ~= "none" then return at end
  local dir, rest = at, ""
  while true do
    local p = files.real(dir)
    if p then return path.join(p, rest) end
    local up = path.dir(dir)
    if up == dir then return at end
    dir, rest = up, path.join(path.base(dir), rest)
  end
end

-- The newer models Codex's own catalogue offers in place of older ones, as it
-- notes that its user has seen the offer: it asks at the first start ("Try new
-- model"), before it takes a task, and the agent's model is what mesh.yaml
-- says. Not the two it has dropped (gpt-5.4 and gpt-5.4-mini).
local function keep_model()
  return { ["gpt-5.5"] = "gpt-6-sol", ["gpt-5.6-sol"] = "gpt-6-sol", ["gpt-5.6-terra"] = "gpt-6-sol", ["gpt-5.6-luna"] = "gpt-6-luna" }
end

-- servers are the agent's MCP servers: agentyard's own, with no approval prompt
-- and a time limit past its longest wait, and the spec's.
local function servers(inp)
  local ay = inp.agentyard
  local out = {
    [ay.name] = {
      command = ay.command[1], args = from(ay.command, 2),
      env = { AGENTYARD_HARNESS = "codex" }, env_vars = GUEST_VARS,
      startup_timeout_sec = 30, tool_timeout_sec = MCP_TIME, default_tools_approval_mode = "approve",
    },
  }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      out[m.name] = { url = m.url }
    else
      out[m.name] = { command = m.command[1], args = from(m.command, 2), env = m.env and next(m.env) and m.env or nil }
    end
  end
  return out
end

-- config is agentyard's keys in config.toml.
local function config(inp, hooks_path)
  -- Codex asks when the model wants more than its own sandbox gives: the
  -- closest it has to asking before each tool use.
  local approval, sandbox = "on-request", "workspace-write"
  if inp.permissions.mode == "skip" then approval, sandbox = "never", "danger-full-access" end
  return {
    approval_policy = approval,
    -- Who answers those: the user, or a second model that looks at the risk.
    approvals_reviewer = inp.permissions.mode == "auto" and "auto_review" or "user",
    sandbox_mode = sandbox,
    check_for_update_on_startup = false,
    cli_auth_credentials_store = "file",
    file_opener = "none",
    analytics = { enabled = false },
    feedback = { enabled = false },
    otel = { exporter = "none", metrics_exporter = "none", trace_exporter = "none" },
    features = {
      daemon_auto_start = false, daemon_updates = false, in_app_updates = false,
      plugins = false, remote_plugin = false, apps = false, memories = false,
    },
    notice = { hide_full_access_warning = true, model_migrations = keep_model() },
    -- show_tooltips only hides the tip: Codex 0.179 still gets its
    -- announcement from raw.githubusercontent.com at every start, and nothing
    -- turns that off. A sandbox's egress denies it (harmless: 2 s, with no
    -- credentials); an unisolated agent makes it, as the user's own Codex does.
    tui = {
      show_tooltips = false, notifications = false, disable_paste_burst = true,
      terminal_title = { "activity", "thread-name", "project-name" }, -- its status is read from it
    },
    projects = { [inp.workdir] = { trust_level = "trusted" } },
    mcp_servers = servers(inp),
    hooks = { state = trust(inp.hook_exe, hooks_path) },
    model = inp.model ~= "" and inp.model or nil,
  }
end

-- planned_files are those render writes into cfg, which Codex sees as home.
local function planned_files(inp, cfg, home, mode)
  local hooks_path = inp.isolation == "none" and path.join(home, path.from_slash(HOOKS)) or path.slash(home, HOOKS)
  local perm = "asks on request, its own workspace-write sandbox"
  if inp.permissions.mode == "skip" then perm = "no approvals, no sandbox of its own" end
  if inp.permissions.mode == "auto" then perm = "its own workspace-write sandbox, and its automatic review of what goes outside it" end
  local out = {
    { rel = CONFIG, purpose = "merged (Codex writes back into it): " .. perm .. "; updates, analytics, telemetry, its daemon and plugins off; " .. inp.workdir .. " trusted; MCP servers; agentyard's hooks trusted",
      content = toml.encode(config(inp, seen_at(inp, hooks_path))), merge = "keys" },
    { rel = HOOKS, purpose = "agentyard's hooks (" .. #HOOK_EVENTS .. " events)", content = hooks_json(inp.hook_exe), merge = "replace" },
  }
  if inp.instructions ~= "" then
    table.insert(out, { rel = INSTRUCTIONS, purpose = "the spec's instructions (the repo's own AGENTS.md is still read)", content = MARK .. inp.instructions .. "\n", merge = "owned" })
  end
  table.insert(out, { rel = AUTH, merge = "login", purpose = ({
    reuse = "the ChatGPT login Codex sees: the placeholder as access_token, no refresh_token (re-rendered at every start)",
    api_key = "the API key login Codex sees: the placeholder as OPENAI_API_KEY (re-rendered at every start)",
  })[mode] or "Codex's own login, made in its window: kept (agentyard's placeholder login is removed)" })
  for _, f in ipairs(out) do f.path = path.join(cfg, path.from_slash(f.rel)) end
  return out
end

-- launch is Codex's command line: the first prompt is its last argument (an
-- interactive session, never codex exec), and resume --last continues the
-- folder's last session.
local function launch(inp, continues)
  local unisolated = inp.isolation == "none"
  local argv = { unisolated and first(inp.host_binary, "codex") or "codex" }
  if inp.model ~= "" then argv = join(argv, { "--model", inp.model }) end
  -- No approvals and no sandbox of its own: the agent's sandbox, or the user's
  -- choice unisolated, is the boundary.
  if inp.permissions.mode == "skip" then table.insert(argv, "--dangerously-bypass-approvals-and-sandbox") end
  if continues then argv = join(argv, CONTINUE) end
  return {
    argv = join(argv, { "<envelope>" }), continue = CONTINUE,
    -- What a login shell may not change for it: its home stays the agent's.
    keep = unisolated and { HOME, "OPENAI_API_KEY", "OPENAI_BASE_URL" } or nil,
  }
end

local function configure(inp)
  local cfg, unisolated = config_dir(inp.state_dir), inp.isolation == "none"
  -- Where Codex sees its home: /state/codex, or <state>/codex unisolated.
  local home = unisolated and cfg or inp.guest_state .. "/codex"
  local c = { home = { host = cfg, guest = home }, env = { "AGENTYARD_HARNESS=codex" }, credentials = {} }
  if unisolated then
    table.insert(c.env, HOME .. "=" .. home)
    host_auth(inp, c)
  else
    c.home.env = HOME .. "=" .. home
    c.auth_mode, c.auth_note = auth_mode(inp.auth, inp.state_dir)
    c.credentials, c.egress = credentials(inp, c.auth_mode), egress(c.auth_mode)
    if c.auth_mode == "reuse" and host_key(inp.auth) then c.egress = egress("api_key") end
  end
  local allow = inp.permissions.allow
  if inp.permissions.mode == "allow" and allow and #allow > 0 then
    c.warnings = { "permissions: allow: Codex has no allow list agentyard can render, so " .. table.concat(allow, ", ")
      .. " isn't applied and it asks as under default (on-request, in its own workspace-write sandbox)" }
  end
  c.files = planned_files(inp, cfg, home, c.auth_mode)
  c.continues = inp.session == "resume" and has_conversation(inp.state_dir) and (inp.has_conversation or unisolated)
  c.launch = launch(inp, c.continues)
  return c
end

---- Render

-- merge sets src's keys in dst, a table in a table key by key.
local function merge(dst, src)
  for k, v in pairs(src) do
    if is_object(v) and is_object(dst[k]) then merge(dst[k], v) else dst[k] = v end
  end
end

-- merge_config sets agentyard's keys in config.toml and keeps the rest (Codex's
-- own: trust answers, dismissed notices). mcp_servers is replaced: the spec has
-- every server. A file that isn't TOML is replaced too, as Codex wouldn't start
-- with it.
local function merge_config(home, f)
  local ours, e = try(toml.object, f.content)
  if e then error(err.new("planned " .. CONFIG .. " isn't TOML: " .. err.text(e))) end
  local b = try(home.read, CONFIG)
  local cur
  if b then cur = try(toml.object, b) end
  cur = cur or {}
  cur.mcp_servers = nil
  -- An offer of a newer model, answered in its window, stays answered.
  local seen, offers = cur.notice, ours.notice
  seen = is_object(seen) and seen.model_migrations
  offers = is_object(offers) and offers.model_migrations
  if is_object(seen) and is_object(offers) then merge(offers, seen) end
  merge(cur, ours)
  home.write(CONFIG, toml.encode(cur))
end

-- drop_ours removes agentyard's placeholder login, if that's what's there.
local function drop_ours(home)
  local b = try(home.read, AUTH)
  if b and is_ours(b) then home.remove(AUTH) end
end

-- How far ahead the placeholder login's times are: Codex refreshes a login
-- whose last_refresh is 8 days old, or whose token is about to end, and a
-- sandbox can't. The real token's life is the host's business.
local LOGIN_LIFE = 10 * 365 * 24 * 3600

-- id_token is an unsigned JWT with what's no secret of the login: Codex reads
-- it without checking its signature, for the account it shows and sends.
local function id_token(m, now)
  local function some(s) return s ~= "" and s or nil end
  return base64.url(json.encode { alg = "none", typ = "JWT" }) .. "." .. base64.url(json.encode {
    exp = now // 1000 + LOGIN_LIFE, email = some(m.email),
    ["https://api.openai.com/auth"] = { chatgpt_plan_type = some(m.subscription_type), chatgpt_account_id = some(m.account_id), chatgpt_user_id = some(m.user_id) },
  }) .. "." .. base64.url("agentyard")
end

-- write_login writes the login Codex sees. One made in the sandbox is moved
-- aside first.
local function write_login(home, mode, placeholder, m, now)
  local b = try(home.read, AUTH)
  if b and not b:blank() and not is_ours(b) then
    local _, e = try(home.rename, AUTH, BACKUP)
    if e then error(err.wrap(e, "moving the sandbox's own Codex login aside: " .. err.text(e))) end
  end
  if mode == "api_key" then
    home.write_json(AUTH, { auth_mode = "apikey", OPENAI_API_KEY = placeholder, tokens = json.null })
    return
  end
  home.write_json(AUTH, {
    auth_mode = "chatgpt", OPENAI_API_KEY = json.null,
    tokens = { id_token = id_token(m, now), access_token = placeholder, refresh_token = "", account_id = m.account_id },
    last_refresh = time.rfc3339(now, LOGIN_LIFE),
  })
end

-- In a VM it has to be running (the placeholder is read from it), and Codex
-- must not be.
local function render(home, list, inp)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  for _, name in ipairs { CONFIG, HOOKS } do
    if not of[name] then error(err.new("the plan renders no Codex " .. name .. " (harness codex)")) end
  end
  merge_config(home, of[CONFIG])
  home.write(HOOKS, of[HOOKS].content)
  if of[INSTRUCTIONS] then
    home.write(INSTRUCTIONS, of[INSTRUCTIONS].content)
  else
    local b = try(home.read, INSTRUCTIONS)
    if b and b:starts(MARK) then home.remove(INSTRUCTIONS) end
  end
  local mode = inp.auth_mode
  -- In login mode a placeholder login would only fail, and one made in the
  -- window stays. With no credential it's an unisolated Codex that has no login
  -- of the account's to reuse: it asks for its own.
  if mode ~= "reuse" and mode ~= "api_key" or inp.credentials == 0 then return drop_ours(home) end
  local placeholder = must(inp.placeholder())
  if placeholder == "" then return drop_ours(home) end
  local m
  if mode == "reuse" then
    m = must(inp.login())
    if m.kind == "api_key" then mode = "api_key" end -- the host Codex's own key
  end
  write_login(home, mode, placeholder, m, inp.now)
end

---- The host's login
--
-- Codex's own (0.179, codex-rs login/src/auth):
--
--   - its home is $CODEX_HOME, else ~/.codex, on every OS;
--   - config.toml's cli_auth_credentials_store says where auth.json's record
--     is: "file" (the default) is $CODEX_HOME/auth.json; "keyring" the OS
--     store (service "Codex Auth", account "cli|" and the first 16 hex digits
--     of the sha256 of the real home path); "auto" the keyring, then the file;
--     "ephemeral" nowhere agentyard can read;
--   - the record is a ChatGPT sign-in (auth_mode chatgpt: tokens) or an API
--     key (auth_mode apikey: OPENAI_API_KEY), each reused; a personal access
--     token, an agent identity and Bedrock keys aren't;
--   - CODEX_ACCESS_TOKEN in the environment comes before any store, and
--     OPENAI_API_KEY there isn't a login (Codex only offers it at sign-in);
--   - a model_provider (or openai_base_url) other than OpenAI's sends the
--     login elsewhere, which reuse doesn't follow.
--
-- Codex refreshes a login only while it runs (5 minutes before the access
-- token ends, or 8 days after last_refresh), and its refresh tokens are good
-- once, so agentyard never does: the user's own Codex does, and the daemon
-- reads the file again. Only the access token is ever taken.

local KEYRING = "Codex Auth"
local NO = "the host Codex login can't be reused: "
local USE_KEY = ": set auth: { codex: { api_key: <ref> } } with an OpenAI API key, or mode: login"
local OTHER_KINDS = { "personalAccessToken", "agentIdentity", "bedrockApiKey", "bedrockAccessKeys", "headers" }

local function some(s) return s ~= nil and not s:is("") end

-- parse reads an auth.json: the access token, when it ends, and what's no
-- secret in the id_token (email, plan, account and user). The refresh token is
-- never looked at.
local function parse(b)
  local v, e = json.read(b, { auth_mode = "string", OPENAI_API_KEY = "secret", tokens = { id_token = "secret", access_token = "secret", account_id = "string" } })
  if e then return nil, err.new("the host Codex login isn't the expected JSON: " .. err.text(e)) end
  v = v or {}
  local mode, tokens = v.auth_mode or "", v.tokens or {}
  if has(OTHER_KINDS, mode) then
    return nil, err.not_reusable(NO .. "the host Codex is signed in with " .. mode .. ", which agentyard can't swap in for an agent" .. USE_KEY)
  end
  local key, token = some(v.OPENAI_API_KEY), some(tokens.access_token)
  if mode == "apikey" or mode == "" and key and not token then
    if not key then return nil, err.no_login("the host Codex's API key login has no key") end
    return { access_token = v.OPENAI_API_KEY:trim(), kind = "api_key", token_type = "Bearer" }
  end
  if not token then return nil, err.no_login("no ChatGPT access token in the host Codex login") end
  local l = { access_token = tokens.access_token, account_id = plain(tokens.account_id), token_type = "Bearer" }
  local claims, bad = jwt.read(tokens.access_token, { exp = "integer" })
  if not bad and claims and (claims.exp or 0) > 0 then l.expires_at = claims.exp * 1000 end
  if tokens.id_token then
    claims, bad = jwt.read(tokens.id_token, {
      email = "string",
      ["https://api.openai.com/auth"] = { chatgpt_plan_type = "string", chatgpt_account_id = "string", chatgpt_user_id = "string" },
    })
    if not bad and claims then
      local auth = plain(claims["https://api.openai.com/auth"]) or {}
      l.email, l.subscription_type, l.user_id = plain(claims.email), auth.chatgpt_plan_type, auth.chatgpt_user_id
      if first(tokens.account_id) == "" then l.account_id = auth.chatgpt_account_id end
    end
  end
  return l
end

-- settings are what the host Codex's config.toml says about its login, its home
-- and that file. One that Codex can't read either has its defaults.
local function settings(host)
  local home = host.env(HOME)
  if home == "" then home = path.join(host.home, ".codex") end
  local at = path.join(home, CONFIG)
  local b = try(host.read, at)
  local cfg
  if b then
    cfg = toml.read(b, { cli_auth_credentials_store = "string", model_provider = "string", openai_base_url = "string", forced_login_method = "string" })
  end
  cfg = cfg or {}
  return {
    store = cfg.cli_auth_credentials_store or "", provider = cfg.model_provider or "",
    base_url = cfg.openai_base_url or "", forced = cfg.forced_login_method or "",
  }, home, at
end

-- shown is a setting for a message: one that looks like a key isn't.
local function shown(v) return is_sealed(v) and "[hidden]" or v end

-- parse_found reads a record that was found in from: forced_login_method keeps
-- Codex to one kind ("chatgpt" or "api").
local function parse_found(b, forced, from)
  local l, e = parse(b)
  if l and (forced == "chatgpt" and l.kind == "api_key" or forced == "api" and l.kind ~= "api_key") then
    e = err.no_login("the host Codex's login is " .. (l.kind == "api_key" and "API key" or "sign-in") .. ", which forced_login_method = " .. text.quote(forced) .. " refuses")
    l = nil
  end
  l = l or {}
  l.from = from
  return l, e
end

-- keyring_account is Codex's for its home.
local function keyring_account(home)
  return "cli|" .. hash.sha256(path.abs(files.real(home) or home)):sub(1, 16)
end

local function find(host)
  if host.env("CODEX_ACCESS_TOKEN") then
    return nil, err.not_reusable(NO .. "the host Codex uses CODEX_ACCESS_TOKEN (a personal access token or an agent identity), which agentyard can't swap in for an agent" .. USE_KEY)
  end
  local cfg, home = settings(host)
  if cfg.provider ~= "" and cfg.provider ~= "openai" then
    return nil, err.not_reusable(NO .. "the host Codex sends to the model provider " .. text.quote(shown(cfg.provider)) .. " (model_provider in config.toml), and agentyard reuses only Codex's OpenAI logins" .. USE_KEY)
  end
  local base = cfg.base_url
  if base ~= "" and not text.contains(base, API) and not text.contains(base, CHATGPT) then
    local to = shown(base)
    if is_sealed(base) then -- it may have a key in it, but not in its host
      local at = url.parts(base)
      if at and at.scheme ~= "" and at.host ~= "" then to = at.scheme .. "://" .. at.host .. "/" .. to end
    end
    return nil, err.not_reusable(NO .. "the host Codex sends to " .. to .. " (openai_base_url in config.toml), which agentyard can't swap a key for")
  end
  local function from_file()
    local at = path.join(home, AUTH)
    local b = try(host.read, at)
    if not b then return nil, err.nowhere(err.no_login("no " .. at .. " (sign in with codex on this machine once)"), place.file(at)) end
    return parse_found(b, cfg.forced, at)
  end
  local function from_keyring()
    if host.os == "windows" then -- it keeps it encrypted there (secrets/codex_auth.age)
      return nil, err.not_reusable(NO .. "the host Codex keeps its login in its encrypted store on Windows (cli_auth_credentials_store = " .. text.quote(cfg.store) .. '), which agentyard can\'t read: set it to "file", or an api_key')
    end
    local account = keyring_account(home)
    local b, e = try(host.item, { service = KEYRING, account = account, attrs = { "service", KEYRING, "username", account } })
    if e then return nil, e end
    return parse_found(b, cfg.forced, "the " .. store_name(host.os) .. " (" .. KEYRING .. ")")
  end
  if cfg.store == "keyring" then return from_keyring() end
  if cfg.store == "ephemeral" then
    return nil, err.no_login('the host Codex keeps its login in memory only (cli_auth_credentials_store = "ephemeral")')
  end
  if cfg.store ~= "auto" then return from_file() end
  local l, none = from_keyring()
  if not none then return l end
  local l2, e = from_file()
  if e and err.missing(e) then e = err.nowhere(e, err.places(err.join(none, e))) end
  return l2, e
end

-- sign_in is `codex login`: ChatGPT's page in the browser, answering to a port
-- of this machine; a device code where that browser is elsewhere.
local function sign_in(host)
  local s = { args = { "login" }, remote_args = { "login", "--device-auth" }, ["then"] = "Finish in the browser it opens." }
  local cfg, _, at = settings(host)
  if cfg.store == "ephemeral" then
    s.instead = "Codex is set to keep its login in memory only (cli_auth_credentials_store in " .. at .. '), so no agent can reuse one. Set it to "file", then sign in'
  elseif cfg.store == "keyring" and host.os == "windows" then
    s.instead = "Codex is set to keep its login in its own encrypted store (cli_auth_credentials_store in " .. at .. '), which agentyard can\'t read. Set it to "file", then sign in'
  elseif cfg.forced == "api" then
    s.instead = "Codex is set to take only an API key (forced_login_method in " .. at .. "). Give it one with codex login --with-api-key, which reads it from a pipe"
  end
  return s
end

-- refused: Codex asks for its account before anything else, and ends when
-- that's refused: "Error: account/read failed: … unauthorized (401)". The
-- window's lines may be cut anywhere.
local function refused(t)
  t = text.lower(table.concat(text.fields(t)))
  return text.contains(t, "account/readfailed") and (text.contains(t, "unauthorized") or text.contains(t, "(401)"))
end

---- Events
--
-- Codex's hooks (0.179). SessionStart fires at the first prompt, not at launch:
-- until then the window title says the state. PostToolUse doesn't fire for an
-- MCP call that failed or ran out of time. PostModelRequest fires for each
-- attempt, and a turn Codex gives up on has no Stop: its title goes idle. Nor
-- does a Stop follow an Interrupt (Esc).

local HOOK = json.shape {
  hook_event_name = "string", session_id = "string", source = "string", reason = "string", prompt = "string", tool_name = "string",
  thread_id = "string", status = "string", error = "string", -- PostModelRequest's
}

local KINDS = {
  SessionStart = "session_start", UserPromptSubmit = "prompt", PreToolUse = "tool_start", PostToolUse = "tool_end",
  PermissionRequest = "permission", Stop = "turn_end", Interrupt = "interrupted", SessionEnd = "session_end",
}

-- Added to a failed request's error when OpenAI refused the login: Codex says
-- only that it couldn't renew it, or in a sandbox that it can't reach
-- auth.openai.com, which it never may.
local REFUSED = "OpenAI refused the host login this agent reuses, which agentyard never renews itself: use codex on the host (it renews its own sign-in), or codex login there, then restart the agent"

local USER_EXITS = { "exit", "quit", "logout", "prompt_input_exit", "user_exit" }

local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  if event == "" then event = v.hook_event_name or "" end
  if event == "" then return "", raw, nil end
  local ev = { kind = KINDS[event] or "other", name = event, session_id = v.session_id, source = v.source, reason = v.reason, tool = v.tool_name }
  if event == "SessionStart" then
    ev.source = first(v.source, "startup")
  elseif event == "UserPromptSubmit" then
    ev.prompt = v.prompt
  elseif event == "PostModelRequest" then
    local session, thread = first(v.session_id), first(v.thread_id)
    ev.subagent = thread ~= "" and session ~= "" and thread ~= session
    if v.status == "failed" then
      local e = first(v.error, "a model request failed")
      if text.contains(e, "auth.openai.com/oauth/token") or text.contains(e, "access token could not be refreshed") then
        if text.ends(e, ".") then e = e:sub(1, -2) end
        e = e .. ": " .. REFUSED
      end
      ev.kind, ev.error = "request_failed", e
    end
  elseif event == "SessionEnd" then
    ev.user_exit = has(USER_EXITS, v.reason)
  end
  return event, raw, { ev }
end

-- reply is what a hook prints: for SessionStart the broker's brief, and for
-- UserPromptSubmit a changed one, as a developer message; otherwise nothing.
local function reply(event, brief)
  brief = text.trim(brief)
  if brief == "" or event ~= "SessionStart" and event ~= "UserPromptSubmit" then return "" end
  return json.encode { hookSpecificOutput = { hookEventName = event, additionalContext = brief } }
end

---- Status

-- title reads the state from the window title, whose items are activity, thread
-- name and project. A braille spinner first is working, once there's a thread:
-- with the project alone it's Codex starting its MCP servers, or the first
-- instant of a first prompt, whose hooks say working anyway.
local function title(t)
  t = text.trim(t)
  if t == "" then return "", false end
  -- Codex blinks the approval prefix between "[ ! ]" and "[ . ]" (or "[   ]").
  if text.starts(t, "[ ! ]") or text.starts(t, "[ . ]") or text.starts(t, "[   ]") then return "blocked/permission", true end
  if re.match("^[\\x{2800}-\\x{28ff}]", t) then
    if not text.contains(t, " | ") then return "", false end
    return "working", true
  end
  return "idle", true
end

---- Context

-- tool puts a tool's description in Codex's terms: it runs the call in the turn,
-- with a time limit past the longest wait.
local function tool(name, d, schema)
  if name == "a2a_send_task" then
    d = text.replace_span(d, "wait=true (the default)", "\n\n",
      "wait=true (the default): the call waits for the reply, up to its timeout, and returns it as its result. "
      .. "Use it when your next step depends on the reply. If it times out, the reply still comes, typed into your conversation: "
      .. "don't poll and don't send the task again.")
  end
  return d, schema ~= "" and schema or nil
end

-- project_mcp reads the project's own servers, which Codex reads once the
-- project is trusted (agentyard trusts the workdir).
local function project_mcp(b)
  local v, e = toml.read(b or "", { mcp_servers = { ["*"] = { command = "string", args = { "string" }, env = { ["*"] = "string" }, url = "string" } } })
  if e then return nil, e end
  local found, out = v.mcp_servers or {}, {}
  for _, name in ipairs(keys(found)) do
    local s = found[name]
    local srv = { name = name, url = s.url, env = s.env }
    if s.command and s.command ~= "" then srv.command, srv.url = join({ s.command }, s.args), nil end
    out[#out + 1] = srv
  end
  if #out == 0 then return nil end
  return out
end

-- parse_models reads Codex's model catalogue (codex debug models: JSON),
-- refreshed for the user's own login; those it hides aren't offered.
local function parse_models(out)
  local v, e = json.read(out or "", { models = { { slug = "string", display_name = "string", description = "string", visibility = "string" } } })
  if e then return nil, err.wrap(e, "Codex's model catalog isn't JSON: " .. err.text(e)) end
  local ms = {}
  for _, m in each(v and v.models) do
    local id = m.slug or ""
    if id ~= "" and m.visibility ~= "hide" then ms[#ms + 1] = { id = id, label = first(m.display_name, id), detail = m.description } end
  end
  if #ms == 0 then return nil, err.new("Codex listed no models") end
  return ms
end

harness {
  info = {
    short = "Codex", binary = "codex", detail = "OpenAI's coding agent", vendor = "OpenAI",
    rank = 20, version = VERSION, min_version = MIN_VERSION, artifacts = artifacts(), model_hint = "gpt-5.5-codex",
    models = { { id = "", label = "Default", detail = "the Codex CLI's own default for your plan" } },
    list_models = { args = { "debug", "models" }, parse = parse_models },
    newest = function(get) return release_of(get) end, release = release_of,
    check = {
      key = "sk-proj-made-up-for-the-check-0000000000000000000000", model = "gpt-5.5", models = { "gpt-5.5" },
      hosts = { SIGN_IN }, -- renews a refused sign-in
      answer = function(q)
        if not q.signed or not text.ends(q.path, "/wham/accounts/check") then return nil end
        local id = first(q.headers["chatgpt-account-id"], "11111111-2222-3333-4444-555555555555")
        return { body = json.encode {
          accounts = { { id = id, plan_type = "plus", structure = "personal", workspace_backend_origin = "NO_CONSTRAINT", account_routing_override = "NO_CONSTRAINT" } },
          account_ordering = { id }, default_account_id = id,
        } }
      end,
    },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "approval on-request in Codex's own workspace-write sandbox: commands and edits inside the workspace run without asking, and it asks before going outside it (another folder, the network)",
      allow = "as default: Codex has no allow list agentyard can render, so the list isn't applied (the plan warns)",
      auto = "default's sandbox, and Codex's own automatic review answers for you when it wants to go outside it",
      skip = "--dangerously-bypass-approvals-and-sandbox: it asks for nothing, and no sandbox of its own",
    },
    home_vars = { HOME },
    skills = { { id = "agents", who = "Codex", dir = ".agents", signs = { ".codex" } } },
    tokens = { "codex", HOME, ".codex", CHATGPT, API, SIGN_IN, TOKEN_ENV, KEY_ENV, LOGIN_FILE_ENV, TOKEN_FILE, KEY_FILE, "codex-package" },
  },

  install = install_it,
  configure = configure,
  render = render,
  has_conversation = has_conversation,

  auth = {
    key_file = KEY_FILE,
    key_hint = "keychain:openai-key",
    modes = { "reuse", "api_key", "login" },
    swap_hosts = { CHATGPT, API },
    pick = auth_mode,
    host = {
      sign_in = sign_in,
      in_agent = function(isolation)
        if isolation == "none" then return { how = "Sign in on the screen Codex shows in its window." } end
        return { how = "Choose the device code on the screen Codex shows in its window: the browser can't reach into its sandbox." }
      end,
      own = function(state) return login_state(state) == "sandbox" end,
      refused = refused,
      refresh_for = { "reuse" },
      token = TOKEN_FILE,
      file = path.join(".codex", AUTH),
      env_file = LOGIN_FILE_ENV,
      parse = parse,
      find = find,
      margin = 2 * 3600, -- how long before its end a newer token is looked for, and past which one that isn't renewed is stale
      fresh = 3600,
      text = {
        reusing = "reusing the host Codex login",
        renew = "renewed only while Codex runs on the host",
        stale = "it expires soon and nothing has refreshed it: run codex on the host once, or set an api_key for always-on Codex agents",
        stale_if_expired = true,
        no_reuse = "%w; or set auth: { codex: { mode: login } } to sign in inside the agent, or an api_key",
        no_source = "%w: no Codex login source configured",
        file_hint = " (sign in with codex on this machine once)",
        login = "login mode: nothing projected; sign in once in the agent's window (Codex shows its sign-in screen; choose the device code in a sandbox), and the login is kept in its state dir",
        notice = "the host Codex login expires at %s and nothing has refreshed it: run codex on the host once, or set an api_key for always-on Codex agents",
      },
      detail = { harness = "codex" },
    },
  },

  events = {
    waits = { "SessionStart" },
    hooks = HOOK_EVENTS, translate = translate, reply = reply,
    command = hook_command,
  },

  status = {
    title = title,
    ready_by_status = true,
    process = "codex",
    text = {
      waiting_for = "its window title",
      up_by_status = "the harness is up (by its window title: Codex fires SessionStart only with the first prompt)",
      first_run = "codex is up but waiting for you: on this account it's usually its sign-in screen, or a review of a project's own hooks, answered once in its window",
      first_run_hint = "agentyard attach %s and finish it there; the agent is ready as soon as Codex shows its input box",
      resume_hint = "codex resume (a picker of this folder's sessions)",
      asks = "Codex works without asking in its own sandbox, and a second model decides what may go outside it",
      no_login_hint = "sign in with codex on the host once (agentyard reuses that login), or set auth: { codex: { api_key: keychain:<service> } }",
      auth_blocked = "blocked: Codex is at its sign-in screen (no login in its state dir yet)",
      auth_blocked_hint = "agentyard open %s and sign in once with the device code (the login is kept in its state dir); for always-on agents set auth: { codex: { api_key: keychain:<service> } }",
    },
  },

  context = {
    tools = tool,
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own VM. "
      .. "Delegate changes in a peer's project with a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.",
    tool_use_meta = "callId",
    never_keys = { "\x03" }, -- it quits an idle Codex at the first press
    interrupt = "\x1b",
    project_mcp = { { rel = ".codex/config.toml", parse = project_mcp } },
  },

  ui = { login_file = ".codex/auth.json", project_settings = ".codex/config.toml", sandbox_login = true },

  functions = {
    build = build,
    package = function(version, platform) return (build(version, platform) or {}).url end,
  },
}
