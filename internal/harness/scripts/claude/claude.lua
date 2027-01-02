-- Claude Code, for every isolation.
--
-- In a sandbox its config home is <state>/claude, which the sandbox sees at
-- /state/claude through CLAUDE_CONFIG_DIR, so it survives a new instance.
-- Before each start, render writes into it:
--
--   settings.json: agentyard's hooks, permission mode, disableAutoMode when
--     permissions are skipped, and env. Other keys are kept.
--   .claude.json: merged into what's there (session history, tips, ...):
--     onboarding done, the workdir trusted, the MCP servers.
--   CLAUDE.md: the spec's instructions.
--   .credentials.json (auth reuse): the placeholder as the accessToken, the
--     login's non-secret fields, no refresh token.
--
-- With no isolation it's this account's own Claude: agentyard only adds its
-- hooks, its MCP server and the instructions, with --settings, --mcp-config
-- and --append-system-prompt-file.

connector {
  api = 6,
  version = 2,
  kind = "harness",
  name = "claude",
  title = "Claude Code",
  about = "Anthropic's coding agent",
  hosts = { "api.anthropic.com", "claude.ai", "downloads.claude.ai" },
  reads = {
    files = {
      "~/.claude", "~/.claude.json",
      "$CLAUDE_CONFIG_DIR/settings.json", "$CLAUDE_CONFIG_DIR/.config.json", "$CLAUDE_CONFIG_DIR/.claude.json", "$CLAUDE_CONFIG_DIR/.credentials.json",
      "$CLAUDE_JOB_DIR/state.json",
      "/Library/Application Support/ClaudeCode/managed-settings.json", "/etc/claude-code/managed-settings.json",
      [[C:\Program Files\ClaudeCode\managed-settings.json]],
    },
    items = { "Claude Code-credentials", "Claude Code" },
    env = { "CLAUDE_CONFIG_DIR", "CLAUDE_JOB_DIR", "USER" },
    keys = {
      "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_API_KEY", "CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_BASE_URL",
      "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY",
      "ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID", "CLAUDE_CODE_FORCE_WINDOWS_CREDMAN",
    },
  },
}

local VERSION = "2.1.358"
local API_HOST = "api.anthropic.com" -- where Claude sends inference, and its login

-- Where Anthropic's own installer gets the builds and their checksums, by
-- "<version>/", and each platform's build under that.
local releases = "https://downloads.claude.ai/claude-code-releases/"
local builds = {
  ["linux/amd64"] = "linux-x64/claude",
  ["linux/arm64"] = "linux-arm64/claude",
  ["linux/amd64/musl"] = "linux-x64-musl/claude",
  ["linux/arm64/musl"] = "linux-arm64-musl/claude",
  ["darwin/arm64"] = "darwin-arm64/claude",
  ["darwin/amd64"] = "darwin-x64/claude",
  ["windows/amd64"] = "win32-x64/claude.exe",
  ["windows/arm64"] = "win32-arm64/claude.exe",
}

-- The SHA-256 of each build, as the release's manifest.json says.
local pins = {
  ["2.1.358"] = {
    ["linux/amd64"] = "b4867406bbf4053e627d466a46dde08b509962e4f0cd240deefc08ed440617d5",
    ["linux/arm64"] = "8e28298e689f84b8fbe66f09ecf9acade601a50383a2bf4631bb33dd1c21c401",
    ["linux/amd64/musl"] = "ef4c574a90b1cfe128cd39f4a607567fad10312e130db64057e9a60ed3c4c3ac",
    ["linux/arm64/musl"] = "a2230d0f55f27861ab333ed08f6ca78b995e67e7834e4de0f19c07c3f909ae96",
    ["darwin/arm64"] = "82c0947e258f28cc8531d6d37fb367f06f2731c9bc06368a54038250c34b8d89",
    ["darwin/amd64"] = "eecc86ad5372e942031159798bd6a37d2652a57fc750fabde95469ee72310870",
    ["windows/amd64"] = "3aa9da6362ba934b2fd096415918aab8281aa8c9d0fd03341477de9fbfaf5454",
    ["windows/arm64"] = "bc9602da2682680a21fdd6452c4abf99551d1cb2b119401a739c87b6fb370c1e",
  },
}

local function build(version, platform)
  local sum = install.sum(pins, version, platform)
  if sum == "" or not builds[platform] then return nil, false end
  return { url = releases .. version .. "/" .. builds[platform], name = path.last(builds[platform]), sum = sum }, true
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
  local r = { version = version, sums = {} }
  install.check_version(r.version)
  local b = must(get(releases .. r.version .. "/manifest.json"))
  local m, e = json.read(b, { Platforms = { ["*"] = { Checksum = "string" } } })
  if e then error(err.wrap(e, "Claude Code " .. r.version .. "'s manifest: " .. err.text(e))) end
  local of = m and m.Platforms or {}
  for platform, file in pairs(builds) do
    local p = of[path.parent(file)]
    if p and first(p.Checksum) ~= "" then r.sums[platform] = p.Checksum end
  end
  local _, bad = try(install.check, r)
  return r, bad
end

local function newest(get) return release_of(get, text.trim(must(get(releases .. "latest")))) end

-- Every hook event that says something about its state. All of them call the
-- guest relay.
local HOOKS = {
  "SessionStart", "UserPromptSubmit", "UserPromptExpansion", "PreToolUse", "PermissionRequest",
  "PermissionDenied", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "Notification",
  "SubagentStart", "SubagentStop", "Stop", "StopFailure", "Interrupt", "PreCompact", "PostCompact",
  "Elicitation", "ElicitationResult", "TeammateIdle", "SessionEnd",
}

-- It keeps Claude to api.anthropic.com and off the host's personal connectors.
local ENV = {
  "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
  "DISABLE_AUTOUPDATER=1",
  "CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1",
  "ENABLE_CLAUDEAI_MCP_SERVERS=false",
}

local CONFIG_ENV = "CLAUDE_CONFIG_DIR" -- it points Claude at its config home
local KEY, BEARER, OAUTH = "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"
local TOKEN = "AGENTYARD_CLAUDE_TOKEN"
-- It carries an unisolated Claude's API key placeholder, which the
-- apiKeyHelper in agentyard's settings prints. Claude asks in its window before
-- it uses a key in ANTHROPIC_API_KEY (and keeps the answer in the account's own
-- ~/.claude.json, which agentyard never writes); a helper's key it uses as it
-- is, so an agent starts with nobody there.
local HELPER = "AGENTYARD_CLAUDE_API_KEY"

-- What a login shell may not change for Claude: its login stays the one
-- agentyard chose, not a key some startup file exports.
local AUTH_VARS = { KEY, BEARER, "ANTHROPIC_BASE_URL", OAUTH, CONFIG_ENV, HELPER }

local KEY_FILE = ".anthropic-api-key"     -- an agent's API key, in the secrets folder
local TOKEN_FILE = "claude-access-token"  -- the host login's access token, there

-- Rendered files, in CLAUDE_CONFIG_DIR.
local SETTINGS, CLAUDE_JSON, INSTRUCTIONS, CREDENTIALS = "settings.json", ".claude.json", "CLAUDE.md", ".credentials.json"

local KEYCHAIN, CONSOLE = "Claude Code-credentials", "Claude Code" -- its sign-in, and its Console key

-- It marks a CLAUDE.md agentyard wrote, so it's removed again when the spec
-- drops its instructions.
local HEADER = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

---- Install

local function pinned(version) return { pins = "Claude Code", name = "Claude Code", version = version, artifact = later("build") } end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local dir = install.folder(version)
  local via = "Anthropic's build (checked against its published checksum)"
  return {
    layer = {
      title = "Claude Code", version = [[^\d+\.\d+\.\d+$]], bin = { "bin" },
      fill = later("fill"),
      hosts = { "claude.ai", "downloads.claude.ai" },
    },
    host = {
      version = version,
      script = install.sh(pinned(version), dir, '"$d"', "download") .. [[
chmod 755 "$t"
mv -f "$t" "$d/claude"
"$d/claude" --version >/dev/null
]],
      win_script = install.powershell(pinned(version), dir, false) .. [[
New-Item -ItemType Directory -Force -Path $d | Out-Null
$t = Join-Path $d 'claude.download'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $t
if ((Get-FileHash -Algorithm $alg $t).Hash.ToLower() -ne $sha) { Remove-Item $t; throw 'the Claude Code download does not match its checksum' }
Unblock-File $t
$f = Join-Path $d 'claude.exe'
Move-Item -Force $t $f
& $f --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "Claude Code $v doesn't run" }
} ]],
      via = via, win_via = via,
      own = path.join(".local", "bin"),
      ["local"] = dir,
      download = path.join(dir, "*download*"),
      package = later("package", version),
      link = "claude",
      shares = "its login and settings",
      sign_in = "agents use this account's own Claude login: log in once in an agent's window (claude asks), or forward one from the machine you work on",
    },
  }
end

-- fill runs the official installer, as the agent's user would, into a home
-- that's thrown away; the layer keeps the one binary it installs.
local function fill(version)
  return ([[
export HOME=/tmp/claude-home DISABLE_AUTOUPDATER=1
mkdir -p "$HOME" "$L/bin"
curl -fsSL https://claude.ai/install.sh | bash -s -- %s
cp -L "$HOME/.local/bin/claude" "$L/bin/claude"
"$L/bin/claude" --version | grep -F %s]]):format(version, version)
end

---- Conversations

-- has_conversation: Claude with its config in cfg has one for the folder. It
-- names a folder's after its path with every character but letters and digits
-- as "-"; older ones had only "/" replaced.
local function conversation_in(cfg, workdir)
  for _, name in ipairs { re.replace("[^A-Za-z0-9]", workdir, "-"), text.replace(workdir, "/", "-") } do
    if #files.glob(path.join(cfg, "projects", name, "*.jsonl")) > 0 then return true end
  end
  return false
end

-- has_transcript: Claude with its config in cfg keeps session id, of any
-- folder: it names a folder's by the path as it resolved it.
local function has_transcript(cfg, id)
  local dir = path.join(cfg, "projects")
  for _, f in ipairs(files.list(dir)) do
    local at = files.look(path.join(dir, f, id .. ".jsonl"))
    if at and at.kind == "file" then return true end
  end
  return false
end

-- Claude Code can move a conversation to its background (← in its window): a
-- new session, in a process that outlives the window, goes on with it. While
-- that one runs:
--
--   - claude --continue exits ("Your most recent conversation is running in
--     the background"), or, after a /clear there, opens an older one;
--   - claude --resume <id> with any flag exits too;
--   - claude attach <id> takes no flags: the conversation would keep the model
--     and permissions it was started with, and get no first message.
--
-- So a launch ends the background session first and then resumes it by its id,
-- in the window. claude stop keeps the conversation, and works after a reboot
-- too, with nothing left running (all checked with 2.1.358).

local function is_session(s) return re.match("^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$", s) end

-- reopen is how a launch of exe takes up the conversation at c. What c says
-- came from hooks, so only what has the right form goes on a command line.
local function reopen(exe, cfg, c)
  local before
  if re.match("^[0-9a-f]{8}$", c.job) then
    before = { exe, "stop", c.job }
  elseif is_session(c.moved) then
    before = { exe, "stop", c.moved }
  end
  -- Until its first turn there, a moved conversation is only in the session it
  -- came from.
  for _, id in ipairs { c.moved, c.session } do
    if is_session(id) and has_transcript(cfg, id) then return before, { "--resume", id } end
  end
  return before, nil
end

-- detached: a hook's session is one in the background, with its short name,
-- and the session it was moved from. Claude has that last in the job's state
-- until the first turn there; a copy made with /fork never has.
local function detached(getenv)
  local dir = getenv("CLAUDE_JOB_DIR")
  if dir == "" then return "", "", false end
  local b = try(files.read, path.join(dir, "state.json"), 1 << 20)
  local st = b and json.read(b, { movedFromSessionId = "string" }) or {}
  return path.base(dir), plain(st.movedFromSessionId), true
end

-- still_open reads Claude's refusal to continue or resume a session that runs
-- in the background, with all space taken out: a window wraps it anywhere.
local function still_open(window)
  local _, id = re.find([[runninginthebackground\((?:session)?([0-9a-f]{8}(?:(?:-[0-9a-f]{4}){3}-[0-9a-f]{12})?)\)]], table.concat(text.fields(window)))
  if not id then return "" end
  return "its last conversation is still open in Claude's background, so it wasn't started with an empty one. In another tab, claude attach " .. id
    .. " opens it; after claude stop " .. id .. " (which keeps the conversation) the agent continues it when it's started"
end

---- Configure

local MODES = { skip = "bypassPermissions", auto = "auto" }

local function permission_mode(p) return MODES[p.mode] or "default" end

local function hook_command(exe, event) return exe .. " guest hook " .. event end

-- Those of agentyard's tools that don't ask, in every mode: messages to other
-- agents, file reservations (telling others in the folder which files it works
-- on), what only shows the user something, a result or the canvas, or is asked
-- about by agentyard itself where the user wants that, connectors; and trying
-- a plugin, which reaches nothing. With Claude's own default it asked before
-- each one, so an agent given a task sat waiting for a click before it could
-- even reply. The others still ask: agentyard_open_tab runs a command.
local QUIET = {
  "a2a_list_peers", "a2a_send_task", "a2a_get_task", "a2a_check_inbox", "a2a_reply", "a2a_cancel_task",
  "files_reserve", "files_release",
  "result_publish", "result_list", "canvas_read", "canvas_write", "connector_list", "connector_use",
  "plugin_check", "plugin_try",
}

-- settings_of are the settings with agentyard's hooks, and more.
local function settings_of(inp, more)
  local hooks = {}
  for _, ev in ipairs(HOOKS) do
    hooks[ev] = { { hooks = { { type = "command", command = hook_command(inp.hook_exe, ev), timeout = 5 } } } }
  end
  local perms = { defaultMode = permission_mode(inp.permissions) }
  local s = { hooks = hooks, permissions = perms }
  for k, v in pairs(more) do s[k] = v end
  if inp.permissions.mode == "skip" then
    -- Otherwise a "Make auto mode your default?" dialog follows SessionStart,
    -- and its default answer switches to auto.
    perms.disableAutoMode, s.disableAutoMode = "disable", "disable"
    -- And without this the "Bypass Permissions mode" warning, whose default
    -- answer is "No, exit", comes up before SessionStart.
    s.skipDangerousModePermissionPrompt = true
    return s
  end
  perms.allow = {}
  for i, t in ipairs(QUIET) do perms.allow[i] = "mcp__" .. inp.agentyard.name .. "__" .. t end
  if inp.permissions.mode == "allow" then perms.allow = join(perms.allow, inp.permissions.allow) end
  return s
end

-- servers are the agent's MCP servers: agentyard's own and the spec's.
local function servers(inp)
  local ay = inp.agentyard
  local out = { [ay.name] = { type = "stdio", command = ay.command[1], args = from(ay.command, 2) } }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      out[m.name] = { type = "http", url = m.url }
    else
      out[m.name] = { type = "stdio", command = m.command[1], args = from(m.command, 2), env = m.env and next(m.env) and m.env or nil }
    end
  end
  return out
end

-- seed has the keys agentyard owns in .claude.json.
local function seed(inp, workdir)
  return json.file {
    hasCompletedOnboarding = true,
    lastOnboardingVersion = inp.version,
    theme = "dark",
    projects = { [workdir] = { hasTrustDialogAccepted = true } },
    mcpServers = servers(inp),
    bypassPermissionsModeAccepted = inp.permissions.mode == "skip" or nil,
    customApiKeyResponses = inp.auth.mode == "api_key" and { approved = { "<last 20 characters of the placeholder, filled in at create>" } } or nil,
  }
end

-- host_kind is the kind of the login the host's Claude uses, as the daemon last
-- found it ("" when it isn't known: a sign-in).
local function host_kind(auth)
  if not auth.host_meta then return "" end
  local m, ok = auth.host_meta()
  return ok and m.kind or ""
end

-- prefix_of starts a placeholder for a login of kind, shaped like it.
local function prefix_of(kind)
  return ({ api_key = "sk-ant-api03-", bearer = "" })[kind] or "sk-ant-oat01-"
end

local function spec_key(inp, env)
  return {
    env = env, binding = "anthropic", hosts = { API_HOST },
    source = inp.auth.api_key .. " (from mesh.yaml auth)",
    file = path.join(inp.home, "secrets", inp.name .. KEY_FILE),
  }
end

local function host_login(inp, env, source)
  return {
    env = env, binding = "claude", hosts = { API_HOST }, host_login = true, source = source,
    file = path.join(inp.home, "secrets", TOKEN_FILE),
  }
end

-- sandbox_auth is the login of Claude in a sandbox: in a VM smolvm swaps it in;
-- in a dev container or gVisor the daemon's swap proxy does (placeholders
-- shaped like the real thing).
local function sandbox_auth(inp, c)
  local mode, cr = inp.auth.mode, nil
  c.auth_mode = mode
  if mode == "api_key" then
    cr = spec_key(inp, KEY)
  else
    cr = host_login(inp, TOKEN, "the login the host's Claude Code uses (its sign-in's access token, never the refresh token, or its API key or token): re-read from the host before it expires")
  end
  if inp.isolation == "vm" then
    if mode == "login" then
      -- Claude's own login in a VM isn't built: the host login is reused.
      c.auth_mode = "reuse"
      c.auth_note = "auth: login is only for agents without isolation so far, so in a VM the host login is reused (or set an api_key)"
    end
    cr.in_vm = (mode == "api_key" and "a placeholder; smolvm swaps in the key" or "a placeholder (also the accessToken in .credentials.json); smolvm swaps in the token") .. " on requests to " .. API_HOST
  else
    if mode == "api_key" then
      cr.prefix, cr.in_env_file = prefix_of("api_key"), true
    else
      if mode == "login" then
        c.auth_note = "auth: login is only for agents without isolation so far, so in " .. inp.sandbox .. " the host login is reused (or set an api_key)"
      end
      c.auth_mode, cr.prefix = "reuse", prefix_of(host_kind(inp.auth))
    end
    cr.in_vm = "a placeholder (the accessToken in .credentials.json, the apiKeyHelper's key or ANTHROPIC_AUTH_TOKEN in settings.json, or ANTHROPIC_API_KEY); the daemon's swap proxy swaps in the secret on requests to " .. API_HOST
  end
  if inp.auth.forward then
    c.auth_note = "this machine's own Claude login, or when it has none, the one of the machine you work on (forward_login there); never a refresh token"
  end
  c.credentials = { cr }
end

-- host_auth decides how an unisolated Claude signs in. With a login of its own
-- the account's Claude uses it. Otherwise (or when the spec says forward, or
-- names an API key) Claude has a placeholder, and the swap proxy puts the
-- daemon's credential in on its way to Anthropic, so the token can change under
-- a running Claude. auth: login leaves Claude to sign in in its window.
local function host_auth(inp, c)
  local auth, cr = inp.auth, nil
  if auth.mode == "api_key" and auth.api_key ~= "" then
    cr = spec_key(inp, HELPER)
    cr.prefix = prefix_of("api_key")
    c.auth_mode, c.auth_note = "api_key", "the API key mesh.yaml names, swapped in by the daemon's proxy; Claude holds a placeholder (from agentyard's apiKeyHelper, so it never asks to approve a key)"
    c.host_unset = { KEY, BEARER, OAUTH }
  elseif auth.mode == "reuse" and (auth.forward or not auth.own_login) then
    local kind = host_kind(auth)
    cr = host_login(inp, OAUTH, "this machine's reused Claude login (its sign-in's access token, never the refresh token, or its API key or token), or one forwarded by the machine you work on; rewritten before it expires")
    cr.prefix = prefix_of(kind)
    c.auth_mode = "reuse"
    c.auth_note = auth.forward and "a login forwarded by the machine you work on (or this machine's own), swapped in by the daemon's proxy; Claude holds a placeholder"
      or "no Claude login of this account's own: the daemon's (forwarded, when the machine you work on allows it), swapped in by its proxy; Claude holds a placeholder"
    c.host_unset = { KEY, BEARER }
    -- The host's key or token goes in the variable Claude reads it from.
    if kind == "api_key" then
      cr.env, c.host_unset = HELPER, { KEY, BEARER, OAUTH }
      c.auth_note = "the API key the host's Claude Code uses, swapped in by the daemon's proxy; Claude holds a placeholder (from agentyard's apiKeyHelper, so it never asks to approve a key)"
    elseif kind == "bearer" then
      cr.env, c.host_unset = BEARER, { KEY, OAUTH }
      c.auth_note = "the bearer token the host's Claude Code uses, swapped in by the daemon's proxy; Claude holds a placeholder"
    end
  else
    if auth.mode == "login" then
      c.auth_mode, c.auth_note = "login", "Claude's own login: log in once in the agent's window"
    end
    return
  end
  cr.in_vm = "nothing secret: " .. cr.env .. " is a placeholder the daemon's swap proxy replaces on requests to " .. API_HOST
  c.credentials = { cr }
end

-- host_settings is the settings file of an unisolated Claude, with a key helper
-- where its credential is a helper's.
local function host_settings(inp, c, more, purpose, merge)
  -- It keeps Claude from making itself the program that opens claude-cli://
  -- links: there's one per account, it names the program that made it, and
  -- it's for the Claude the user starts themselves.
  more.disableDeepLinkRegistration = "disable"
  if c.credentials[1] and c.credentials[1].env == HELPER then
    more.apiKeyHelper = inp.os == "windows" and "echo %" .. HELPER .. "%" or [[printf '%s' "$]] .. HELPER .. '"'
    purpose = purpose .. ", and an apiKeyHelper printing the key's placeholder"
  end
  return {
    rel = SETTINGS, content = json.file(settings_of(inp, more)), merge = merge,
    purpose = "agentyard hooks (" .. #HOOKS .. " events) and permission mode " .. permission_mode(inp.permissions) .. purpose,
  }
end

-- launch is Claude's command line; the envelope is its last argument.
local function launch(inp, argv, cfg, continues)
  local exe = argv[1]
  if inp.model ~= "" then argv = join(argv, { "--model", inp.model }) end
  argv = join(argv, { "--permission-mode", permission_mode(inp.permissions), continues and "--continue" or nil })
  table.insert(argv, "<envelope>")
  return { argv = argv, continue = { "--continue" }, reopen = later("reopen", exe, cfg) }
end

-- owners_memory are the instructions of the account's owner. Claude reads those
-- of every folder above the project as the project's, and for one below the
-- home folder ~/.claude is such a one.
local function owners_memory(inp)
  local homes, real = { inp.user_home }, files.real(inp.user_home)
  if real and real ~= inp.user_home then homes[2] = real end
  local out = json.list {}
  for _, h in ipairs(homes) do
    if h ~= "" then
      h = path.to_slash(h)
      out = join(out, { h .. "/.claude/CLAUDE.md", h .. "/.claude/rules/**" })
      if inp.project ~= inp.user_home then out = join(out, { h .. "/CLAUDE.md", h .. "/CLAUDE.local.md" }) end
    end
  end
  return out
end

local function put_in(dir, list)
  for _, f in ipairs(list) do f.path = path.join(dir, f.rel) end
  return list
end

-- on_host is the config of this account's own Claude: its login and settings,
-- with agentyard's hooks, MCP server and instructions added by flag.
local function on_host(inp)
  local dir = path.join(inp.state_dir, "host")
  local c = {
    home = { host = dir, guest = dir },
    auth_mode = "host", auth_note = "this account's own Claude login (claude logs in or refreshes it itself)",
    credentials = {},
  }
  host_auth(inp, c)
  c.files = {
    host_settings(inp, c, {}, ", added to your own settings with --settings", "replace"),
    { rel = "mcp.json", purpose = "agentyard's MCP server and the spec's, added to your own with --mcp-config", content = json.file { mcpServers = servers(inp) }, merge = "replace" },
  }
  local argv = { first(inp.host_binary, "claude"), "--settings", path.join(dir, SETTINGS), "--mcp-config", path.join(dir, "mcp.json") }
  if inp.instructions ~= "" then
    table.insert(c.files, { rel = "instructions.md", purpose = "the spec's instructions, appended to the system prompt (the repo's own CLAUDE.md is still read)", content = inp.instructions, merge = "replace" })
    argv = join(argv, { "--append-system-prompt-file", path.join(dir, "instructions.md") })
  end
  put_in(dir, c.files)
  -- Claude keeps this account's conversations in ~/.claude, by folder.
  local cfg = path.join(inp.user_home, ".claude")
  c.continues = inp.session == "resume" and inp.user_home ~= "" and conversation_in(cfg, inp.project)
  c.launch = launch(inp, argv, cfg, c.continues)
  c.launch.keep, c.launch.shared = AUTH_VARS, true
  return c
end

local function own_files(inp, workdir, settings, merge)
  return {
    settings,
    { rel = CLAUDE_JSON, purpose = "merged into the existing file: onboarding done, " .. workdir .. " trusted, MCP servers", content = seed(inp, workdir), merge = merge },
  }
end

-- apart is the config of an unisolated Claude on an account that isn't the
-- user's own: a config dir of the agent's, as in a sandbox. So the account's
-- login, settings, hooks, MCP servers, instructions and history in ~/.claude
-- and ~/.claude.json aren't read, and nothing is left there.
local function apart(inp)
  local dir = path.join(inp.state_dir, "claude")
  local c = {
    home = { host = dir, guest = dir },
    env = join(ENV, { CONFIG_ENV .. "=" .. dir }),
    auth_mode = inp.auth.mode, credentials = {},
  }
  host_auth(inp, c)
  c.files = own_files(inp, inp.project,
    host_settings(inp, c, { claudeMdExcludes = owners_memory(inp) }, ", in the agent's own config folder: this account's ~/.claude isn't used", "top"), "deep")
  if inp.instructions ~= "" then
    table.insert(c.files, { rel = INSTRUCTIONS, purpose = "the spec's instructions (the repo's own CLAUDE.md is still read)", content = HEADER .. inp.instructions, merge = "replace" })
  end
  put_in(dir, c.files)
  c.continues = inp.session == "resume" and conversation_in(dir, inp.project)
  c.launch = launch(inp, { first(inp.host_binary, "claude") }, dir, c.continues)
  c.launch.keep = AUTH_VARS
  return c
end

local function configure(inp)
  if inp.isolation == "none" then return (inp.apart and apart or on_host)(inp) end
  local dir, guest = path.join(inp.state_dir, "claude"), inp.guest_state .. "/claude"
  local c = { home = { host = dir, guest = guest, env = CONFIG_ENV .. "=" .. guest }, env = ENV, egress = { API_HOST } }
  sandbox_auth(inp, c)
  -- env says the same as the sandbox's own, so a harness started some other way
  -- (a shell in the VM) still stays on api.anthropic.com.
  local env = {}
  for _, e in ipairs(ENV) do
    local k, v = text.cut(e, "=")
    env[k] = v
  end
  c.files = own_files(inp, inp.workdir, {
    rel = SETTINGS, content = json.file(settings_of(inp, { env = env })), merge = "keys",
    purpose = "agentyard hooks (" .. #HOOKS .. " events), permission mode " .. permission_mode(inp.permissions),
  }, "keys")
  if inp.auth.mode == "reuse" or inp.auth.mode == "login" then
    table.insert(c.files, { rel = CREDENTIALS, purpose = "subscription login with the placeholder as accessToken and no refresh token (re-rendered at every create)", merge = "login" })
  end
  if inp.instructions ~= "" then
    table.insert(c.files, { rel = INSTRUCTIONS, purpose = "the spec's instructions (the repo's own CLAUDE.md is still read)", content = inp.instructions, merge = "owned" })
  end
  put_in(dir, c.files)
  c.continues = inp.session == "resume" and inp.has_conversation
  c.launch = launch(inp, { "claude" }, dir, c.continues)
  return c
end

---- Render

local function planned(f)
  local v, e = try(json.object, f.content)
  if e then error(err.wrap(e, "planned " .. f.rel .. ": " .. err.text(e))) end
  return v or {}
end

local function object_or_new(v) return is_object(v) and v or {} end

-- merge_settings replaces agentyard's keys in settings.json and keeps the rest
-- (the user may have changed settings in the VM).
local function merge_settings(home, f)
  local ours, cur = planned(f), home.json(SETTINGS)
  for k, v in pairs(ours) do cur[k] = v end
  home.write_json(SETTINGS, cur)
end

-- merge_claude_json merges the seed into .claude.json, keeping Claude's own
-- state (projects' history, tips, caches).
local function merge_claude_json(home, f, placeholder, api_key)
  local ours, cur = planned(f), home.json(CLAUDE_JSON)
  for k, v in pairs(ours) do
    if k == "theme" then
      if cur.theme == nil then cur.theme = v end -- only a default
    elseif k == "projects" then
      local projects = object_or_new(cur.projects)
      for dir, more in pairs(v) do
        projects[dir] = object_or_new(projects[dir])
        for name, x in pairs(more) do projects[dir][name] = x end
      end
      cur.projects = projects
    elseif k == "customApiKeyResponses" then
      -- Claude asks once to approve a custom key, by its last 20 characters:
      -- the placeholder's, new at every create.
      if api_key and placeholder ~= "" then
        local resp = object_or_new(cur[k])
        local approved = is_list(resp.approved) and resp.approved or json.list {}
        local last = placeholder:sub(-20)
        if not has(approved, last) then table.insert(approved, last) end
        resp.approved, cur[k] = approved, resp
      end
    else
      cur[k] = v
    end
  end
  home.write_json(CLAUDE_JSON, cur)
end

local function write_instructions(home, f)
  if f and not f.content:is("") then
    home.write(INSTRUCTIONS, f.content:with_prefix(HEADER))
    return
  end
  local b = home.read(INSTRUCTIONS)
  if b and b:starts(HEADER) then home.remove(INSTRUCTIONS) end -- another isn't ours: leave it
end

-- It ends the apiKeyHelper agentyard writes, so it's told apart from one set in
-- the sandbox.
local HELPER_MARK = " # agentyard: the host's key, swapped in on egress"

local function need(placeholder)
  if placeholder == "" then error(err.new("no credential placeholder to render")) end
end

-- write_key_login puts a reused key or token where Claude reads it, as the
-- host's Claude does: an API key from settings.json's apiKeyHelper (which
-- prints the placeholder; Claude asks nothing, unlike for ANTHROPIC_API_KEY), a
-- bearer token as ANTHROPIC_AUTH_TOKEN in its env. Another kind takes
-- agentyard's helper out again.
local function write_key_login(home, placeholder, kind)
  local cur, changed = home.json(SETTINGS), false
  if kind ~= "api_key" and is_text(cur.apiKeyHelper) and text.ends(cur.apiKeyHelper, HELPER_MARK) then
    cur.apiKeyHelper, changed = nil, true
  end
  if kind == "api_key" then
    need(placeholder)
    cur.apiKeyHelper, changed = "echo " .. text.shell_quote(placeholder) .. HELPER_MARK, true
  elseif kind == "bearer" then
    need(placeholder)
    cur.env, changed = object_or_new(cur.env), true
    cur.env[BEARER] = placeholder
  end
  if changed then home.write_json(SETTINGS, cur) end
end

-- write_credentials writes the login Claude sees: the placeholder as the access
-- token, no refresh token (so Claude never tries to refresh), and expiresAt a
-- year out (the real end is the host's business).
local function write_credentials(home, placeholder, m, now)
  need(placeholder)
  local function some(s) return s ~= "" and s or nil end
  home.write_json(CREDENTIALS, { claudeAiOauth = {
    accessToken = placeholder,
    expiresAt = now + 365 * 24 * 3600 * 1000,
    scopes = m.scopes and #m.scopes > 0 and m.scopes or { "user:inference", "user:profile" },
    subscriptionType = some(m.subscription_type), subscriptionTypeSource = some(m.subscription_type_source), rateLimitTier = some(m.rate_limit_tier),
  } })
end

-- Claude must not be running.
local function render(home, list, inp)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  if not of[SETTINGS] or not of[CLAUDE_JSON] then error(err.new("the plan renders no Claude settings")) end
  -- The placeholder is made per create and stays for the machine's life;
  -- reading it every start also repairs a state dir that was reset or a file
  -- the guest changed.
  local placeholder = ""
  if inp.credentials > 0 then placeholder = must(inp.placeholder()) end
  merge_settings(home, of[SETTINGS])
  merge_claude_json(home, of[CLAUDE_JSON], placeholder, inp.auth_mode == "api_key")
  write_instructions(home, of[INSTRUCTIONS])
  if inp.auth_mode == "reuse" or inp.auth_mode == "login" then -- login in a VM: reuse (the plan says so)
    local meta = must(inp.login())
    write_key_login(home, placeholder, meta.kind)
    if meta.kind ~= "" then
      home.remove(CREDENTIALS) -- a key or a token: no sign-in to show
    else
      write_credentials(home, placeholder, meta, inp.now)
    end
  elseif inp.auth_mode == "api_key" then
    write_key_login(home, "", "")
    -- An API key and a credentials file together: the key wins, so an old login
    -- file would only confuse.
    home.remove(CREDENTIALS)
  end
end

---- The host's login
--
-- Claude Code's own, in its own order (code.claude.com/docs authentication,
-- "Authentication precedence"; storage from its cli.js and 2.1.351's strings):
--
--  1. a cloud provider (CLAUDE_CODE_USE_BEDROCK, _VERTEX, _FOUNDRY): each sends
--     to a host of the user's region or resource, or signs its requests, so it
--     isn't reused in a sandbox (unisolated, Claude uses it itself);
--  2. ANTHROPIC_AUTH_TOKEN: a bearer token;
--  3. ANTHROPIC_API_KEY: an API key;
--  4. apiKeyHelper in its settings: a key the helper prints, run on the host as
--     Claude would;
--  5. CLAUDE_CODE_OAUTH_TOKEN: a long-lived sign-in token (setup-token);
--  6. an Anthropic profile (ANTHROPIC_PROFILE, federation): not reused;
--  7. its /login: a Console API key (the Keychain item "Claude Code", or
--     primaryApiKey in .claude.json), or the claude.ai sign-in (the Keychain
--     item "Claude Code-credentials", or .credentials.json).
--
-- The environment is the user's login shell's, with the env blocks of the
-- user's and the managed settings over it. CLAUDE_CONFIG_DIR moves its files,
-- and ends its Keychain items with "-" and 8 hex digits of the dir's sha256.
-- ANTHROPIC_BASE_URL pointing anywhere but api.anthropic.com is a gateway, not
-- reused.

local ENV_KEYS = { BEARER, KEY, OAUTH }
local CLOUDS = {
  { "CLAUDE_CODE_USE_BEDROCK", "Amazon Bedrock" }, { "CLAUDE_CODE_USE_VERTEX", "Google Vertex AI" }, { "CLAUDE_CODE_USE_FOUNDRY", "Microsoft Foundry" },
}
local MANAGED = {
  darwin = "/Library/Application Support/ClaudeCode/managed-settings.json",
  linux = "/etc/claude-code/managed-settings.json",
  windows = [[C:\Program Files\ClaudeCode\managed-settings.json]],
}

local function config_suffix(dir) return "-" .. hash.sha256(dir):sub(1, 8) end

-- The names in a login's record, and ours for them.
local META = {
  expiresAt = { "expires_at", "integer" }, refreshTokenExpiresAt = { "refresh_token_expires_at", "integer" }, scopes = { "scopes", { "string" } },
  subscriptionType = { "subscription_type", "string" }, subscriptionTypeSource = { "subscription_type_source", "string" }, rateLimitTier = { "rate_limit_tier", "string" },
  auth_method = { "auth_method", "string" }, token_type = { "token_type", "string" }, id_token_email = { "email", "string" },
  account_id = { "account_id", "string" }, user_id = { "user_id", "string" }, agentyard_via = { "via", "string" }, agentyard_api = { "api", "string" },
  agentyard_kind = { "kind", "string" }, agentyard_from = { "from", "string" }, agentyard_env = { "env", "string" }, agentyard_item = { "item", "string" },
  agentyard_fields = { "fields", { ["*"] = "any" } },
}
local META_SHAPE, RECORD = {}, { accessToken = "secret" }
for name, m in pairs(META) do META_SHAPE[name], RECORD[name] = m[2], m[2] end
RECORD = json.shape { claudeAiOauth = RECORD }
META_SHAPE = json.shape(META_SHAPE)

-- meta_of is a record's non-secret fields, in our names.
local function meta_of(v)
  local out = {}
  for name, m in pairs(META) do out[m[1]] = plain(v[name]) end
  return out
end

-- parse reads Claude's {"claudeAiOauth":{...}} record. Its refresh token isn't
-- among what's asked for, so it's never read.
local function parse(b)
  local v, e = json.read(b, RECORD)
  if e then return nil, err.new("the host Claude login isn't JSON: " .. err.text(e)) end
  local o = v and v.claudeAiOauth
  if not o or not o.accessToken or o.accessToken:is("") then
    return nil, err.no_login("no claudeAiOauth access token in the Keychain item")
  end
  local l = meta_of(o)
  l.access_token = o.accessToken
  return l
end

-- parse_dev reads a bare token from a file someone else keeps fresh. Files
-- beside it, which needn't be there, say the rest: <path>.expiresAt (epoch ms)
-- and claude-oauth-meta.json.
local function parse_dev(file)
  local token, e = try(files.read, file)
  if e then return nil, err.no_login(err.text(e)) end
  local l = {}
  local b = try(files.read, path.join(path.dir(file), "claude-oauth-meta.json"))
  if b then
    local m, e = json.read(b, META_SHAPE)
    if e then return nil, err.wrap(e, "claude-oauth-meta.json: " .. err.text(e)) end
    l = meta_of(m or {})
  end
  l.access_token = token:trim()
  b = try(files.read, file .. ".expiresAt")
  if b then
    local ms, e = b:trim():integer()
    if e then return nil, err.wrap(e, file .. ".expiresAt: " .. err.text(e)) end
    l.expires_at = ms
  end
  return l
end

-- read_host is the host's Claude: its config dir, what ends its items' names,
-- and the variables and the key helper its settings name.
local function read_host(host)
  local c = { host = host, dir = path.join(host.home, ".claude"), suffix = "", env = {}, env_at = {} }
  local dir = host.env(CONFIG_ENV)
  if dir ~= "" then c.dir, c.suffix = dir, config_suffix(dir) end
  for _, f in ipairs { path.join(c.dir, SETTINGS), MANAGED[host.os] } do -- the managed ones over the user's
    local b = try(host.read, f)
    if b then
      local s, e = json.read(b, { env = { ["*"] = "secret" }, apiKeyHelper = "secret" })
      if s and not e then
        for k, v in pairs(s.env or {}) do c.env[k], c.env_at[k] = v, f end
        if s.apiKeyHelper and not s.apiKeyHelper:is("") then c.helper, c.helper_at = s.apiKeyHelper, f end
      end
    end
  end
  -- get is a variable as Claude sees it (nil: not set), and where it's set.
  function c.get(k)
    local v = c.env[k]
    if v then return not v:is("") and v or nil, "the env block of " .. c.env_at[k] end
    return host.env(k), env_place(host.os)
  end
  return c
end

local function truthy(v) return v ~= nil and not v:trim():lower():is("", "0", "false", "no", "off") end

-- keychain_item is a Keychain item of Claude's, under the user's account, and
-- what's in it, else under any account (an install whose account was another).
local function keychain_item(c, service)
  local item = { service = service .. c.suffix, account = first(c.host.env("USER"), path.base(c.host.home)) }
  local b, e = try(c.host.item, item)
  if e and err.missing(e) then b, e = try(c.host.item, { service = item.service }) end
  return item, b, e
end

-- console_key is the API key Claude's Console /login saved: in the Keychain on
-- macOS, else (or when that failed) primaryApiKey in its global config.
local function console_key(c)
  local places
  if c.host.os == "darwin" then
    local item, b, e = keychain_item(c, CONSOLE)
    places = err.places(e)
    if b and not b:blank() then
      return { access_token = b:trim(), kind = "api_key", from = "the Console login's key in the macOS Keychain, " .. item.service }
    end
  end
  local global = path.join(c.suffix ~= "" and c.dir or c.host.home, CLAUDE_JSON)
  -- .config.json beside it wins when it exists (older installs).
  for _, f in ipairs { path.join(c.dir, ".config.json"), global } do
    local b = try(c.host.read, f)
    if b then
      local v, e = json.read(b, { primaryApiKey = "secret" })
      if v and not e and v.primaryApiKey and not v.primaryApiKey:is("") then
        return { access_token = v.primaryApiKey, kind = "api_key", from = "the Console login's key, primaryApiKey in " .. f }
      end
      break -- the first that exists is Claude's
    end
  end
  return nil, err.nowhere(err.no_login("no Console API key"), places or {}, place.file(global))
end

-- claude_ai is the claude.ai sign-in: the Keychain item on macOS (then the
-- file, where Claude falls back when the Keychain fails), the file elsewhere;
-- on Windows the Credential Manager when Claude is set to use it.
local function claude_ai(c)
  local errs = {}
  local function read(b, from)
    local l, e = parse(b)
    l = l or {}
    l.from = from
    return l, e
  end
  if c.host.os == "darwin" then
    local item, b, e = keychain_item(c, KEYCHAIN)
    if b then return read(b, "the macOS Keychain (" .. item.service .. ")") end
    table.insert(errs, e)
  end
  if c.host.os == "windows" and truthy(c.host.env("CLAUDE_CODE_FORCE_WINDOWS_CREDMAN")) then
    local target = KEYCHAIN .. c.suffix .. "/claude-code-user"
    local b, e = try(c.host.item, { target = target })
    if b then return read(b, "the Credential Manager (" .. target .. ")") end
    table.insert(errs, e)
  end
  local f = path.join(c.dir, CREDENTIALS)
  local b = try(c.host.read, f)
  if b then return read(b, f) end
  table.insert(errs, err.nowhere(err.no_login("no " .. f .. " (log in with claude once on this machine)"), place.file(f)))
  return nil, err.join(table.unpack(errs))
end

local function find(host)
  local c = read_host(host)
  local function no(why) return nil, err.not_reusable("the host Claude login can't be reused: the host Claude Code " .. why) end
  for _, cloud in ipairs(CLOUDS) do
    local v, at = c.get(cloud[1])
    if truthy(v) then
      return no("uses " .. cloud[2] .. " (" .. cloud[1] .. " in " .. at .. "), which signs its requests or sends them to your own region's host, so agentyard can't swap it in for a sandboxed agent: set auth: { claude: { api_key: <ref> } } with an Anthropic API key, or run the agent with isolation: none, where Claude uses it itself")
    end
  end
  local base, at = c.get("ANTHROPIC_BASE_URL")
  if base and (url.parts(base) or {}).host ~= API_HOST then
    return no("sends to a gateway (ANTHROPIC_BASE_URL in " .. at .. "), and agentyard swaps Claude credentials only for " .. API_HOST .. ": set auth: { claude: { api_key: <ref> } } with an Anthropic API key, or run the agent with isolation: none")
  end
  for _, k in ipairs { { BEARER, "bearer" }, { KEY, "api_key" } } do
    local v, at = c.get(k[1])
    if v then return { access_token = v:trim(), kind = k[2], from = k[1] .. " in " .. at, env = k[1] } end
  end
  if c.helper then
    local out, e = try(host.run, c.helper)
    if e or out:blank() then
      -- Its error says how it ended, never what it printed.
      return nil, err.new("the host Claude Code's apiKeyHelper (in " .. c.helper_at .. ") failed: " .. (e and err.text(e) or "it printed nothing"))
    end
    return { access_token = out:trim(), kind = "api_key", from = "the apiKeyHelper in " .. c.helper_at }
  end
  local token, at = c.get(OAUTH)
  if token then return { access_token = token:trim(), from = OAUTH .. " in " .. at, env = OAUTH, scopes = { "user:inference" } } end
  for _, k in ipairs { "ANTHROPIC_PROFILE", "ANTHROPIC_FEDERATION_RULE_ID" } do
    local v, at = c.get(k)
    if v then
      return no("signs in with an Anthropic profile (" .. k .. " in " .. at .. "), which agentyard doesn't reuse: set auth: { claude: { api_key: <ref> } }, or log in to claude on the host with /login")
    end
  end
  local l, none = console_key(c)
  if not none then return l end
  local l, e = claude_ai(c)
  if e and err.missing(e) then
    -- Its text stays the sign-in's; the places are all of them.
    return l, err.nowhere(e, err.places(err.join(e, none)), place.env(table.unpack(ENV_KEYS)))
  end
  return l, e
end

---- Events

local HOOK = json.shape {
  hook_event_name = "string", agent_id = "string", session_id = "string", source = "string", reason = "string", trigger = "string",
  notification_type = "string", background_tasks = { "raw" }, session_crons = { "raw" }, prompt = "string", tool_name = "string",
  error = "string", last_assistant_message = "string", -- a StopFailure's is the error as Claude shows it
}

local KINDS = {
  SessionStart = "session_start", UserPromptSubmit = "prompt", PreToolUse = "tool_start",
  PostToolUse = "tool_end", PostToolBatch = "tool_end", PostToolUseFailure = "tool_end",
  PermissionDenied = "permission_answered", ElicitationResult = "permission_answered",
  PreInvocation = "busy", PostInvocation = "busy", -- an older guest's, for another harness
  PermissionRequest = "permission", -- same frame as the dialog; also for AskUserQuestion
  Elicitation = "question",
  Stop = "turn_end",
  Interrupt = "interrupted", -- Esc, Ctrl-C, deny and Esc at a dialog fire this, never Stop
  StopFailure = "error", PreCompact = "compact", PostCompact = "compact", SessionEnd = "session_end",
}
-- A backup that arrives 6 s after PermissionRequest.
local LATE = set { "permission_prompt", "elicitation_dialog", "elicitation_url_dialog", "agent_needs_input" }

-- translate: hooks with an agent_id come from subagents. Claude's hooks are the
-- wire's old dialect as they are, so it also reads what an older guest sent in
-- that dialect for another harness.
local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  if event == "" then event = v.hook_event_name or "" end
  if event == "" then return "", raw, nil end
  local ev = {
    kind = KINDS[event] or "other", name = event, subagent = first(v.agent_id) ~= "", session_id = v.session_id,
    source = v.source, reason = v.reason, tool = v.tool_name,
  }
  if event == "UserPromptSubmit" then
    ev.prompt = v.prompt
  elseif event == "PostToolUseFailure" then
    ev.error = v.error
  elseif event == "Notification" then
    if LATE[v.notification_type] then
      ev.kind, ev.late = "permission", true
    elseif v.notification_type == "idle_prompt" then
      ev.kind = "idle" -- 60 s after Stop
    end
  elseif event == "Stop" then
    ev.background = #(v.background_tasks or {}) + #(v.session_crons or {})
  elseif event == "StopFailure" then
    local e, last = v.error or "", v.last_assistant_message or ""
    -- "API Error: 402 ..." says more than "unknown".
    if last == "" then ev.error = e elseif e == "" or e == "unknown" then ev.error = last else ev.error = e .. ": " .. last end
  elseif ev.kind == "compact" then
    ev.manual, ev.done = v.trigger == "manual", event == "PostCompact"
  elseif event == "SessionEnd" then
    -- clear and resume are followed by a SessionStart at once; /exit is
    -- prompt_input_exit.
    ev.continues = v.reason == "clear" or v.reason == "resume"
    ev.user_exit = v.reason == "prompt_input_exit"
  end
  return event, raw, { ev }
end

---- Context

local OWN_ID = "Claude Code's background task id"

-- tool puts a tool's description in Claude Code's terms: it moves a long call
-- to its background, as a task with an id of its own, which models took for
-- agentyard's.
local function tool(name, d, schema)
  if name == "a2a_send_task" then
    d = text.replace_span(d, "However long the peer takes", "\n\n",
      "If the peer takes longer than about 2 minutes, Claude Code moves the call to the background and you're notified with the result when "
      .. "it arrives: carry on with other work or end your turn; don't poll and don't send the task again.")
  end
  d = text.replace(d, "(Esc, the timeout)", "(Esc, stopping the background task, the timeout)")
  d = text.replace(d, "ending an a2a_send_task wait leaves", "ending an a2a_send_task wait, or stopping Claude Code's background task for it, leaves")
  if name == "a2a_get_task" then
    d = text.replace(d, "With no task_id, or", "Claude Code's own background task ids (random letters, like kstrsmzou) are not agentyard ids: for a backgrounded a2a_send_task, "
      .. "just wait for its notification, or call this with no task_id. With no task_id, or")
  end
  return d, schema and schema ~= "" and text.replace(schema, "header of an [a2a …] message.", "header of an [a2a …] message. Never " .. OWN_ID .. ".") or nil
end

harness {
  info = {
    short = "Claude", binary = "claude", detail = "Anthropic's coding agent", vendor = "Anthropic",
    rank = 0, version = VERSION, artifacts = artifacts(),
    -- Its aliases, then pinned model IDs. Any other ID can be typed.
    models = {
      { id = "", label = "Default", detail = "Claude Code's own default for your plan" },
      { id = "opus", label = "Opus", detail = "the most capable Opus model" },
      { id = "sonnet", label = "Sonnet", detail = "fast and capable, for everyday work" },
      { id = "haiku", label = "Haiku", detail = "the fastest, for small tasks" },
      { id = "claude-fable-5-2", label = "Fable 5.2", detail = "pinned model ID" },
      { id = "claude-opus-5-5", label = "Opus 5.5", detail = "pinned model ID" },
      { id = "claude-sonnet-5-5", label = "Sonnet 5.5", detail = "pinned model ID" },
      { id = "claude-haiku-5-5", label = "Haiku 5.5", detail = "pinned model ID" },
    },
    model_hint = "sonnet",
    newest = newest, release = release_of,
    check = {
      key = "sk-ant-api03-made-up-for-the-check-0000000000000000000000000000AA", model = "claude-sonnet-5-5", models = { "claude-sonnet-4-5" },
      hosts = { "platform.claude.com", "console.anthropic.com", "claude.ai" }, -- where a refused sign-in is renewed
      answer = function(q)
        if text.ends(q.path, "/hello") then return { body = [[{"message":"hello"}]] } end -- its look at the network
        if q.signed and text.contains(q.path, "/event_logging/") then return { body = "{}" } end
      end,
      -- The ~/.claude.json of somebody who has used it before and trusts the
      -- project (which it names with / on Windows too).
      seed = function(project)
        local trusted = { hasTrustDialogAccepted = true }
        return { [CLAUDE_JSON] = json.encode {
          hasCompletedOnboarding = true, theme = "dark", numStartups = 3, autoUpdates = false,
          projects = { [project] = trusted, [path.to_slash(project)] = trusted },
        } }
      end,
    },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "Claude Code's default mode: it asks before a shell command or a file edit; reads, agentyard's messages to other agents, results and the canvas don't ask",
      allow = "the default mode, with the allow list as permissions.allow: those run without asking",
      auto = "Claude Code's auto mode: it works without asking, and a second model stops what looks risky (where auto mode isn't available it asks as by default)",
      skip = "bypassPermissions: it asks for nothing",
    },
    home_vars = { CONFIG_ENV, "CLAUDE_CODE_FORCE_WINDOWS_CREDMAN" },
    skills = { { id = "claude", who = "Claude Code", dir = ".claude", dir_var = CONFIG_ENV } },
    add_mcp = "claude mcp add agentyard -- agentyard mcp",
    tokens = { "claude", "claude-code", "claudecode/toolUseId", CONFIG_ENV, KEY, TOKEN, OAUTH, BEARER, "ANTHROPIC_BASE_URL",
      API_HOST, "claude.ai", "downloads.claude.ai", "Claude Code-credentials", "AGENTYARD_CLAUDE_TOKEN_FILE",
      ".claude", ".claude.json", "sk-ant-api03-", "sk-ant-oat01-", KEY_FILE, TOKEN_FILE },
  },

  install = install_it,
  configure = configure,
  render = render,
  -- The transcripts are in CLAUDE_CONFIG_DIR/projects/<workdir with / as ->.
  has_conversation = function(state, workdir)
    return #files.glob(path.join(state, "claude", "projects", text.replace(workdir, "/", "-"), "*.jsonl")) > 0
  end,

  auth = {
    key_file = KEY_FILE,
    modes = { "reuse", "api_key", "login" },
    default = "reuse",
    swap_hosts = { API_HOST },
    key_hint = "keychain:anthropic-key",
    host = {
      -- It opens the browser, or takes the code its page shows.
      sign_in = function()
        return { args = { "auth", "login" }, ["then"] = "Finish in the browser it opens. If none opens, visit the address it shows and paste the code here." }
      end,
      -- With no isolation Claude runs on the account's own login and settings,
      -- so a sign-in in its window is the account's; in a sandbox its login
      -- file is agentyard's, written at every start.
      in_agent = function(isolation)
        if isolation == "none" then
          return { why = "Without isolation, Claude Code uses this account's own login, so a sign-in in its window is for the whole computer" }
        end
        return { why = "A Claude Code sign-in made in a sandbox can't be kept yet" }
      end,
      -- With a config folder of the agent's own it signs in for that agent alone.
      in_apart = function() return { how = "Type /login in its window and follow it." } end,
      -- On macOS Claude keeps a sign-in in the login Keychain, under a name with
      -- a hash of its config folder.
      outside = function(state, os)
        if os ~= "darwin" then return nil end
        local out = {}
        for i, s in ipairs { KEYCHAIN, CONSOLE } do
          out[i] = { "/usr/bin/security", "delete-generic-password", "-s", s .. config_suffix(path.join(state, "claude")) }
        end
        return out
      end,
      refresh_for = { "reuse", "login" },
      token = TOKEN_FILE,
      keychain = { service = KEYCHAIN },
      file = path.join(".claude", CREDENTIALS),
      env_file = "AGENTYARD_CLAUDE_TOKEN_FILE",
      parse = parse,
      parse_dev = parse_dev,
      find = find,
      env_keys = ENV_KEYS,
      backend_keys = { CLOUDS[1][1], CLOUDS[2][1], CLOUDS[3][1] },
      text = {
        reusing = "reusing the host Claude login",
        renew = "renewed whenever you use claude on the host",
        ending = "the host login itself ends at %s: log in to claude on the host again before then",
        stale = "it expires soon and nothing has refreshed it: run claude on the host once",
        no_reuse = "%w",
        no_source = "%w: no Claude login source configured",
        file_hint = " (log in with claude once on this machine)",
        notice = "the host Claude login expires at %s and nothing has refreshed it: run claude on the host once",
        notice_ends = "the host Claude login ends at %s: log in to claude on the host again",
      },
    },
  },

  events = {
    waits = { "SessionStart" },
    hooks = HOOKS,
    translate = translate,
    -- A background session has the window's settings, so its hooks, and a folder
    -- of its own.
    detached = detached,
    reply = function(_, brief) return brief end,
    command = hook_command,
    old_dialect = true, -- an older guest sent every harness's hooks in it
  },

  status = {
    osc_app = "claude-code",
    process = "claude",
    still_open = still_open,
    text = {
      waiting_for = "its SessionStart hook",
      first_run = "claude is up but waiting for you: on this account it's usually Claude's first-run setup or login, answered once in its window",
      first_run_hint = "agentyard attach %s and finish it there; the agent is ready as soon as Claude starts its session",
      resume_hint = "claude --resume",
      asks = "Claude works in its auto mode: it doesn't ask, and a second model stops what looks risky",
      no_login_hint = "log in to claude on the host once (agentyard reuses that login; it never logs in itself)",
    },
  },

  context = {
    tools = tool,
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own VM. "
      .. "Delegate changes in a peer's project with a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N; Claude Code's own background task ids are different and agentyard doesn't know them. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.",
    own_task_id = "Claude's background task id",
    own_prompts = { "<task-notification>" }, -- a background task's end
    tool_use_meta = "claudecode/toolUseId",
    background_notice = true,
    project_mcp = { { rel = ".mcp.json", parse = function(b) return mcp.servers(b or "", "url") end } },
    never_keys = { "\x03" }, -- twice, it quits Claude
    interrupt = "\x1b",
    memory = { home = "claude", rel = "projects/-workspace/memory" },
  },

  ui = { login_file = path.to_slash(path.join(".claude", CREDENTIALS)), project_settings = ".claude/settings.json" },

  functions = {
    build = build,
    fill = fill,
    package = function(version, platform) return (build(version, platform) or {}).url end,
    reopen = reopen,
  },
}
