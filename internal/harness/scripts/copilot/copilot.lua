-- The GitHub Copilot CLI, for every isolation.
--
-- Copilot keeps everything but its package cache in COPILOT_HOME, which
-- agentyard points at <state>/copilot: the agent's state, so it survives a new
-- instance, and on the host never the user's own ~/.copilot. Before Copilot
-- starts, render writes into it:
--
--   settings.json: self-update, the banner, session export to GitHub, memory
--     and Connectors (kept on GitHub, per account) and IDE auto-connect off;
--     the token stored in plain text (a VM has no keyring); the spec's model;
--     in a VM, the account's API endpoint (copilotUrl). Every other key is
--     kept: Copilot writes its own settings here.
--   config.json: the workdir trusted, so it asks nothing about the folder; the
--     rest is Copilot's own state (in login mode its login too).
--   hooks/agentyard.json: agentyard's hooks; other hook files are kept.
--   mcp-config.json: the spec owns mcpServers (agentyard's, with a long
--     timeout that its progress keeps open, and the spec's).
--   copilot-instructions.md: the spec's instructions.
--
-- The brief goes in through the sessionStart hook's additionalContext, and
-- again with a prompt's userPromptSubmitted when the mesh changed.
--
-- Its login is a GitHub token, which Copilot sends to the Copilot API
-- (api.<plan>.githubcopilot.com) and to api.github.com's copilot_internal
-- endpoints. It can do far more than Copilot with it, so the sandbox only ever
-- holds a fake: the token is swapped in on the Copilot API hosts alone, and
-- api.github.com never gets it from the agent. Where the daemon's swap proxy
-- carries the agent's traffic (a dev container, gVisor, none) Copilot is
-- pointed at a GitHub host of its own, whose Copilot paths agentyard passes on
-- to GitHub with the token (serve), and nothing else. So the proxy never opens
-- api.github.com, and the agent's own tools, such as gh, reach it untouched.
-- In a VM api.github.com is closed, and Copilot, which won't sign in without
-- asking it about the account, asks the VM's own loopback instead: the daemon
-- answers the few paths it reads there (serve_guest).

connector {
  api = 6,
  version = 1,
  kind = "harness",
  name = "copilot",
  title = "GitHub Copilot CLI",
  about = "GitHub's coding agent, on your Copilot plan",
  hosts = {
    "api.individual.githubcopilot.com", "api.business.githubcopilot.com", "api.enterprise.githubcopilot.com", "api.githubcopilot.com",
    "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com",
    "api.copilot.agentyard.invalid", -- agentyard's own, which leads nowhere
  },
  reads = {
    files = { "~/.copilot/config.json", "$COPILOT_HOME/config.json" },
    -- The second is how one of its forms in the Credential Manager begins:
    -- https://github.com:<user>.copilot-cli.
    items = { "copilot-cli", "https://github.com" },
    env = { "COPILOT_HOME", "COPILOT_GH_HOST", "GH_HOST", "COPILOT_PROVIDER_BASE_URL" },
    keys = { "COPILOT_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN", "GITHUB_ASKPASS" },
    commands = { "gh auth token --hostname github.com" }, -- Copilot's own last place for a token
  },
}

-- The pinned version, and the oldest that runs: the hooks, settings and status
-- this relies on were checked on it.
local VERSION, MIN_VERSION = "1.0.129", "1.0.129"

-- Each platform's archive, of one file, by v<version>/ in releases.
local releases = "https://github.com/github/copilot-cli/releases/download/v"
local builds = {
  ["linux/amd64"] = "copilot-linux-x64.tar.gz",
  ["linux/arm64"] = "copilot-linux-arm64.tar.gz",
  ["darwin/arm64"] = "copilot-darwin-arm64.tar.gz",
  ["darwin/amd64"] = "copilot-darwin-x64.tar.gz",
  ["windows/amd64"] = "copilot-win32-x64.zip",
  ["windows/arm64"] = "copilot-win32-arm64.zip",
}

-- Their SHA-256, from the release's SHA256SUMS.txt.
local pins = {
  ["1.0.129"] = {
    ["linux/amd64"] = "b505a3226876543e5f24a20fe00916b80ece8d349a78e7ab6d37dcb368bddf87",
    ["linux/arm64"] = "cf54443fc1a324fa72eb1a5a94f22f622252b54bf43af7c9d8e892f155ea6701",
    ["darwin/arm64"] = "27bfe735803d9b3aabfe1d56a56467e25b651314219c57f7c4657742d6cf1397",
    ["darwin/amd64"] = "43244295147a8cd36826374d5869d2b81bbf54feab27632fc54ac0dc0c6dc4db",
    ["windows/amd64"] = "28efe3638a107a8046ac2ca6ee93d05f1e9fa65051748d2fc0b2d62df94b3eae",
    ["windows/arm64"] = "38eafa7874dab54bb5558056cce5fb1c1247f7197f7aeef54d9f633ce874c8a0",
  },
}

local function build(version, platform)
  local sum = install.sum(pins, version, platform)
  if sum == "" or not builds[platform] then return nil, false end
  return { url = releases .. version .. "/" .. builds[platform], name = builds[platform], sum = sum }, true
end

local function artifacts()
  local out = {}
  for v, sums in pairs(pins) do
    out[v] = {}
    for p in pairs(sums) do out[v][p] = build(v, p) or {} end
  end
  return out
end

-- Rendered files, relative to Copilot's home.
local SETTINGS = "settings.json"
local CONFIG = "config.json"
local HOOKS = "hooks/agentyard.json"
local MCP = "mcp-config.json"
local INSTRUCTIONS = "copilot-instructions.md"
-- It marks instructions that agentyard wrote, so they're removed again when the
-- spec has none.
local HEADER = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

-- These get the token: the Copilot API of every GitHub.com plan, and nothing
-- else.
local API_HOSTS = { "api.individual.githubcopilot.com", "api.business.githubcopilot.com", "api.enterprise.githubcopilot.com", "api.githubcopilot.com" }
-- An individual plan's API, which a VM's Copilot uses when nothing names
-- another.
local DEFAULT_ENDPOINT = "https://" .. API_HOSTS[1]
-- It has the copilot_internal endpoints: the account, its plan's endpoints and
-- its managed settings.
local GITHUB_API = "api.github.com"
local GITHUB = "https://" .. GITHUB_API
-- The GitHub host Copilot is told it signs in to, where the swap proxy carries
-- its traffic: a name nothing else uses (.invalid never resolves), so the
-- proxy opens TLS only for Copilot. Copilot then asks api.<that> where it would
-- ask api.github.com. COPILOT_GH_HOST is GitHub Enterprise's setting, which
-- Copilot reads ahead of GH_HOST, and gh never does.
local GH_HOST_ENV, GH_HOST = "COPILOT_GH_HOST", "copilot.agentyard.invalid"
local ANSWER_HOST = "api." .. GH_HOST
-- What Copilot asks where it would ask https://api.github.com; plain http will
-- do. It isn't in Copilot's documentation: the setting that is,
-- COPILOT_GH_HOST, is a host's name, always asked by https, which a VM's
-- loopback can't answer unless the VM trusts a CA of the daemon's. The Go
-- adapter's TestITCopilotSignIn fails on a Copilot that reads it no more.
local API_URL_ENV = "COPILOT_DEBUG_GITHUB_API_URL"
local GUEST_URL = "http://127.0.0.1:47392" -- where a VM's relay listens, for the daemon's answers

-- The copilot_internal paths, all of api.github.com that a Copilot's requests
-- reach with the token through the swap proxy.
local PATHS = { "/copilot_internal", "/copilot" }
-- What Copilot reads there about the account and its policies (1.0.129). A VM's
-- agent reaches these and no others: copilot_internal also has paths that
-- change the account (a sign-up) or answer with a login.
local GUEST_PATHS = {
  "/copilot_internal/user", "/copilot_internal/managed_settings", "/copilot_internal/team_customizations",
  "/copilot_internal/content_exclusion", "/copilot/mcp_registry",
}

-- No self-update (which would also ask api.github.com with the token at every
-- start), no telemetry, the proxy from the environment only, and nothing of a
-- terminal multiplexer's.
local ENV = { "COPILOT_AUTO_UPDATE=false", "COPILOT_TELEMETRY_DISABLED=true", "COPILOT_SYSTEM_PROXY=0", "COPILOT_MULTIPLEXER=none" }
local CONFIG_ENV = "COPILOT_HOME"
-- Where Copilot unpacks its 381 MB package at the first run of a version.
local CACHE_ENV = "COPILOT_CACHE_HOME"

-- Copilot takes its token from this variable ahead of every login it keeps.
local TOKEN_ENV = "COPILOT_GITHUB_TOKEN"
local TOKEN_ENVS = { TOKEN_ENV, "GH_TOKEN", "GITHUB_TOKEN" }
-- In a VM smolvm sets the whole Authorization header, so its own placeholder
-- goes unused in VM_ENV, and Copilot has a fake that's shaped like a token, as
-- it refuses one that isn't.
local VM_ENV, VM_TOKEN = "AGENTYARD_COPILOT_TOKEN", "gho_smphagentyard0placeholder0swapped0on0egress"
-- What the swap proxy's placeholder begins with, for a login and for an API key
-- (a fine-grained token): Copilot checks only that.
local TOKEN_PREFIX, KEY_PREFIX = "gho_", "github_pat_"
local TOKEN_FILE = "copilot-token" -- the host login's token, in the secrets folder
local KEY_FILE = ".copilot-key"    -- an agent's API key, there

-- permissionRequest fires before every check, whether it asks or not, so it
-- says nothing and isn't here; notification is the dialog.
local HOOK_EVENTS = {
  "sessionStart", "userPromptSubmitted", "preToolUse", "preMcpToolCall", "postToolUse", "postToolUseFailure",
  "notification", "subagentStart", "subagentStop", "agentStop", "preCompact", "errorOccurred", "sessionEnd",
}

-- How long a request to agentyard's server may take, in ms. Each progress
-- notification, which the broker sends while a2a_send_task waits, starts it
-- again, and Copilot ends a call at ten times it in any case: so a wait=true
-- call can last as long as the broker lets it, an hour.
local MCP_TIMEOUT = 30 * 60 * 1000

-- Every launch has these: no self-update (beside the variable, which alone
-- leaves a newer version in the cache running), no telemetry, and none of
-- Copilot's built-in MCP servers (GitHub's, with the user's token, which reads
-- their private repositories).
local QUIET = { "--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps" }

local function config_dir(state) return path.join(state, "copilot") end
local function tool_name(tool) return "agentyard-" .. tool end
local function hook_command(exe, event) return exe .. " guest hook --harness copilot " .. event end

---- Install

local function pinned(version) return { pins = "the Copilot CLI", name = "Copilot CLI", version = version, artifact = later("build") } end

-- cache_of is where a version's package is unpacked, beside its program: never
-- the user's own cache.
local function cache_of(version) return path.join(install.folder(version), "cache") end

-- macOS and Linux (sh, $1 the version). Its last step unpacks the package once,
-- into agentyard's cache.
local function host_script(version)
  return install.sh(pinned(version), path.to_slash(install.folder(version)), '"$d/cache"', "download.tar.gz") .. [[
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/copilot"
COPILOT_AUTO_UPDATE=false COPILOT_CACHE_HOME="$d/cache" COPILOT_HOME="$d/.probe" "$d/copilot" --version | grep -F "$1" >/dev/null
rm -rf "$d/.probe"
]]
end

-- Windows: PowerShell, a script block the version is put after.
local function win_script(version)
  return install.powershell(pinned(version), install.folder(version), true) .. [[
New-Item -ItemType Directory -Force -Path (Join-Path $d 'cache') | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm $alg $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the Copilot CLI download does not match its checksum' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
Unblock-File (Join-Path $d 'copilot.exe')
$env:COPILOT_AUTO_UPDATE = 'false'; $env:COPILOT_CACHE_HOME = (Join-Path $d 'cache'); $env:COPILOT_HOME = (Join-Path $d '.probe')
$out = & (Join-Path $d 'copilot.exe') --version
if ($LASTEXITCODE -ne 0 -or "$out" -notmatch [regex]::Escape($v)) { throw "the Copilot CLI $v didn't run" }
Remove-Item -Recurse -Force (Join-Path $d '.probe') -ErrorAction SilentlyContinue
} ]]
end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local dir, via = install.folder(version), "the build from GitHub's releases (checked against its published checksum)"
  return {
    -- The first run of a version unpacks its package into its cache: the
    -- install's own check does, into the layer.
    layer = install.linux {
      title = "GitHub Copilot CLI", binary = "copilot", artifact = later("build"), program = "copilot",
      env = { ENV[1], CACHE_ENV .. "=$L/cache" },
    },
    -- A copilot the user has already (on the PATH) is used instead only when
    -- it's on this version's release line.
    host = {
      version = version,
      script = host_script(version),
      win_script = win_script(version),
      via = via, win_via = via,
      ["local"] = dir,
      link = "copilot",
      same_line = true,
      sign_in = "agents reuse this machine's Copilot login (copilot's /login, or gh auth login, once), or set auth: { copilot: { api_key: keychain:<service> } }",
      download = path.join(dir, "*download*"), -- the scripts download to download*, or <name>.download
      package = later("package", version),
    },
  }
end

---- Auth

-- is_endpoint: a Copilot API endpoint agentyard lets Copilot use, https on one
-- of API_HOSTS, as the swap is for those.
local function is_endpoint(u)
  local host = re.match([[^[hH][tT][tT][pP][sS]://[^/?#]+/?\??#?$]], u) and re.replace([[^[a-zA-Z]+://([^/?#]+).*$]], u, "$1")
  return host ~= false and has(API_HOSTS, host)
end

-- check_endpoint checks auth.copilot.endpoint: a GitHub.com plan's Copilot API.
local function check_endpoint(u)
  if is_endpoint(u) then return nil end
  return err.new(text.quote(u) .. " isn't a Copilot API endpoint agentyard knows; use one of https://" .. table.concat(API_HOSTS, ", https://"))
end

-- own_login: the agent's Copilot home holds a login of its own, made in its
-- window (agentyard never writes one there).
local function own_login(state)
  local f = path.join(config_dir(state), CONFIG)
  local at = files.look(f)
  if not at or at.kind ~= "file" or at.size > 1 << 20 then return false end
  local b = try(files.read, f)
  if not b then return false end
  local v, e = json.read(json.uncommented(b), { authTokens = { ["*"] = "raw" }, loggedInUsers = { "raw" } })
  if e or not v then return false end
  return v.authTokens ~= nil and next(v.authTokens) ~= nil or v.loggedInUsers ~= nil and #v.loggedInUsers > 0
end

-- auth_mode is Copilot's auth mode, with a note when it's a default. A default
-- stays: a state dir with a login made in the window keeps login. Otherwise the
-- host's login is reused when there is one, and the agent signs in itself when
-- there's none.
local function auth_mode(auth, state)
  if not auth.default then return auth.mode, "" end
  if own_login(state) then
    return "login", "default: the agent's own Copilot login (made in its window) is kept"
  end
  if not auth.host_login or auth.host_login() then return "reuse", "" end
  return "login", "default: no host Copilot login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { copilot: { api_key: keychain:<service> } }"
end

-- serve passes a request the agent's Copilot made, with its placeholder, on to
-- GitHub as it is (any method, its headers and body) but with the real token,
-- and GitHub's answer back as it is. The daemon sends it, on the host: the
-- token never reaches the agent, and reaches GitHub only for Copilot's paths
-- (nothing else is brought here), so it can't push, read a repository or change
-- the account. Which endpoints those paths hold is GitHub's business.
local function serve(r, token)
  local scheme = text.lower(r.scheme) == "token" and "token " or "Bearer "
  return { pass = {
    url = GITHUB .. r.path .. (r.query ~= "" and "?" .. r.query or ""),
    headers = { Authorization = token:with_prefix(scheme) },
    failed = "agentyard: GitHub couldn't be reached from the host",
  } }
end

-- serve_guest is serve for reads alone.
local function serve_guest(r, token)
  if r.method ~= "GET" then return { status = 405, text = "agentyard: only GET here" } end
  return serve(r, token)
end

local function answers(host, paths, fn)
  local out = {}
  for i, p in ipairs(paths) do out[i] = { host = host, path = p, serve = fn } end
  return out
end

-- lookup asks GitHub, on the host with the token, for the account's Copilot
-- endpoints and plan: a VM's Copilot can't (api.github.com is closed there), so
-- it's told its API endpoint instead (copilotUrl).
local function lookup(token)
  local r = try(http.get, GITHUB .. "/copilot_internal/user", {
    headers = { Authorization = token:with_prefix("Bearer "), Accept = "application/json" }, most = 1 << 20,
  })
  if not r then return nil, err.new("copilot: GitHub couldn't be reached for the account's endpoints") end
  if r.status ~= 200 then return nil, err.new(("copilot: GitHub answered %d for the account's endpoints"):format(r.status)) end
  local v, e = json.first(r.body, { copilot_plan = "string", endpoints = { api = "string" } })
  if e then return nil, err.new("copilot: the account's endpoints aren't the expected JSON: " .. err.text(e)) end
  v = v or {}
  local api = plain((v.endpoints or {}).api) or ""
  if text.ends(api, "/") then api = api:sub(1, -2) end
  return { subscription_type = plain(v.copilot_plan), api = is_endpoint(api) and api or nil }
end

---- The host's login
--
-- A GitHub token (gho_ from Copilot's own sign-in, ghu_ or github_pat_), which
-- never ends and has no refresh token. The host's Copilot takes it from, in its
-- own order (1.0.63's getPrioritizedAuthMethods; 1.0.129's help and strings):
--
--   1. COPILOT_GITHUB_TOKEN, then GH_TOKEN, then GITHUB_TOKEN; with none,
--      what GITHUB_ASKPASS's program prints;
--   2. the login it keeps: that of the user config.json names (lastLoggedInUser,
--      else loggedInUsers[0]) as {host, login}, with the token in the system's
--      store (service copilot-cli, account "<host>:<login>"), or in config.json
--      in plain text (authTokens, or copilotTokens);
--   3. the GitHub CLI's: gh auth token --hostname github.com.
--
-- A classic token (ghp_) isn't taken. Copilot's home is $COPILOT_HOME, else
-- ~/.copilot, on every OS. A GitHub Enterprise host (COPILOT_GH_HOST, GH_HOST)
-- and the user's own model provider (COPILOT_PROVIDER_BASE_URL) send elsewhere,
-- which reuse doesn't follow.

local SERVICE, GITHUB_URL = "copilot-cli", "https://github.com"
local GH_COMMAND = { "gh", "auth", "token", "--hostname", "github.com" }
local GH_LINE = table.concat(GH_COMMAND, " ")

local function token_login(t)
  t = t:trim()
  if t:begins("ghp_") then
    return nil, err.no_login("the host GitHub token is a classic one (ghp_), which Copilot refuses")
  end
  local kind = t:begins("gho_", "ghu_", "github_pat_")
  if not kind or not t:is_word() or t:size() < #kind + 10 then
    return nil, err.no_login(("the host Copilot login isn't a GitHub token Copilot takes (%d chars)"):format(t:size()))
  end
  return { access_token = t, token_type = "Bearer" }
end

-- from_place is token_login with where the token was.
local function from_place(t, from, env)
  local l, e = token_login(t)
  l = l or {}
  l.from, l.env = from, env
  return l, e
end

-- Tokens by "<host>:<login>", each a text (as Copilot writes it) or {token = …}.
local TOKENS = json.shape {
  authTokens = { ["*"] = "raw" }, copilotTokens = { ["*"] = "raw" },
  lastLoggedInUser = { host = "string", login = "name" },
}

-- tokens_of are a field's, and what's wrong with one.
local function tokens_of(field)
  local out, bad = {}, nil
  for _, k in ipairs(keys(field)) do
    local t, e = json.read(field[k], "secret")
    if e then
      local o, e2 = json.read(field[k], { token = "secret" })
      if e2 then bad = bad or err.new('a token that is neither a string nor {"token": …}') end
      t = o and o.token
    end
    if t and not t:is("") then out[k] = t end
  end
  return out, bad
end

-- parse reads a Copilot login: a bare token (the store's, gh's output), or that
-- of the last github.com user in config.json. It keeps only the token.
local function parse(b)
  b = b:trim()
  if b:is("") then return nil, err.no_login("an empty Copilot login") end
  if not b:begins("{", "/") then return token_login(b) end
  local v, e = json.read(json.uncommented(b), TOKENS)
  v = v or {}
  local auth, bad = tokens_of(v.authTokens)
  local older, bad2 = tokens_of(v.copilotTokens)
  e = bad or bad2 or e
  if e then return nil, err.new("the host Copilot config isn't the expected JSON: " .. err.text(e)) end
  local last = v.lastLoggedInUser
  if last and last.host == GITHUB_URL then
    local k = GITHUB_URL .. ":" .. (plain(last.login) or "")
    local t = auth[k] or older[k]
    if t then return token_login(t) end
  end
  for _, tokens in ipairs { auth, older } do
    for _, k in ipairs(keys(tokens)) do
      if text.starts(k, GITHUB_URL .. ":") then return token_login(tokens[k]) end
    end
  end
  return nil, err.no_login("no github.com token in the host Copilot config (it keeps it in the OS store unless storeTokenPlaintext is on)")
end

-- host_of is the GitHub host an address or a name is for.
local function host_of(v)
  if not text.contains(v, "://") then v = "https://" .. v end
  local u = url.parts(v)
  local host = u and u.host or ""
  if host == "" then return v end
  return text.starts(host, "api.") and host:sub(5) or host
end

-- stored is the login Copilot keeps itself.
local function stored(h)
  local home = h.env(CONFIG_ENV)
  local cfg = home ~= "" and path.join(home, CONFIG) or path.join(h.home, ".copilot", CONFIG)
  local places = { place.file(cfg) }
  local function item(it, from)
    local b, e = try(h.item, it)
    if e then places[#places + 1] = err.places(e) end
    if not b or b:blank() then return false end
    return true, from_place(b, from)
  end
  local b, e = try(h.read, cfg)
  if e then
    if h.os == "darwin" then -- the Keychain's item is found by its service alone
      local there, l, e = item({ service = SERVICE }, "the macOS Keychain (" .. SERVICE .. ")")
      if there then return l, e end
    end
    return nil, err.nowhere(err.no_login("no " .. cfg .. " (sign in with copilot on this machine once)"), table.unpack(places))
  end
  local v, e = json.read(json.uncommented(b:trim()), {
    lastLoggedInUser = { host = "string", login = "name" }, loggedInUsers = { { host = "string", login = "name" } },
  })
  if e then return nil, err.new("the host Copilot config isn't the expected JSON: " .. err.text(e)) end
  v = v or {}
  local u = v.lastLoggedInUser or (v.loggedInUsers or {})[1] or {}
  local login, host = plain(u.login) or "", plain(u.host) or ""
  if login ~= "" then
    if host ~= "" and host_of(host) ~= "github.com" then
      return nil, err.not_reusable("the host Copilot login can't be reused: the host Copilot's login is on " .. host_of(host) .. ", and agentyard swaps Copilot tokens only for github.com's: set auth: { copilot: { api_key: <ref> } }, or mode: login")
    end
    local account = GITHUB_URL .. ":" .. login
    for _, it in ipairs {
      { service = SERVICE, account = account, attrs = { "service", SERVICE, "account", account }, target = SERVICE .. "/" .. account },
      { service = SERVICE, account = account, attrs = { "service", SERVICE, "username", account }, target = account .. "." .. SERVICE },
    } do
      local there, l, e = item(it, "the " .. store_name(h.os) .. " (" .. SERVICE .. ", " .. account .. ")")
      if there then return l, e end
      if h.os == "darwin" then break end -- the Keychain has one form
    end
  end
  local l, e = parse(b)
  if not e then
    l.from = cfg
  elseif err.missing(e) then
    e = err.nowhere(e, table.unpack(places))
  end
  return l, e
end

-- find is the token the host's Copilot would use.
local function find(h)
  local other = "the host Copilot login can't be reused: the host Copilot "
  if h.env("COPILOT_PROVIDER_BASE_URL") ~= "" then
    return nil, err.not_reusable(other .. "uses your own model provider (COPILOT_PROVIDER_BASE_URL), which agentyard can't swap a key for: set auth: { copilot: { api_key: <ref> } } with a GitHub token that has Copilot Requests, or mode: login")
  end
  for _, k in ipairs { GH_HOST_ENV, "GH_HOST" } do
    local v = h.env(k)
    local host = is_sealed(v) and "another host" or host_of(v) -- a long one looks like a key
    if v ~= "" and host ~= "github.com" then
      return nil, err.not_reusable(other .. "signs in to " .. host .. " (" .. k .. "), and agentyard swaps Copilot tokens only for github.com's Copilot API: set auth: { copilot: { api_key: <ref> } }, or mode: login")
    end
  end
  for _, k in ipairs(TOKEN_ENVS) do
    local v = h.env(k)
    if v and not v:blank() then return from_place(v, k .. " in " .. env_place(h.os), k) end
  end
  local askpass = h.env("GITHUB_ASKPASS")
  if askpass then
    local out = try(h.program, askpass)
    if out and not out:blank() then return from_place(out, "GITHUB_ASKPASS's program") end
  end
  local l, e = stored(h)
  if not e or not err.missing(e) then return l, e end
  local out = try(h.run, GH_LINE)
  if not out or out:blank() then
    return nil, err.nowhere(err.join(e, err.no_login("no GitHub CLI login (gh auth token)")), place.env(table.unpack(TOKEN_ENVS)), err.places(e), place.command(GH_LINE))
  end
  return from_place(out, "the GitHub CLI's login (gh auth token)")
end

---- Configure

local SWAPPED = " on requests to " .. table.concat(API_HOSTS, ", ")
local HOST_SOURCE = "the host's Copilot login (its Keychain item, its config.json, or the GitHub CLI's token it falls back to): a GitHub token, "
local LOGIN_HOSTS = join(API_HOSTS, { GITHUB_API, "github.com" })

-- credential is the binding of the token the agent's Copilot uses, nil for one
-- that signs in itself.
local function credential(inp, mode, never)
  if mode == "api_key" then
    return {
      source = inp.auth.api_key .. " (from mesh.yaml auth: a GitHub token with the Copilot Requests permission)",
      file = path.join(inp.home, "secrets", inp.name .. KEY_FILE), binding = "copilot", hosts = API_HOSTS,
    }
  elseif mode == "reuse" then
    return { host_login = true, source = HOST_SOURCE .. never, file = path.join(inp.home, "secrets", TOKEN_FILE), binding = "copilot", hosts = API_HOSTS }
  end
  return nil
end

-- vm_auth: in a VM smolvm sets the whole Authorization header on requests to
-- the Copilot API, from a file agentyard writes, and Copilot holds a fake
-- token. api.github.com stays closed: what Copilot reads there about the
-- account the daemon answers, and it's told its API endpoint (planned_files).
local function vm_auth(inp, c)
  local cr = credential(inp, c.auth_mode, "which never enters the VM")
  if not cr then
    c.egress = LOGIN_HOSTS
    return
  end
  cr.env, cr.header, cr.header_format, cr.answered = VM_ENV, "Authorization", "Bearer %s", true
  cr.in_vm = "nothing secret: " .. TOKEN_ENV .. " is a fake; smolvm sets the Authorization header with the token" .. SWAPPED
    .. "; api.github.com is closed, and the daemon answers what Copilot reads there about the account"
  c.credentials = { cr }
  c.env = join(c.env, { TOKEN_ENV .. "=" .. VM_TOKEN, API_URL_ENV .. "=" .. GUEST_URL })
  c.egress = API_HOSTS
end

-- proxy_credential is the binding where the daemon's swap proxy swaps the token
-- in, and Copilot holds a placeholder.
local function proxy_credential(inp, mode)
  local cr = credential(inp, mode, "never in the sandbox")
  if cr then cr.env, cr.prefix = TOKEN_ENV, mode == "api_key" and KEY_PREFIX or TOKEN_PREFIX end
  return cr
end

-- proxy_auth: a dev container or gVisor. Copilot's own sign-in (login) is
-- GitHub's, as it is.
local function proxy_auth(inp, c)
  local cr = proxy_credential(inp, c.auth_mode)
  if not cr then
    c.egress = LOGIN_HOSTS
    return
  end
  cr.in_env_file = true
  cr.in_vm = "a placeholder (" .. TOKEN_ENV .. "); the daemon's swap proxy swaps in the token" .. SWAPPED
    .. ", and passes GitHub's Copilot paths through to api.github.com with it (Copilot asks " .. ANSWER_HOST .. "; nothing else of GitHub's gets the token)"
  c.credentials = { cr }
  c.egress = join(API_HOSTS, { ANSWER_HOST })
  c.env = join(c.env, { GH_HOST_ENV .. "=" .. GH_HOST })
end

-- host_auth: an unisolated Copilot holds a placeholder too, so it runs with no
-- login of its own in its home. In login mode it signs in in its window.
local function host_auth(inp, c)
  local cr = proxy_credential(inp, c.auth_mode)
  if not cr then
    c.auth_note = "Copilot's own login: sign in once in the agent's window (/login); it's kept in its state dir"
    return
  end
  cr.in_vm = "nothing secret: " .. TOKEN_ENV .. " is a placeholder the daemon's swap proxy replaces" .. SWAPPED
    .. "; the proxy passes GitHub's Copilot paths through to api.github.com with the token (Copilot asks " .. ANSWER_HOST .. ", so api.github.com is never intercepted, and nothing else of GitHub's gets the token)"
  c.credentials = { cr }
  c.env = join(c.env, { GH_HOST_ENV .. "=" .. GH_HOST })
  c.host_unset = { "GH_TOKEN", "GITHUB_TOKEN" }
  c.auth_note = (c.auth_mode == "api_key" and "the API key mesh.yaml names" or "this machine's Copilot login")
    .. ", swapped in by the daemon's proxy; Copilot holds a placeholder"
end

-- PowerShell runs a quoted program only after &.
local function powershell(cmd)
  return (text.starts(cmd, "'") or text.starts(cmd, '"')) and "& " .. cmd or cmd
end

local function hooks_json(exe)
  local hooks = {}
  for _, ev in ipairs(HOOK_EVENTS) do
    local cmd = hook_command(exe, ev)
    hooks[ev] = { { type = "command", bash = cmd, powershell = powershell(cmd), timeoutSec = 10 } }
  end
  return json.file { version = 1, hooks = hooks }
end

local function mcp_json(inp)
  local ay, all = inp.agentyard, { "*" }
  local servers = {
    [ay.name] = {
      type = "local", command = ay.command[1], args = from(ay.command, 2),
      env = { AGENTYARD_HARNESS = "copilot" }, tools = all, timeout = MCP_TIMEOUT,
    },
  }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      servers[m.name] = { type = "http", url = m.url, tools = all }
    else
      servers[m.name] = { type = "local", command = m.command[1], args = from(m.command, 2), tools = all, env = m.env and next(m.env) and m.env or nil }
    end
  end
  return json.file { mcpServers = servers }
end

-- endpoint is a VM's copilotUrl, with what to say of it: its Copilot reaches
-- the Copilot API itself, at the account's own endpoint. That's the one
-- mesh.yaml's auth.copilot.endpoint names, or what the host's lookup of its
-- login says, which takes the default's place at spawn (an API key has none).
local function endpoint(inp, mode)
  local named = inp.auth.endpoint
  if named ~= "" then
    if text.ends(named, "/") then named = named:sub(1, -2) end
    return named, ", copilotUrl " .. named .. " (from mesh.yaml auth)"
  elseif mode == "reuse" then
    return DEFAULT_ENDPOINT, ", copilotUrl (the account's API endpoint, looked up on the host)"
  end
  return DEFAULT_ENDPOINT, ", copilotUrl " .. DEFAULT_ENDPOINT .. " (an individual plan's; name a business or enterprise one with auth: { copilot: { endpoint: … } })"
end

-- planned_files are those render writes into cfg. With no isolation nothing
-- merges them but the host's own writer, which joins "top" files by their
-- top-level keys.
local function planned_files(inp, cfg, mode)
  local unisolated = inp.isolation == "none"
  local merge = unisolated and "top" or "keys"
  -- connectors are the account's own MCP servers, kept on GitHub: like the
  -- built-in ones (QUIET), not an agent's. With a GitHub host of agentyard's
  -- Copilot can't load them either, and says so in every new window.
  local settings = {
    autoUpdate = false, banner = "never", remoteExport = false, memory = false, connectors = false,
    storeTokenPlaintext = true, ide = { autoConnect = false },
    defaultPermissionMode = inp.permissions.mode == "auto" and "assisted" or "manual", -- --yolo goes before it
  }
  local purpose = "merged: self-update, banner, session export, memory, the account's Connectors and IDE auto-connect off, the token in plaintext"
  if inp.model ~= "" then
    settings.model = inp.model
    purpose = purpose .. ", model " .. inp.model
  end
  if inp.isolation == "vm" and mode ~= "login" then
    local u, say = endpoint(inp, mode)
    settings.copilotUrl = u
    purpose = purpose .. say
  end
  local out = {
    { rel = SETTINGS, purpose = purpose, content = json.file(settings), merge = merge },
    { rel = CONFIG, purpose = "merged: " .. inp.workdir .. " trusted (Copilot's own state is kept)", content = json.file { trustedFolders = { inp.workdir } }, merge = merge },
    { rel = HOOKS, purpose = ("agentyard's hooks (%d events); other hook files are kept"):format(#HOOK_EVENTS), content = hooks_json(inp.hook_exe), merge = "replace" },
    { rel = MCP, purpose = "MCP servers: agentyard (a 30-minute timeout its progress keeps open) and the spec's", content = mcp_json(inp), merge = merge },
  }
  if inp.instructions ~= "" then
    table.insert(out, { rel = INSTRUCTIONS, purpose = "the spec's instructions (the repo's own AGENTS.md and .github/copilot-instructions.md are still read)", content = HEADER .. inp.instructions, merge = "owned" })
  elseif unisolated then
    -- Written as planned, nothing removes an old one: an empty one.
    table.insert(out, { rel = INSTRUCTIONS, purpose = "no instructions in the spec", merge = "owned" })
  end
  for _, f in ipairs(out) do f.path = path.join(cfg, path.from_slash(f.rel)) end
  return out
end

-- has_conversation: each has a log of events under session-state.
local function has_conversation(state)
  return #files.glob(path.join(config_dir(state), "session-state", "*", "events.jsonl")) > 0
end

-- launch is Copilot's command line: the model, the permission mode
-- (agentyard's own MCP tools are always allowed), and the envelope with -i, so
-- it's the first turn of an interactive session.
local function launch(inp, continues)
  local unisolated = inp.isolation == "none"
  local argv = join({ unisolated and first(inp.host_binary, "copilot") or "copilot" }, QUIET)
  if inp.model ~= "" then argv = join(argv, { "--model", inp.model }) end
  if inp.permissions.mode == "skip" then
    table.insert(argv, "--yolo")
  else
    argv = join(argv, { "--allow-tool", inp.agentyard.name })
    if inp.permissions.mode == "allow" then
      for _, r in each(inp.permissions.allow) do argv = join(argv, { "--allow-tool", r }) end
    end
  end
  if continues then table.insert(argv, "--continue") end
  return {
    argv = join(argv, { "-i", "<envelope>" }), continue = { "--continue" }, prompt_flag = "-i",
    -- What a login shell may not change for it: its token stays the one
    -- agentyard chose, and its home and its version.
    keep = unisolated and join(TOKEN_ENVS, { CONFIG_ENV, "COPILOT_AUTO_UPDATE", GH_HOST_ENV }) or nil,
  }
end

local function configure(inp)
  local cfg, unisolated = config_dir(inp.state_dir), inp.isolation == "none"
  local home = unisolated and cfg or inp.guest_state .. "/copilot" -- /state/copilot in a sandbox
  local c = { home = { host = cfg, guest = home }, env = join({ "AGENTYARD_HARNESS=copilot" }, ENV), credentials = {} }
  if unisolated then
    table.insert(c.env, CONFIG_ENV .. "=" .. cfg)
    local tools = first(inp.tools_home, inp.user_home)
    if tools ~= "" then -- where setup unpacked its package: the user's own cache stays theirs
      table.insert(c.env, CACHE_ENV .. "=" .. path.join(tools, cache_of(install.in_use(VERSION))))
    end
  else
    c.home.env = CONFIG_ENV .. "=" .. home
  end
  c.auth_mode = first(inp.auth.mode, "reuse")
  if c.auth_mode == "api_key" and inp.auth.api_key == "" then c.auth_mode = "reuse" end
  local auth = ({ vm = vm_auth, none = host_auth })[inp.isolation] or proxy_auth
  auth(inp, c)
  c.files = planned_files(inp, cfg, c.auth_mode)
  c.continues = inp.session == "resume" and has_conversation(inp.state_dir) and (inp.has_conversation or unisolated)
  c.launch = launch(inp, c.continues)
  return c
end

---- Render

-- planned is a planned file's object.
local function planned(f)
  local v, e = try(json.object, f.content)
  if v == nil then error(err.new("planned " .. f.rel .. " isn't a JSON object: " .. (e and err.text(e) or "<nil>"))) end
  return v
end

-- current is the object in a file of the home, which Copilot begins with a //
-- comment, or {}.
local function current(home, rel)
  local b = try(home.read, rel)
  return b and json.first(json.uncommented(b)) or {}
end

-- merge_settings sets agentyard's keys in settings.json and keeps the rest. ide
-- is merged a key deep; copilotUrl and model are agentyard's to set or remove.
local function merge_settings(home, f, inp)
  local ours, cur = planned(f), current(home, SETTINGS)
  for k, v in pairs(ours) do
    if k == "ide" then
      local ide = is_object(cur.ide) and cur.ide or {}
      for name, x in pairs(v) do ide[name] = x end
      cur.ide = ide
    else
      cur[k] = v
    end
  end
  cur.model = ours.model -- with none in the spec, Copilot's own default
  cur.copilotUrl = ours.copilotUrl
  -- What the host's lookup of the login says takes the default's place; one
  -- that mesh.yaml names stays.
  if inp.auth_mode == "reuse" and inp.login and ours.copilotUrl == DEFAULT_ENDPOINT then
    local m, e = inp.login()
    if not e and is_endpoint(m.api) then cur.copilotUrl = m.api end
  end
  home.write_json(SETTINGS, cur)
end

-- merge_config trusts the workdir in config.json beside the folders there, and
-- keeps the rest: Copilot's own state, and in login mode its login.
local function merge_config(home, f)
  local ours, cur = planned(f), current(home, CONFIG)
  local trusted = is_list(cur.trustedFolders) and cur.trustedFolders or nil
  for _, w in ipairs(is_list(ours.trustedFolders) and ours.trustedFolders or {}) do
    trusted = trusted or json.list {}
    if not has(trusted, w) then table.insert(trusted, w) end
  end
  cur.trustedFolders = null_or(trusted)
  home.write_json(CONFIG, cur)
end

-- merge_mcp writes the spec's mcpServers, keeping any other top-level keys.
local function merge_mcp(home, f)
  local ours, cur = planned(f), current(home, MCP)
  cur.mcpServers = null_or(ours.mcpServers)
  home.write_json(MCP, cur)
end

-- In a sandbox; Copilot must not be running.
local function render(home, list, inp)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  for _, name in ipairs { SETTINGS, CONFIG, HOOKS, MCP } do
    if not of[name] then error(err.new("the plan renders no Copilot " .. name .. " (harness copilot)")) end
  end
  home.folder("hooks")
  merge_settings(home, of[SETTINGS], inp)
  merge_config(home, of[CONFIG])
  home.write(HOOKS, of[HOOKS].content)
  merge_mcp(home, of[MCP])
  local f = of[INSTRUCTIONS]
  if f and not f.content:is("") then
    home.write(INSTRUCTIONS, f.content)
    return
  end
  -- No instructions in the spec: ours go, the user's own stay.
  local b = try(home.read, INSTRUCTIONS)
  if b and b:starts(HEADER) then home.remove(INSTRUCTIONS) end
end

---- Events
--
-- Copilot's hooks get camelCase JSON and print JSON:
--
--   sessionStart                   → session_start (at the first prompt, not at launch)
--   userPromptSubmitted            → prompt (it says the prompt arrived)
--   preToolUse                     → tool_start
--   preMcpToolCall                 → busy (approved: running again)
--   postToolUse                    → tool_end
--   postToolUseFailure             → tool_end with its error
--   notification permission_prompt → permission (a dialog is up)
--   notification, other            → question or idle by its type
--   agentStop                      → turn_end (interrupted or error by its stopReason)
--   preCompact                     → compact
--   sessionEnd                     → session_end
--   subagentStart/Stop, errorOccurred → other (errorOccurred is also for
--       errors that Copilot tries again after, such as a policy refresh)
--
-- Esc twice fires no hook: the status on the terminal says idle.

local HOOK = json.shape {
  sessionId = "string", source = "string", prompt = "string", toolName = "string", error = "raw", notification_type = "string",
  stopReason = "string", reason = "string", trigger = "string", agentId = "string",
  hook_event_name = "string", -- Claude's name, which Copilot uses on some events
}

local KINDS = {
  sessionStart = "session_start", userPromptSubmitted = "prompt", preToolUse = "tool_start", preMcpToolCall = "busy",
  postToolUse = "tool_end", postToolUseFailure = "tool_end", preCompact = "compact", sessionEnd = "session_end",
}

-- error_text is an error field as text: a text, or an object's message.
local function error_text(raw)
  if not raw or raw == "" or raw == "null" then return "" end
  local s, e = json.read(raw, "string")
  if not e then
    if text.starts(s, "{") then -- the service's answer as it came
      local _, bad = json.read(s, "raw")
      if not bad then return error_text(s) end
    end
    return s
  end
  local o, e = json.read(raw, { message = "raw" })
  local m = not e and o and error_text(o.message) or ""
  return m ~= "" and m or raw
end

local function any_in(s, ...)
  for _, w in ipairs { ... } do if text.contains(s, w) then return true end end
  return false
end

local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  if event == "" then event = v.hook_event_name or "" end
  if event == "" then return "", raw, nil end
  local ev = { kind = KINDS[event] or "other", name = event, session_id = v.sessionId, tool = v.toolName, subagent = (v.agentId or "") ~= "" }
  if event == "sessionStart" then
    ev.source = v.source == "resume" and "resume" or "startup"
  elseif event == "userPromptSubmitted" then
    ev.prompt = v.prompt
  elseif event == "postToolUseFailure" then
    ev.error = first(error_text(v.error), "the tool failed")
  elseif event == "notification" then
    local t = v.notification_type or ""
    if t == "permission_prompt" then
      ev.kind = "permission"
    elseif t == "idle_prompt" then
      ev.kind = "idle"
    elseif any_in(t, "elicitation", "question", "ask") then
      ev.kind = "question"
    end
  elseif event == "agentStop" then
    local why = text.lower(v.stopReason or "")
    if any_in(why, "cancel", "abort", "interrupt") then
      ev.kind = "interrupted"
    elseif any_in(why, "error") then
      ev.kind, ev.error = "error", error_text(v.error)
    else
      ev.kind = "turn_end"
    end
  elseif event == "preCompact" then
    ev.manual = v.trigger == "manual"
  elseif event == "sessionEnd" then
    ev.reason, ev.user_exit = v.reason, v.reason == "user_exit"
  elseif event == "subagentStart" or event == "subagentStop" then
    ev.subagent = true
  elseif event == "errorOccurred" then
    ev.error = error_text(v.error)
  end
  return event, raw, { ev }
end

-- reply is what a hook prints: for sessionStart (and a prompt's
-- userPromptSubmitted when the mesh changed) the broker's brief and the spec's
-- instructions, which Copilot adds to the conversation; otherwise nothing.
local function reply(event, brief, instructions)
  if event ~= "sessionStart" and event ~= "userPromptSubmitted" then return "" end
  local parts = {}
  for _, m in ipairs { brief, instructions } do
    m = text.trim(m)
    if m ~= "" then table.insert(parts, m) end
  end
  if #parts == 0 then return "" end
  return json.encode { additionalContext = table.concat(parts, "\n\n") }
end

---- Context

-- tool_names is a text with agentyard's tools named as Copilot shows them.
local function tool_names(t)
  return re.replace([[\b(a2a_(?:list_peers|send_task|get_task|check_inbox|reply|cancel_task)|agentyard_[a-z_]+|canvas_(?:read|write)|result_(?:publish|list))\b]], t, tool_name("$1"))
end

-- tool puts a tool's description in Copilot's terms: it keeps a call open while
-- agentyard reports progress, and Esc twice ends one.
local function tool(_, d, schema)
  d = text.replace_span(d, "However long the peer takes", "\n\n",
    "The call stays open until the reply comes or its timeout passes (Copilot keeps it open while agentyard reports progress): don't poll and don't send the task again.")
  d = text.replace(d, "(Esc, the timeout)", "(Esc Esc, the timeout)")
  return tool_names(d), tool_names(schema or "")
end

local function parse_mcp(b) return mcp.servers(b or "", "url") end

---- The check

-- check_quota and check_model are an account's quota and a model of the
-- catalog, as GitHub writes them.
local function check_quota(id, unlimited, n)
  return {
    entitlement = n, overage_count = 0, overage_permitted = false, percent_remaining = 100,
    quota_id = id, quota_remaining = n, remaining = n, unlimited = unlimited,
  }
end

local function check_model(id, default)
  return {
    id = id, name = id, object = "model", vendor = "Anthropic", version = id, model_picker_enabled = true, is_chat_default = default,
    policy = { state = "enabled", terms = "" }, supported_endpoints = { "/chat/completions" },
    capabilities = {
      family = id, type = "chat", object = "model_capabilities", tokenizer = "o200k_base",
      limits = { max_context_window_tokens = 128000, max_output_tokens = 16000, max_prompt_tokens = 100000 },
      supports = { streaming = true, tool_calls = true, parallel_tool_calls = true },
    },
    billing = { is_premium = false, multiplier = 0 },
  }
end

-- check_answer is what GitHub and the Copilot API say to agentyard's own check,
-- of an account with an individual plan.
local function check_answer(q)
  local function say(status, v)
    -- Copilot takes a 404 without this header for a firewall's.
    return { status = status, body = json.encode(v), headers = { ["X-GitHub-Request-Id"] = "MOCK:1" } }
  end
  if not q.signed then return say(401, { message = "Bad credentials" }) end
  if q.host == GITHUB_API then
    if q.path == "/copilot_internal/user" then
      return say(200, {
        login = "fakeuser", id = 12345, chat_enabled = true, copilot_plan = "individual", access_type_sku = "monthly_subscriber",
        assigned_date = "2026-01-01T00:00:00Z", can_signup_for_limited = false, organization_login_list = json.list {}, organization_list = json.list {}, is_mcp_enabled = true,
        endpoints = {
          api = "https://api.individual.githubcopilot.com", telemetry = "https://telemetry.individual.githubcopilot.com",
          proxy = "https://proxy.individual.githubcopilot.com",
        },
        quota_reset_date = "2027-01-01",
        quota_snapshots = {
          chat = check_quota("chat", true, 0), completions = check_quota("completions", true, 0),
          premium_interactions = check_quota("premium_interactions", false, 300),
        },
      })
    end
    if q.path == "/user" then return say(200, { login = "fakeuser", id = 12345 }) end
    return say(404, { message = "Not Found" })
  end
  local models = { object = "list", data = { check_model("claude-haiku-4.5", false), check_model("claude-sonnet-4.6", true) } }
  if q.path == "/models" then return say(200, models) end
  if q.path == "/meta" then return say(200, { models = models }) end
  if text.ends(q.path, "/enabled") then return say(200, { enabled = false }) end
end

harness {
  info = {
    short = "Copilot", binary = "copilot", detail = "GitHub's coding agent, on your Copilot plan", vendor = "GitHub",
    rank = 30, version = VERSION, min_version = MIN_VERSION, artifacts = artifacts(), prompt_flag = "-i", model_hint = "claude-sonnet-4.6",
    newest = function(get) return install.github(get, "github/copilot-cli", "v", builds) end,
    release = function(get, version) return install.github(get, "github/copilot-cli", "v", builds, version) end,
    check = {
      key = "github_pat_madeUpForTheCheck0000000000000000", model = "claude-haiku-4.5",
      hosts = { GITHUB_API, ".githubcopilot.com" }, answer = check_answer,
    },
    models = { { id = "", label = "Default", detail = "Copilot's own default for your plan" } },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "Copilot CLI's own: it asks before a shell command or a file write, and agentyard's MCP tools are allowed (--allow-tool)",
      allow = "the default, with each allow-list entry as --allow-tool (Copilot's rule syntax, such as shell(git:*))",
      auto = "Copilot's assisted permissions: a second model approves what it judges safe, and Copilot asks about the rest (a conversation that began in another mode keeps it: /permissions in its window changes it)",
      skip = "--yolo: it asks for nothing",
    },
    home_vars = { CONFIG_ENV, CACHE_ENV },
    skills = { { id = "agents", who = "GitHub Copilot", dir = ".agents", signs = { ".copilot" } } },
    tokens = { "copilot", ".copilot", "copilot-cli", CONFIG_ENV, CACHE_ENV, TOKEN_ENV, VM_ENV, "COPILOT_AUTO_UPDATE", "COPILOT_TELEMETRY_DISABLED",
      "COPILOT_SYSTEM_PROXY", "COPILOT_MULTIPLEXER", "COPILOT_API_URL", "COPILOT_PROVIDER_BASE_URL", "AGENTYARD_COPILOT_LOGIN_FILE", API_HOSTS[1], API_HOSTS[2], API_HOSTS[3], API_HOSTS[4],
      "githubcopilot.com", "copilot_internal", TOKEN_FILE, KEY_FILE, VM_TOKEN, "copilotUrl", GH_HOST_ENV, GH_HOST, API_URL_ENV },
  },

  install = install_it,
  configure = configure,
  render = render,
  has_conversation = has_conversation,

  auth = {
    key_file = KEY_FILE, key_hint = "keychain:copilot-token",
    modes = { "reuse", "api_key", "login" },
    swap_hosts = join(API_HOSTS, { ANSWER_HOST }),
    pick = auth_mode,
    answers = answers(ANSWER_HOST, PATHS, serve),
    guest_answers = answers(GITHUB_API, GUEST_PATHS, serve_guest),
    endpoint = check_endpoint,
    host = {
      -- copilot login makes its own login, which it (and find) takes before the
      -- GitHub CLI's. A variable that names a token comes before both, so with
      -- one there's nothing to sign in to.
      sign_in = function()
        return { args = { "login" }, remote_args = { "login", "--device-code" }, ["then"] = "Finish in the browser. If it shows a code, enter it on the page it names." }
      end,
      in_agent = function(isolation, os)
        local how = "Type /login in its window, then enter the code it shows at github.com/login/device."
        if isolation == "none" and os ~= "linux" then
          how = how .. " Without isolation, Copilot keeps the token itself in the " .. store_name(os) .. "."
        end
        return { how = how }
      end,
      own = own_login,
      token = TOKEN_FILE,
      keychain = { service = SERVICE },
      file = ".copilot/config.json",
      env_file = "AGENTYARD_COPILOT_LOGIN_FILE",
      command = GH_COMMAND,
      parse = parse,
      find = find,
      env_keys = TOKEN_ENVS,
      lookup = lookup,
      fresh = 60, -- it never ends: any login there counts as fresh
      text = {
        reusing = "reusing the host Copilot login",
        renew = "a GitHub token that doesn't expire (until it's revoked)",
        no_reuse = "%w; or set auth: { copilot: { mode: login } } to sign in inside the agent, or an api_key (a GitHub token with Copilot Requests)",
        no_source = "%w: no Copilot login source configured",
        keychain_hint = " (sign in with copilot on the host, or gh auth login)",
        file_hint = " (sign in with copilot on the host, or gh auth login)",
        login = "login mode: nothing projected; sign in once in the agent's window (/login, the device flow), and the login is kept in its state dir",
        notice = "the host Copilot login was not found at %s",
      },
      detail = { harness = "copilot" },
    },
  },

  events = {
    waits = { "sessionStart" },
    hooks = HOOK_EVENTS, translate = translate, reply = reply,
    command = hook_command,
  },

  status = {
    osc_app = "copilot",
    ready_by_status = true,
    queues_for = 20,     -- for the account's managed policy; 1.0.129 gives up on GitHub after 12 s
    blocks_alone = true, -- its offer of another model after a 429 fires no event; its status says blocked
    process = "copilot",
    text = {
      waiting_for = "its first status",
      up_by_status = "the harness is up (by its own status: Copilot fires sessionStart only with the first prompt)",
      first_run = "Copilot is up but waiting for you: on this account it's usually its sign-in (/login) or a folder-trust question, answered once in its window",
      first_run_hint = "agentyard attach %s and finish it there; the agent is ready as soon as Copilot shows its prompt",
      resume_hint = "copilot --resume, which lists the sessions in the agent's Copilot home",
      asks = "Copilot works with its assisted permissions: a second model approves what it judges safe, and it asks you about the rest",
      no_login_hint = "sign in with copilot (or gh auth login) on the host once: agentyard reuses that login; or set auth: { copilot: { api_key: keychain:<service> } }",
      auth_blocked = "blocked: Copilot asks to sign in (no login in its state dir yet)",
      auth_blocked_hint = "agentyard open %s and sign in once with /login (the login is kept in its state dir)",
    },
  },

  context = {
    brief = tool_names,
    tool_name = tool_name,
    tools = tool,
    -- Copilot shows these only when it's told to; the brief says the same.
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own sandbox. "
      .. "Delegate changes in a peer's project with agentyard-a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call agentyard-a2a_reply once.",
    -- What Copilot reads in a folder it trusts, as it does the workdir.
    project_mcp = { { rel = ".mcp.json", parse = parse_mcp }, { rel = ".github/mcp.json", parse = parse_mcp } },
    -- Ctrl-C twice on an empty prompt quits Copilot, and Ctrl-D does; Esc twice
    -- within half a second ends its turn.
    never_keys = { "\x03", "\x04" },
    interrupt = "\x1b\x1b",
  },

  ui = { sandbox_login = true, project_settings = ".github/copilot/settings.json" },

  functions = {
    build = build,
    package = function(version, platform) return (build(version, platform) or {}).url end,
  },
}
