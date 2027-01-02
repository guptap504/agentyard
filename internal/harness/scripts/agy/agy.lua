-- The Google Antigravity CLI (agy), for every isolation.
--
-- agy keeps everything in its gemini dir, which agentyard points at
-- <state>/gemini with its --gemini_dir flag: the agent's state, so it
-- survives a new instance, and on the host never the user's own ~/.gemini. (A
-- sandbox's ~/.gemini is a link to it too, for a shell that runs agy by
-- hand.) Before agy starts, render writes into it:
--
--   antigravity-cli/settings.json: the workdir trusted, modelProvider gemini
--     with an API key (removed otherwise), permissions.allow from the spec.
--     Every other key is kept: agy writes its own "always allow" rules here.
--   agentyard-settings.json: agentyard's keys again, passed with --settings,
--     which agy applies for the session and never saves.
--   antigravity-cli/cache/onboarding.json: the first-run screens done.
--   config/hooks.json: the named hook "agentyard"; others are kept.
--   config/mcp_config.json: the spec owns mcpServers. It's checked first: agy
--     leaves out a server it can't read, and says nothing.
--   antigravity-cli/antigravity-oauth-token (auth reuse in a sandbox): the
--     login agy sees, with the sandbox's placeholder as its access token and
--     no refresh token.
--
-- The brief and the spec's instructions go in through the SessionStart hook's
-- injectSteps, not a file.

connector {
  api = 6,
  version = 2,
  kind = "harness",
  name = "agy",
  title = "Antigravity CLI",
  about = "Google's coding agent",
  hosts = {
    "generativelanguage.googleapis.com", "daily-cloudcode-pa.googleapis.com", "aicode.googleapis.com",
    "www.googleapis.com", "oauth2.googleapis.com", "accounts.google.com",
    "storage.googleapis.com", "antigravity-cli-auto-updater-974169037036.us-central1.run.app",
  },
  reads = {
    -- Gemini CLI's own logins (gemini-cli-oauth, oauth_creds.json) are
    -- another harness's, never read.
    files = { "~/.gemini/antigravity-cli" },
    items = { "gemini" },
    keys = { "GEMINI_API_KEY", "AGY_ADC_AUTH", "AGY_LLM_GATEWAY_URL", "AGY_CLI_FORCE_FILE_TOKEN_STORAGE" },
  },
}

-- The pinned agy: the Homebrew cask's "<version>,<build>" pair with the comma
-- as a dash, as in its download URL. Before 1.5.30 a PreToolUse hook printing
-- {} (as agentyard's does) denied the tool.
local VERSION, MIN_VERSION = "1.6.5-6320729260687360", "1.5.30"

-- Each platform's build, under <version>-<build>/ in bucket.
local bucket = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"
local builds = {
  ["linux/amd64"] = "linux-x64/cli_linux_x64.tar.gz",
  ["linux/arm64"] = "linux-arm/cli_linux_arm64.tar.gz",
  ["darwin/arm64"] = "darwin-arm/cli_mac_arm64.tar.gz",
  ["darwin/amd64"] = "darwin-x64/cli_mac_x64.tar.gz",
  ["windows/amd64"] = "windows-x64/cli_windows_x64.exe",
  ["windows/arm64"] = "windows-arm/cli_windows_arm64.exe",
}

-- Their checksums: the SHA-512 in agy's updater's manifests, and the SHA-256
-- for 1.6.1 and before. (Windows builds are signed by Google LLC too, which
-- the install checks.)
local pins = {
  ["1.6.5-6320729260687360"] = {
    ["linux/amd64"] = "3b9749fb83e1b10b22aa168449467d417b216a1dac595d574453f86c7f8022c46004381f9d5bf8898b44dd5bbc6cbacc9abc3c4b338dbcafb02f4962f36bb1f8",
    ["linux/arm64"] = "e9133262ff02b247489eca683d912334033875cc86e59300fcaa237b84696d7b66de345a69abdec01fa15a7fd4876abbd4d87347f06a8128ff891e89c664984e",
    ["darwin/arm64"] = "f8d6ea8fe9a4bc9c40dac0d88dd678d4567a27018b72542827d2b6fd00be47713680f3db7583db1abba135777145991f6eb954ef66175c1f715ef4e764d5aa7c",
    ["darwin/amd64"] = "84c539be4bf2cb4032cd1b5be0d8824c24df2951ace4642958ce1973a521cf83e566d971d601dcb7540715de21a3f00eb1e7f0300351c99973cf80f3d1f9a5ad",
    ["windows/amd64"] = "4d119ea447aa8a49693c73126df61e3b33bd99b55c0535f745818f50e9e956ea3e2d9e2f730e9194c25a78892401715ba82d3c52bf13b13f9a0a341fc67e7eb3",
    ["windows/arm64"] = "054a2d15683c974c0115e2a588fab803f64fec4f60f712b2b6b7f294217874b02d8d45ceb4b7c61955949afebd38dba9ced3c3d5b239d2402cbc6662b737e059",
  },
  ["1.6.4-4620199824064512"] = {
    ["linux/amd64"] = "ec5844c3130cd78b9ccdb10ec9bf6f6ec960933b4cc3efe7c23c6a80b4635591d2a4b3cc9d8e25c5afe0b60adddca3452cbea67112bade42f09240ad5e1d3272",
    ["linux/arm64"] = "4ccca64dd7eb8aafcc0513350f4d7f3b46c71c2a71751eca329a0c492b4c59fe627d9e741786dcba0fb02c70143747392eb1380573ce0629690868afee409265",
    ["darwin/arm64"] = "e250fdfbb7203499e66f1516668378a42695ce4500808cfc2bed571579c0f567d66fd7918c60782021685642cf4ac1ccb371f8785e5b3c69b6ea97b6b43c31e9",
    ["darwin/amd64"] = "722eef2cb110c311eda0ea161cc87234d87591f52c3af3c87f4f1c64071fd4cbcf273ac4f4670f06d2f17dfc2dfaa493c0eccf3b672d58e97453da4eddc68d3e",
    ["windows/amd64"] = "23a63ac81eac53b55b62f41638b684a38c80a961a875999e71a14279e6e338582264a270c1fa09871006522839c3af8dd1e22a980f14e6e6728c90fced14bb2c",
    ["windows/arm64"] = "341f64047dc01d631ff023af9f739989812cd476f9d5137e1e986a286154308f57fdf298b05fe659db6fb5d92cc0cde8ef722db683bce0fc1a2c5f8f05a6ab2d",
  },
  ["1.6.1-5833254750781440"] = {
    ["linux/amd64"] = "773d7e6bdcd48d5d522e09ffa100b56d3247a95d570f41ad72fe4ce4dd2f963b",
    ["linux/arm64"] = "ca5075ade756035c111c4e7a94387e28aa51d07e2eba7f3cdebd44a01ae895aa",
    ["darwin/arm64"] = "9308bbf606a651a87bce3aa554c29aad4f4e3f7cec3af0c1b1099a7446dfccaf",
    ["darwin/amd64"] = "09c458affd73bce52fb1336bd94795401dfafa2c8dbadb176ce48df89072b5a2",
    ["windows/amd64"] = "d198efc2f2b164e5f8662646967354df2ff73f7d36180ff4d5d9833a2190060b",
    ["windows/arm64"] = "06f312f650e2154b92ab075b318b427d5cbab3b48785658cc3680a3c9ab04c8a",
  },
  ["1.5.32-6473668667244544"] = {
    ["linux/amd64"] = "e27ebe5049e0dd31d5d7340ac02375e15cacc892e879050343ad2446ffb35a5b",
    ["linux/arm64"] = "81645d3773b58e47a172b714110cc86ac98ff3533d60bd6169b736234817fa32",
    ["darwin/arm64"] = "635d63a0ef40890a9f5ed2079278925e3de568ae543e777309ead23b33699c82",
    ["darwin/amd64"] = "788ffe1d0044d2b927a3764d51abbc60d2a03cb45882489d4f149dfd473db992",
    ["windows/amd64"] = "bf14c83056131bbb96e0c33ce2596483664cfe94cd3702744f1644f41280902a",
  },
}

local function build(version, platform)
  local sum = install.sum(pins, version, platform)
  if sum == "" or not builds[platform] then return nil, false end
  return { url = bucket .. version .. "/" .. builds[platform], name = path.last(builds[platform]), sum = sum }, true
end

local function artifacts()
  local out = {}
  for v, sums in pairs(pins) do
    out[v] = {}
    for p in pairs(sums) do out[v][p] = build(v, p) or {} end
  end
  return out
end

-- Where agy's own updater looks: a manifest per platform, with a SHA-512, and
-- the build's number only in the address.
local updates = "https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests/"

local function newest(get)
  local r = { version = "", sums = {} }
  local platforms = { system.os .. "/" .. system.arch }
  if system.os ~= "linux" then platforms[2] = "linux/" .. system.arch end
  for _, platform in ipairs(platforms) do
    local b = must(get(updates .. text.replace(platform, "/", "_") .. ".json"))
    local m, e = json.read(b, { Version = "string", URL = "string", SHA512 = "string" })
    if e then error(err.wrap(e, "agy's update manifest: " .. err.text(e))) end
    m = m or {}
    local url = m.URL or ""
    local ours = text.starts(url, bucket)
    local version, file = text.cut(ours and url:sub(#bucket + 1) or url, "/")
    if not ours or file ~= builds[platform] or not text.starts(version, (m.Version or "") .. "-") then
      error(err.new("agy's update manifest names a build where agentyard knows none: " .. text.first(url, 200)))
    end
    if r.version ~= "" and r.version ~= version then
      error(err.new(("agy's %s is out for some platforms only"):format(version)))
    end
    r.version, r.sums[platform] = version, m.SHA512 or ""
  end
  local _, e = try(install.check, r)
  return r, e
end

-- Rendered files, relative to the agy home.
local SETTINGS = "antigravity-cli/settings.json"
local SESSION = "agentyard-settings.json"
local ONBOARDING = "antigravity-cli/cache/onboarding.json"
local HOOKS = "config/hooks.json"
local MCP = "config/mcp_config.json"
local TOKEN = "antigravity-cli/antigravity-oauth-token"
-- Where a login made in the VM goes when auth reuse replaces it, so changing
-- modes never loses it.
local BACKUP = TOKEN .. ".agentyard-login-backup"

local KEY_HOST = "generativelanguage.googleapis.com" -- inference with an API key
-- These get the reused login's token. oauth2.googleapis.com is never among
-- them, so a sandbox can't refresh: inference and config, and the account's
-- userinfo, which agy asks for at every start with a login.
local REUSE_HOSTS = { "daily-cloudcode-pa.googleapis.com", "aicode.googleapis.com", "www.googleapis.com" }
-- Login mode is the sandbox's own grant, which signs in and refreshes itself.
local LOGIN_HOSTS = join(REUSE_HOSTS, { "accounts.google.com", "oauth2.googleapis.com" })

local KEY = "GEMINI_API_KEY"
local KEY_FILE = ".gemini-api-key"      -- an agent's API key, in the secrets folder
local TOKEN_FILE = "agy-access-token"   -- the host login's access token, there
-- It has agy keep its login in its own dir, not in the OS keyring.
local FILE_STORE = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"
-- What the swap proxy's placeholder for a token begins with (it adds "smph"),
-- so it looks like a Google access token.
local TOKEN_PREFIX = "ya29."

-- There are no prompt, permission or end hooks: blocked comes from agy's own
-- status record (OSC 7501).
local HOOK_EVENTS = { "SessionStart", "PreInvocation", "PostInvocation", "PreToolUse", "PostToolUse", "Stop" }
local BY_MATCHER = set { "PreToolUse", "PostToolUse" } -- these take [{matcher, hooks}]

-- The a2a tools, eager, so the model sees each one (mcp_agentyard_<tool>) and
-- not a generic call_mcp_tool.
local TOOLS = { "a2a_list_peers", "a2a_send_task", "a2a_get_task", "a2a_check_inbox", "a2a_reply", "a2a_cancel_task" }
-- Those agy runs as background tasks (since 1.6): the call returns at once,
-- and agy starts a turn with its result. With no limit on its time, a
-- wait=true a2a_send_task can wait as long as its peer takes.
local BACKGROUND = set { "a2a_send_task" }

local function tool_name(tool) return "mcp_agentyard_" .. tool end
local function config_dir(state) return path.join(state, "gemini") end

---- Install

local function says(version) return (text.cut(version, "-")) end
local function pinned(version) return { pins = "agy", name = "agy", version = version, artifact = later("build") } end

-- macOS and Linux (sh, $1 the version).
local function host_script(version)
  return install.sh(pinned(version), path.to_slash(install.folder(version)), '"$d"', "download.tar.gz") .. [[
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/antigravity"
ln -sf antigravity "$d/agy"
cd "$d" && ./agy --gemini_dir=./.agentyard-agy-probe --version >/dev/null 2>&1 || { echo "agy $1 doesn't take --gemini_dir, which agentyard needs" >&2; exit 1; }
]]
end

-- Windows: PowerShell, a script block the version is put after.
local function win_script(version)
  return install.powershell(pinned(version), install.folder(version), false) .. [[
New-Item -ItemType Directory -Force -Path $d | Out-Null
$f = Join-Path $d 'agy.exe'
$tmp = "$f.download"
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $tmp
if ((Get-FileHash -Algorithm $alg $tmp).Hash.ToLower() -ne $sha) { Remove-Item $tmp; throw 'the agy download does not match its checksum' }
$sig = Get-AuthenticodeSignature $tmp
if ($sig.Status -ne 'Valid' -or $sig.SignerCertificate.Subject -notmatch 'O=Google LLC') { Remove-Item $tmp; throw "the agy download is not signed by Google LLC ($($sig.Status))" }
Unblock-File $tmp
Move-Item -Force $tmp $f
Push-Location $d; & $f --gemini_dir=.\.agentyard-agy-probe --version | Out-Null; $ok = $LASTEXITCODE -eq 0; Pop-Location
if (-not $ok) { throw "agy $v doesn't take --gemini_dir, which agentyard needs" }
} ]]
end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local dir = install.folder(version)
  return {
    layer = install.linux {
      title = "Antigravity CLI", binary = "agy", artifact = later("build"), program = "antigravity",
      hosts = { "storage.googleapis.com" },
      env = { "AGY_CLI_DISABLE_AUTO_UPDATE=true" },
      -- A shell that runs agy by hand sees the agent's agy home too.
      before = [=[[ -e "$HOME/.gemini" ] || ln -s /state/gemini "$HOME/.gemini" 2>/dev/null
]=],
      says = later("says"),
      -- agentyard points agy at its home with this hidden flag: a build that
      -- lacks it fails here, saying so, not at the first start.
      check = [["$L/bin/agy" --gemini_dir=/tmp/agentyard-agy-probe --version >/dev/null 2>&1 || { echo "this agy doesn't take --gemini_dir, which agentyard needs" >&2; exit 1; }]],
    },
    -- An agy the user has already (on the PATH) is used instead when it's at
    -- least MIN_VERSION and takes --gemini_dir.
    host = {
      version = version,
      script = host_script(version),
      win_script = win_script(version),
      via = "the build from Google's download bucket (checked against its published checksum)",
      win_via = "the build from Google's download bucket (its published checksum and its Google LLC signature checked)",
      ["local"] = dir,
      link = "agy",
      probe = { "--gemini_dir=.agentyard-agy-probe", "--version" }, -- it comes before any subcommand
      sign_in = "agents use this account's agy login (read from the OS keyring) when there is one, else agy asks you to sign in once in an agent's window; or set auth: { agy: { api_key: keychain:<service> } }",
      download = path.join(dir, "*download*"), -- the scripts download to download*, or <name>.download
      package = later("package", version),
    },
  }
end

---- Configure

-- is_ours: a token file with agentyard's placeholder in it, smolvm's or the
-- swap proxy's.
local function is_ours(b)
  return b:contains('"SMOL_PLACEHOLDER_') or b:contains('"ya29.smph')
end

-- token_state looks at the agent's token file: "ours" is agentyard's
-- placeholder (reuse), "vm" a login made in the sandbox (login), nil none.
local function token_state(state)
  local f = path.join(config_dir(state), TOKEN)
  local at = files.look(f)
  if not at or at.kind ~= "file" or at.size > 1 << 20 then return nil end
  local b = try(files.read, f)
  if not b or b:blank() then return nil end
  return is_ours(b) and "ours" or "vm"
end

-- auth_mode is agy's auth mode in a sandbox, with a note when it's a default.
-- A default stays: a state dir with a login made in the window keeps login,
-- and one with agentyard's placeholder keeps reuse, so it doesn't change as
-- the host's token comes and goes. Only a first start asks the host.
local function auth_mode(auth, state)
  if not auth.default then return auth.mode, "" end
  local is = token_state(state)
  if is == "vm" then return "login", "default: the agent's own login (made in its window) is kept" end
  if is == "ours" then
    return "reuse", "default: reusing the host's agy login, as at the first start (run agy on the host to keep it fresh)"
  end
  if auth.host_login and auth.host_login() then
    return "reuse", "default: the host's agy login is fresh, so it's reused (it lasts an hour; run agy on the host to renew it)"
  end
  return "login", "default: no fresh host agy login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { agy: { api_key: keychain:<service> } }"
end

local function host_meta(auth)
  if not auth.host_meta then return nil end
  local m, ok = auth.host_meta()
  return ok and m or nil
end

-- host_key: the host login agentyard last read is an API key.
local function host_key(auth)
  local m = host_meta(auth)
  return m ~= nil and m.kind == "api_key"
end

-- has_conversation: each has a dir under antigravity-cli/brain.
local function has_conversation(state)
  return #files.glob(path.join(config_dir(state), "antigravity-cli", "brain", "*")) > 0
end

local SWAPS_KEY = " in the key (x-goog-api-key) on requests to " .. KEY_HOST

local function key_credential(inp, c)
  c.env, c.hosts = KEY, { KEY_HOST }
  if inp.isolation == "vm" then
    c.in_vm = "a placeholder; smolvm swaps" .. SWAPS_KEY
  else
    c.prefix, c.in_env_file = "AIza", true
    c.in_vm = "a placeholder; the daemon's swap proxy swaps" .. SWAPS_KEY
  end
  return c
end

-- reused_key is the binding of the host agy's own Gemini API key.
local function reused_key(inp)
  return key_credential(inp, {
    binding = "agy", host_login = true,
    source = "the Gemini API key the host agy uses (GEMINI_API_KEY with modelProvider gemini), re-read from the host at every start",
    file = path.join(inp.home, "secrets", TOKEN_FILE),
  })
end

-- spec_key is the binding of the API key that mesh.yaml names.
local function spec_key(inp)
  return key_credential(inp, {
    binding = "gemini", source = inp.auth.api_key .. " (from mesh.yaml auth)",
    file = path.join(inp.home, "secrets", inp.name .. KEY_FILE),
  })
end

-- token_credential is the binding of the host's agy sign-in.
local function token_credential(inp)
  local c = {
    env = "AGENTYARD_AGY_TOKEN", binding = "agy", hosts = REUSE_HOSTS, host_login = true,
    source = "the host's agy login (macOS Keychain): access token only, never the refresh token; rewritten when the host agy refreshes it",
    file = path.join(inp.home, "secrets", TOKEN_FILE),
  }
  local swaps = " in the token on requests to " .. table.concat(REUSE_HOSTS, ", ")
  if inp.isolation == "vm" then
    c.in_vm = "a placeholder (also the access_token in " .. TOKEN .. "); smolvm swaps" .. swaps
  else
    c.prefix = TOKEN_PREFIX
    c.in_vm = "a placeholder (the access_token in " .. TOKEN .. "); the daemon's swap proxy swaps" .. swaps
  end
  return c
end

local function credentials(inp, mode)
  if mode == "api_key" then return { spec_key(inp) } end
  if mode == "reuse" then return { token_credential(inp) } end
  return {}
end

local function egress(mode)
  return ({ api_key = { KEY_HOST }, reuse = REUSE_HOSTS })[mode] or LOGIN_HOSTS
end

-- forwarded is the machine a reused sign-in is from, when this account has
-- none of its own ("").
local function forwarded(auth)
  local m = auth.mode == "reuse" and host_meta(auth)
  if not m or m.kind ~= "" then return "" end
  return m.via
end

-- host_auth is how an unisolated agy signs in. With an API key in mesh.yaml,
-- it has a placeholder the daemon's swap proxy replaces; otherwise it's this
-- account's own agy login, which agy reads from the OS keyring whatever its
-- --gemini_dir: nothing is copied. With none, agy shows its sign-in screen in
-- the window, and that login stays in the agent's state dir (the file store,
-- where there's no keyring).
local function host_auth(inp, c)
  local auth = inp.auth
  local nothing = "nothing secret: GEMINI_API_KEY is a placeholder the daemon's swap proxy replaces on requests to " .. KEY_HOST
  if auth.mode == "api_key" and auth.api_key ~= "" then
    c.auth_mode, c.auth_note = "api_key", "the API key mesh.yaml names, swapped in by the daemon's proxy; agy holds a placeholder"
    local cr = spec_key(inp)
    cr.in_vm, cr.in_env_file = nothing, nil
    c.credentials = { cr }
    return
  end
  if auth.mode == "reuse" and not auth.own_login and host_key(auth) then
    -- The host agy uses the Gemini API with a key the user's login shell
    -- exports, which never reaches the agent as it is.
    c.auth_mode, c.auth_note = "reuse", "the Gemini API key the host agy uses, swapped in by the daemon's proxy; agy holds a placeholder"
    local cr = reused_key(inp)
    cr.in_vm = nothing
    c.credentials = { cr }
    return
  end
  local via = forwarded(auth)
  if via ~= "" then
    -- agy reads it from its file store, as in a sandbox: the OS keyring is
    -- this account's.
    c.auth_mode, c.auth_note = "reuse", via .. "'s agy login (this account has none), swapped in by the daemon's proxy; agy holds a placeholder"
    c.credentials = { token_credential(inp) }
    table.insert(c.env, FILE_STORE)
    return
  end
  c.auth_mode = "host"
  c.auth_note = "this account's own agy login, read from the OS keyring in place (nothing copied); with none, agy asks you to sign in once in its window"
  if auth.mode == "login" then
    c.auth_mode, c.auth_note = "login", "agy's own login: sign in once in the agent's window"
    -- In its state dir, not the OS keyring, which every agy of this account's
    -- reads.
    table.insert(c.env, FILE_STORE)
  end
end

-- apart_auth is how an unisolated agy signs in on an account that isn't the
-- user's own: as in a sandbox, from a login file in its own folder. Never the
-- OS keyring, where that account's login is, and where a sign-in in the window
-- would stay behind.
local function apart_auth(inp, c)
  local auth = inp.auth
  if auth.mode == "api_key" and auth.api_key ~= "" or auth.mode == "reuse" and host_key(auth) then
    host_auth(inp, c)
  else
    c.auth_mode, c.auth_note = auth_mode(auth, inp.state_dir)
    if c.auth_mode == "reuse" then c.credentials = { token_credential(inp) } end
  end
  table.insert(c.env, FILE_STORE)
end

local function hook_command(exe, event) return exe .. " guest hook --harness agy " .. event end

local function hooks_json(exe)
  local ours = {}
  for _, ev in ipairs(HOOK_EVENTS) do
    local h = { type = "command", command = hook_command(exe, ev), timeout = 10 }
    ours[ev] = BY_MATCHER[ev] and { { matcher = "*", hooks = { h } } } or { h }
  end
  return json.file { agentyard = ours }
end

local function mcp_json(inp)
  local tools = {}
  for _, t in ipairs(TOOLS) do
    tools[t] = { eager = true, background = BACKGROUND[t] and "always" or nil }
  end
  local ay = inp.agentyard
  local servers = {
    [ay.name] = {
      command = ay.command[1], args = from(ay.command, 2),
      env = { AGENTYARD_HARNESS = "agy" },
      disabled = false,
      timeoutSeconds = -1, -- none: agy's own 3 minutes would end a background call that waits for a long reply
      tools = tools,
    },
  }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      servers[m.name] = { serverUrl = m.url, disabled = false }
    else
      servers[m.name] = { command = m.command[1], args = from(m.command, 2), disabled = false, env = m.env and next(m.env) and m.env or nil }
    end
  end
  return json.file { mcpServers = servers }
end

-- planned_files are those render writes into cfg.
local function planned_files(inp, cfg, mode)
  local allows = inp.permissions.mode == "allow"
  local trusted = json.list { inp.workdir }
  if inp.isolation == "none" then
    local real = files.real(inp.workdir)
    if real and real ~= inp.workdir then table.insert(trusted, real) end
  end
  local settings, purpose = { trustedWorkspaces = trusted }, "merged: " .. inp.workdir .. " trusted"
  if mode == "api_key" then
    settings.modelProvider = "gemini"
    purpose = purpose .. ", modelProvider gemini (the API key)"
  else
    purpose = purpose .. ", no modelProvider (the Google login)"
  end
  if allows then
    settings.permissions = { allow = null_or(inp.permissions.allow) }
    purpose = purpose .. ", permissions.allow from the spec"
  end
  local session = {
    trustedWorkspaces = trusted, modelProvider = settings.modelProvider,
    permissions = { allow = join({ "mcp(" .. inp.agentyard.name .. "/*)" }, allows and inp.permissions.allow or nil) },
  }
  -- agy's own default is auto, so the mode is always said. --dangerously-skip-permissions has none.
  -- Since agy 1.5.7, Default ("Request Review") is agentMode "" (not "default",
  -- which --settings rejects) with toolPermission "request-review", plus ask rules
  -- for write_file/edit_file so in-workspace file changes ask too (toolPermission
  -- "strict" would also ask on mcp(agentyard/*) and read_file).
  if inp.permissions.mode == "auto" then
    session.agentMode = "auto"
  elseif inp.permissions.mode ~= "skip" then
    session.agentMode = ""
    session.toolPermission = "request-review"
    local ask = {}
    local allow = allows and inp.permissions.allow or {}
    if not has(allow, "write_file(*)") and not has(allow, "write_file") then table.insert(ask, "write_file(*)") end
    if not has(allow, "edit_file(*)") and not has(allow, "edit_file") then table.insert(ask, "edit_file(*)") end
    if #ask > 0 then session.permissions.ask = ask end
  end
  local out = {
    { rel = SETTINGS, purpose = purpose, content = json.file(settings), merge = "keys" },
    { rel = SESSION, purpose = "agentyard's settings for the session (--settings, never saved): " .. inp.workdir .. " trusted, agentyard's MCP tools allowed", content = json.file(session), merge = "replace" },
    { rel = ONBOARDING, purpose = "first-run screens done (colour scheme, terms)", content = json.file { consumerOnboardingComplete = true, enterpriseOnboardingComplete = false, onboardingComplete = true }, merge = "replace" },
    { rel = HOOKS, purpose = ('the named hook "agentyard" (%d events); other named hooks are kept'):format(#HOOK_EVENTS), content = hooks_json(inp.hook_exe), merge = "keys" },
    { rel = MCP, purpose = "MCP servers: agentyard (a2a tools eager, a2a_send_task in the background, no timeout) and the spec's", content = mcp_json(inp), merge = "keys" },
  }
  if mode == "reuse" then
    table.insert(out, { rel = TOKEN, purpose = "the login agy sees: the placeholder as access_token, no refresh_token (re-rendered at every start)", merge = "login" })
  end
  for _, f in ipairs(out) do f.path = path.join(cfg, path.from_slash(f.rel)) end
  return out
end

-- launch is agy's command line: its home by --gemini_dir (never HOME, which
-- every command the agent runs would get), agentyard's session settings, its
-- own server (a user's shared one never takes an agent in), and the envelope
-- with -i, so it's the first turn of an interactive session (never -p).
local function launch(inp, home, continues)
  local unisolated = inp.isolation == "none"
  local exe = unisolated and first(inp.host_binary, "agy") or "agy"
  local settings = unisolated and path.join(home, SESSION) or home .. "/" .. SESSION
  local argv = { exe, "--gemini_dir=" .. home, "--no-server", "--settings=" .. settings }
  if inp.model ~= "" then argv = join(argv, { "--model", inp.model }) end
  if inp.permissions.mode == "skip" then table.insert(argv, "--dangerously-skip-permissions") end
  if continues then table.insert(argv, "--continue") end
  return {
    argv = join(argv, { "-i", "<envelope>" }), continue = { "--continue" }, prompt_flag = "-i",
    -- What a login shell may not change for it: its key stays the one
    -- agentyard chose, and it never updates itself.
    keep = unisolated and { KEY, "GOOGLE_GEMINI_BASE_URL", "AGY_CLI_DISABLE_AUTO_UPDATE", "AGY_CLI_OSC7501" } or nil,
  }
end

local function configure(inp)
  local cfg, unisolated = config_dir(inp.state_dir), inp.isolation == "none"
  -- Where agy sees its home: /state/gemini, or <state>/gemini unisolated.
  local home = unisolated and cfg or inp.guest_state .. "/gemini"
  local c = {
    home = { host = cfg, guest = home },
    -- The sandbox's wrapper sets the second too; set again so an agy started
    -- some other way never updates itself. OSC 7501 is agy's status record.
    env = { "AGENTYARD_HARNESS=agy", "AGY_CLI_DISABLE_AUTO_UPDATE=true", "AGY_CLI_OSC7501=on" },
    credentials = {},
  }
  if unisolated then
    (inp.apart and apart_auth or host_auth)(inp, c)
  else
    c.auth_mode, c.auth_note = auth_mode(inp.auth, inp.state_dir)
    c.credentials, c.egress = credentials(inp, c.auth_mode), egress(c.auth_mode)
    if c.auth_mode == "reuse" and host_key(inp.auth) then
      c.credentials, c.egress = { reused_key(inp) }, egress("api_key")
    end
  end
  local shape, cr = c.auth_mode, c.credentials[1]
  if cr and cr.host_login and cr.env == KEY then
    shape = "api_key" -- the host agy's own key: rendered as an API key
  end
  c.files = planned_files(inp, cfg, shape)
  c.continues = inp.session == "resume" and has_conversation(inp.state_dir) and (inp.has_conversation or unisolated)
  c.launch = launch(inp, home, c.continues)
  return c
end

---- Render

-- planned is a planned file's object.
local function planned(f)
  local v, e = try(json.object, f.content)
  if v == nil then error(err.new("planned " .. f.rel .. " isn't a JSON object: " .. (e and err.text(e) or "<nil>"))) end
  return v
end

-- merge_settings sets agentyard's keys in settings.json and keeps the rest.
-- trustedWorkspaces is a union; modelProvider is ours to set or remove;
-- permissions.allow is replaced only when the spec has an allow list.
local function merge_settings(home, f)
  local ours, cur = planned(f), home.json(SETTINGS)
  local trusted = is_list(cur.trustedWorkspaces) and cur.trustedWorkspaces or json.list {}
  for _, w in ipairs(is_list(ours.trustedWorkspaces) and ours.trustedWorkspaces or {}) do
    if not has(trusted, w) then table.insert(trusted, w) end
  end
  cur.trustedWorkspaces = trusted
  cur.modelProvider = ours.modelProvider
  if is_object(ours.permissions) then
    local perms = is_object(cur.permissions) and cur.permissions or {}
    perms.allow = null_or(ours.permissions.allow)
    cur.permissions = perms
  end
  home.write_json(SETTINGS, cur)
end

-- merge_hooks replaces the named hook "agentyard" and keeps the user's own.
local function merge_hooks(home, f)
  local ours, cur = planned(f), home.json(HOOKS)
  cur.agentyard = null_or(ours.agentyard)
  home.write_json(HOOKS, cur)
end

-- check_mcp checks what agy needs of mcp_config.json: each server has a
-- command or a serverUrl, timeoutSeconds is a positive number or -1 (no
-- limit), and tools maps names to objects (a bare {"eager": true} there makes
-- agy leave out the whole server).
local function check_mcp(cfg)
  local function bad(...) error(err.new("mcp_config.json: " .. string.format(...))) end
  if not is_object(cfg.mcpServers) then bad("mcpServers isn't an object") end
  for _, name in ipairs(keys(cfg.mcpServers)) do
    local srv = cfg.mcpServers[name]
    if not is_object(srv) then bad("server %s isn't an object", name) end
    local function empty(v) return not is_text(v) or v == "" end
    if empty(srv.command) and empty(srv.serverUrl) then bad("server %s has neither command nor serverUrl", name) end
    local t = srv.timeoutSeconds
    if t ~= nil and (type(t) ~= "number" or t <= 0 and t ~= -1) then
      bad("server %s: timeoutSeconds must be a positive number, or -1 for none", name)
    end
    if srv.tools ~= nil then
      if not is_object(srv.tools) then bad("server %s: tools must map tool names to settings", name) end
      for _, tool in ipairs(keys(srv.tools)) do
        if not is_object(srv.tools[tool]) then bad('server %s: tools.%s must be an object like {"eager": true}', name, tool) end
      end
    end
  end
end

-- merge_mcp writes the spec's mcpServers, keeping any other top-level keys.
local function merge_mcp(home, f)
  local ours = planned(f)
  check_mcp(ours)
  local cur = home.json(MCP)
  cur.mcpServers = ours.mcpServers
  home.write_json(MCP, cur)
end

-- What the placeholder login says of its life: far out, on purpose. The real
-- token's is the host's business, and an agy that believed its own had ended
-- would try to refresh it, which it can't, instead of sending it.
local TOKEN_LIFE = 365 * 24 * 3600

-- write_token writes the login agy sees in reuse mode: agy's own record with
-- the placeholder as the access token, no refresh token, and the login's
-- auth_method and account. A login made in the VM is moved aside first.
local function write_token(home, placeholder, m, now)
  if placeholder == "" then error(err.new("no credential placeholder to render")) end
  local b = try(home.read, TOKEN)
  if b and not b:blank() and not is_ours(b) then
    local _, e = try(home.rename, TOKEN, BACKUP)
    if e then error(err.wrap(e, "moving the VM's own agy login aside: " .. err.text(e))) end
  end
  home.write_json(TOKEN, {
    token = {
      access_token = placeholder, token_type = first(m.token_type, "Bearer"),
      expiry = time.rfc3339(now, TOKEN_LIFE), expires_in = TOKEN_LIFE,
    },
    -- agy reads a token file only with an auth_method it knows: the login's
    -- own, else a consumer account's.
    auth_method = first(m.auth_method, "consumer"),
    id_token_email = m.email ~= "" and m.email or nil,
  })
end

-- In a VM it has to be running (the placeholder is read from it in reuse
-- mode), and agy must not be.
local function render(home, list, inp)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  for _, name in ipairs { SETTINGS, ONBOARDING, HOOKS, MCP } do
    if not of[name] then error(err.new("the plan renders no agy " .. name .. " (harness agy)")) end
  end
  home.folder("antigravity-cli/cache")
  home.folder("config")
  merge_settings(home, of[SETTINGS])
  home.write(ONBOARDING, of[ONBOARDING].content)
  if of[SESSION] then home.write(SESSION, of[SESSION].content) end
  merge_hooks(home, of[HOOKS])
  merge_mcp(home, of[MCP])
  if inp.auth_mode == "reuse" and of[TOKEN] then -- with none planned it's the host agy's own key
    if inp.credentials == 0 then error(err.new("auth reuse with no credential binding in the plan")) end
    local placeholder = must(inp.placeholder())
    write_token(home, placeholder, must(inp.login()), inp.now)
    return
  end
  -- api_key or login: a placeholder login would only fail (and with a key
  -- confuse which one agy uses). A login made in the VM stays.
  local b = try(home.read, TOKEN)
  if b and is_ours(b) then home.remove(TOKEN) end
end

---- The host's login
--
-- agy's own (1.6.1's binary and antigravity.google's docs):
--
--   - with "modelProvider": "gemini" in ~/.gemini/antigravity-cli/
--     settings.json, GEMINI_API_KEY from the environment (alone, or with
--     GOOGLE_API_KEY, it does nothing);
--   - AGY_ADC_AUTH (Vertex through Google's application default credentials)
--     and AGY_LLM_GATEWAY_URL (an enterprise gateway) send elsewhere or make
--     their own tokens, so they aren't reused;
--   - otherwise its Google sign-in, through go-keyring: service "gemini",
--     account "antigravity" (or "antigravity-unified", the sign-in it shares
--     with the Antigravity app), in the macOS Keychain (value
--     "go-keyring-base64:" and base64 of the JSON), the Secret Service or the
--     Windows Credential Manager (the raw JSON); or, with no keyring, in
--     ~/.gemini/antigravity-cli/antigravity-oauth-token.
--
-- The access token lives an hour, and only a running host agy renews it, about
-- 5 minutes before it ends. Only that token is ever taken.

local GEMINI_DIR = ".gemini"

-- own_provider: the host agy is set to the Gemini API (also where).
local function own_provider(host)
  local at = path.join(host.home, GEMINI_DIR, path.from_slash(SETTINGS))
  local b = try(host.read, at)
  local st = b and json.read(b, { modelProvider = "string" }) or {}
  return st.modelProvider == "gemini", at
end

local RECORD = {
  token = { access_token = "secret", token_type = "string", expiry = "time" },
  auth_method = "string", id_token_email = "string",
}

-- parse reads agy's stored login: the Keychain's value, or the bare JSON.
local function parse(b)
  local raw, coded = b:trim():cut("go-keyring-base64:")
  if coded then
    raw = base64.strict(raw)
    if not raw then return nil, err.new("the host agy login isn't valid base64 after go-keyring-base64:") end
  end
  local v, e = json.read(raw, RECORD)
  if e then return nil, err.new("the host agy login isn't the expected JSON") end
  local t = v and v.token
  if not t or not t.access_token or t.access_token:is("") then
    return nil, err.no_login("no access token in the host agy login")
  end
  return {
    access_token = t.access_token, token_type = plain(t.token_type), auth_method = plain(v.auth_method),
    email = plain(v.id_token_email), expires_at = t.expiry,
  }
end

local function from_file(host)
  for _, name in ipairs { TOKEN, TOKEN .. "-unified" } do
    local p = path.join(host.home, GEMINI_DIR, path.from_slash(name))
    local b = try(host.read, p)
    if b then
      local l, e = parse(b)
      l = l or {}
      l.from = p
      return l, e
    end
  end
  local p = path.join(host.home, GEMINI_DIR, path.from_slash(TOKEN))
  return nil, err.nowhere(err.no_login("no " .. p .. " (sign in with agy on this machine once)"), place.file(p))
end

local function from_keyring(host)
  local errs = {}
  for _, account in ipairs { "antigravity", "antigravity-unified" } do
    local b, e = try(host.item, {
      service = "gemini", account = account,
      attrs = { "service", "gemini", "username", account }, target = "gemini:" .. account,
    })
    if b and not b:blank() then
      local l, e = parse(b)
      l = l or {}
      l.from = "the " .. store_name(host.os) .. " (gemini/" .. account .. ")"
      return l, e
    end
    errs[#errs + 1] = e
  end
  return nil, err.join(table.unpack(errs))
end

local function find(host)
  local gemini, settings = own_provider(host)
  if gemini then
    local k = host.env(KEY)
    k = k and k:trim()
    if not k or k:is("") then
      return nil, err.nowhere(err.no_login("the host agy is set to the Gemini API (modelProvider in " .. settings .. ") but your login shell exports no GEMINI_API_KEY"), place.env(KEY))
    end
    return { access_token = k, kind = "api_key", env = KEY, from = "GEMINI_API_KEY in your login shell (modelProvider gemini in " .. settings .. ")" }
  end
  local function on(name)
    local v = host.env(name)
    return v and not v:is("0", "false")
  end
  for _, other in ipairs {
    { "AGY_ADC_AUTH", "Vertex AI with application default credentials" },
    { "AGY_LLM_GATEWAY_URL", "an enterprise LLM gateway" },
  } do
    if on(other[1]) then
      return nil, err.not_reusable("the host agy login can't be reused: the host agy uses " .. other[2] .. " (" .. other[1] .. "), which agentyard can't swap a credential in for: set auth: { agy: { api_key: <ref> } } with a Gemini API key, or mode: login")
    end
  end
  local one, other = from_keyring, from_file
  if on("AGY_CLI_FORCE_FILE_TOKEN_STORAGE") then one, other = from_file, from_keyring end
  local l, e = one(host)
  if not e or not err.missing(e) then return l, e end
  local l2, e2 = other(host)
  if e2 and err.missing(e2) then return l2, err.join(e, e2) end
  return l2, e2
end

-- sign_in is agy itself: it has no command for it, and asks at its start when
-- it isn't signed in.
local function sign_in(host)
  local s = { args = {}, stays = true, ["then"] = "Sign in with Google on the screen it shows. This closes by itself once you have." }
  local gemini, settings = own_provider(host)
  if gemini then
    s.instead = "agy is set to use a Gemini API key (modelProvider in " .. settings .. "), so it has no sign-in. Export GEMINI_API_KEY in your shell's startup files"
  end
  return s
end

---- Events
--
-- agy's handlers get camelCase JSON and must print JSON. A hook from a
-- conversation other than the root one is a subagent's. A turn that a finished
-- background task starts begins with PreInvocation 0 whose lastUserInput is the
-- previous prompt: that confirms nothing new, as it's matched by its header.

local HOOK = json.shape {
  hookEventName = "string", conversationId = "string", rootConversationId = "string",
  lastUserInput = "string", invocationNum = "integer", toolCall = { id = "string", name = "string" },
  error = "string", terminationReason = "string", fullyIdle = "boolean",
}

local KINDS = {
  SessionStart = "session_start", PreInvocation = "busy", PostInvocation = "busy",
  PreToolUse = "tool_start", PostToolUse = "tool_end", Stop = "turn_end",
}

local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  if event == "" then event = v.hookEventName or "" end
  if event == "" then return "", raw, nil end
  local id, root = v.conversationId or "", v.rootConversationId or ""
  local ev = {
    kind = KINDS[event] or "other", name = event, session_id = id,
    subagent = root ~= "" and id ~= "" and root ~= id, tool = v.toolCall and v.toolCall.name,
  }
  if event == "SessionStart" then
    ev.source = "startup"
  elseif event == "PreInvocation" then
    if v.invocationNum == 0 then ev.kind, ev.prompt = "prompt", v.lastUserInput end
  elseif event == "PostToolUse" then
    ev.error = v.error
  elseif event == "Stop" then
    if v.terminationReason == "ERROR" then
      ev.kind, ev.error = "error", v.error
    elseif v.terminationReason == "USER_CANCELED" then
      ev.kind = "interrupted"
    elseif v.fullyIdle == false then
      ev.background = 1 -- a background task (a long MCP call) still runs
    end
  end
  return event, raw, { ev }
end

-- reply is what a hook prints: for SessionStart the broker's brief and the
-- spec's instructions as system messages, or a changed brief with a prompt
-- (the broker answers that only when the mesh changed), otherwise {}.
local function reply(event, brief, instructions)
  if event ~= "SessionStart" and (event ~= "PreInvocation" or brief == "") then return "{}" end
  local steps = {}
  for _, m in ipairs { brief, instructions } do
    m = text.trim(m)
    if m ~= "" then table.insert(steps, { systemMessage = { systemMessage = m } }) end
  end
  if #steps == 0 then return "{}" end
  return json.encode { injectSteps = steps }
end

---- Context

-- brief is in agy's terms: its names of the tools, and a wait=true
-- a2a_send_task as one of its background tasks.
local function brief(t)
  t = re.replace([[\ba2a_(list_peers|send_task|get_task|check_inbox|reply|cancel_task)\b]], t, tool_name("a2a_$1"))
  return text.replace(t, "It waits for the reply by default;",
    "It waits for the reply by default, as an agy background task: you can end your turn, and the reply comes back as its result in a new turn;", 1)
end

-- own_sandbox: seen with 1.6.7 on macOS, where a command that couldn't work
-- was tried twice each time.
local function own_sandbox(mode)
  if mode == "skip" or system.os == "windows" then return "" end
  return "Your commands (run_command) start in Antigravity's own sandbox. In it they can't write to .git (commit, branch, checkout), read most other folders, or use the network, 127.0.0.1 included, so tests with a local server fail too. "
    .. "Such a command can only fail there: run it with BypassSandbox from the first try, and the user's settings decide on it. Your file tools read other folders without that; to see what files there are, list the folder instead of guessing names."
end

local OWN_ID = "agy's own background task id (<conversation>/task-N)"

-- with_id has the text about a task's id say that agy's own isn't one.
local function with_id(t) return text.replace(t, "header of an [a2a …] message.", "header of an [a2a …] message. Never " .. OWN_ID .. ".") end

-- tool puts a tool's description in agy's terms: its background tasks.
local function tool(name, d, schema)
  if name == "a2a_send_task" then
    d = text.replace_span(d, "wait=true (the default)", "\n\n",
      "wait=true (the default): the call runs as an agy background task until the peer replies, however long that takes: "
      .. "carry on with other work or end your turn, and agy gives you the reply as the task's result in a new turn. "
      .. "Don't poll and don't send the task again.")
  end
  d = text.replace(d, "(Esc, the timeout)", "(Esc, stopping the background task, the timeout)")
  d = text.replace(d, "ending an a2a_send_task wait leaves", "ending an a2a_send_task wait, or stopping agy's background task for it, leaves")
  return d, schema and schema ~= "" and with_id(schema) or nil
end

harness {
  info = {
    short = "agy", binary = "agy", detail = "Google's coding agent", vendor = "Google",
    rank = 10, version = VERSION, min_version = MIN_VERSION, artifacts = artifacts(), prompt_flag = "-i", model_hint = "gemini-3.6-flash-low",
    models = { { id = "", label = "Default", detail = "the agy CLI's own default" } },
    -- agy models prints an ID and a name a line, with a tab between. Without
    -- a login it fails, saying to sign in.
    list_models = {
      args = { "models" },
      parse = function(out)
        local ms = {}
        for _, line in ipairs(text.lines(out or "")) do
          local id, name = text.cut(text.trim(line), "\t")
          id, name = text.trim(id), text.trim(name)
          if id ~= "" and not text.contains(id, " ") then ms[#ms + 1] = { id = id, label = first(name, id) } end
        end
        if #ms == 0 then return nil, err.new("agy listed no models: sign in by running agy once") end
        return ms
      end,
    },
    newest = newest,
    check = {
      key = "AIzaMadeUpForTheCheck000000000000000000", models = { "gemini-3-pro" },
      hosts = { "oauth2.googleapis.com" }, -- renews a refused sign-in
      args = { toolSummary = "mock" }, -- agy has its models give this with every call, and wants it
    },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "agy's Request Review: commands run in its own terminal sandbox (the workspace, no network) without asking, and it asks to run one outside it (every command asks where there's no sandbox); file access is the workspace; web and MCP tools ask, agentyard's excepted",
      allow = "Request Review, with the allow list as permissions.allow (agy's ask and deny rules still come first)",
      auto = "agy's Auto mode: it edits and runs commands in its own terminal sandbox without asking, a second model looks at a command that would leave it, and it asks before what can't be undone (where Auto mode isn't available it asks as by default)",
      skip = "--dangerously-skip-permissions: it asks for nothing",
    },
    -- Gemini CLI, which the user may have too, reads skills there.
    skills = { { id = "gemini", who = "Gemini CLI", dir = ".gemini", when_named = true } },
    tokens = { "agy", "antigravity", "antigravity-cli", ".gemini", "gemini", "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "AGENTYARD_AGY_TOKEN",
      "AGY_CLI_DISABLE_AUTO_UPDATE", "AGY_CLI_OSC7501", "AGENTYARD_AGY_LOGIN_FILE", KEY_HOST, "daily-cloudcode-pa.googleapis.com", "aicode.googleapis.com", "oauth2.googleapis.com", TOKEN_FILE, KEY_FILE,
      "antigravity.google/conversation_id", "mcp_agentyard_" },
  },

  install = install_it,
  configure = configure,
  render = render,
  has_conversation = has_conversation,

  auth = {
    key_file = KEY_FILE,
    modes = { "reuse", "api_key", "login" },
    swap_hosts = join({ KEY_HOST }, REUSE_HOSTS),
    pick = auth_mode,
    host = {
      sign_in = sign_in,
      in_agent = function()
        return { how = "Sign in with Google on the screen agy shows in its window: open the address it gives, then paste the code back." }
      end,
      own = function(state) return token_state(state) == "vm" end,
      refresh_for = { "reuse" },
      token = TOKEN_FILE,
      keychain = { service = "gemini", account = "antigravity" },
      env_file = "AGENTYARD_AGY_LOGIN_FILE",
      parse = parse,
      find = find,
      file = GEMINI_DIR .. "/" .. TOKEN,
      env_keys = { KEY },
      -- agy renews its token 5 minutes before it ends, so reading it again in
      -- this time finds the new one; if there's none, nobody runs agy on the
      -- host, and the user is told.
      margin = 10 * 60,
      fresh = 5 * 60,
      text = {
        reusing = "reusing the host agy login",
        renew = "renewed only while agy runs on the host",
        stale = "it expires soon and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents",
        stale_if_expired = true,
        no_reuse = "%w; or set auth: { agy: { mode: login } } to log in inside the agent, or an api_key",
        no_source = "%w: no agy source configured",
        keychain_hint = " (log in with agy on the host)",
        login = "login mode: nothing projected; log in once in the agent's window (agy shows its sign-in screen), and the login is kept in its state dir",
        notice = "the host agy login expires at %s and nothing has refreshed it: run agy on the host once, or set an api_key for always-on agy agents",
      },
      detail = { harness = "agy" },
    },
  },

  events = {
    waits = { "SessionStart" },
    hooks = HOOK_EVENTS, translate = translate, reply = reply, always = true,
    command = hook_command,
  },

  status = {
    osc_app = "antigravity",
    ready_by_status = true,
    blocks_alone = true,
    start_flash = 6, -- 1.6.x: blocked/auth before idle, about 7 ms with an API key and 1 to 3 s while it renews a Google login
    process = "antigravity",
    text = {
      waiting_for = "its first status",
      first_run = "agy is up but waiting for you: on this account it's usually its sign-in or first-run screens, answered once in its window",
      first_run_hint = "agentyard attach %s and finish it there; the agent is ready as soon as agy shows its prompt",
      resume_hint = "agy --conversation=<id>, the id agy printed when it exited",
      asks = "agy works in its Auto mode: a second model looks at commands that leave its own sandbox, and it asks you before what can't be undone",
      no_login_hint = "log in with agy on the host once (agentyard reuses that login), or set auth: { agy: { api_key: keychain:<service> } }",
      up_by_status = "the harness is up (by its own status: agy fires SessionStart only with the first prompt of a new conversation)",
      auth_blocked = "blocked: agy is at its sign-in screen (no login in its state dir yet)",
      auth_blocked_hint = "agentyard open %s and sign in once (the login is kept in its state dir); for always-on agents set auth: { agy: { api_key: keychain:<service> } }",
    },
  },

  context = {
    instructions_by_hook = true,
    brief = brief,
    own_sandbox = own_sandbox,
    tool_name = tool_name,
    tools = tool,
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own VM. "
      .. "Delegate changes in a peer's project with mcp_agentyard_a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call mcp_agentyard_a2a_reply once.",
    own_task_id = OWN_ID,
    background_notice = true, -- a long a2a_send_task is one of agy's background tasks
    -- agy sends no tool-call id, so the audit trail gets its conversation's.
    meta = "antigravity.google/conversation_id", id_prefix = "antigravity:",
    -- The workspace's own, which agy reads once the workspace is trusted.
    project_mcp = { { rel = ".agents/mcp_config.json", parse = function(b) return mcp.servers(b or "", "serverUrl", "url") end } },
    never_keys = { "\x03" }, -- twice, it quits agy
    interrupt = "\x1b",
  },

  ui = { sandbox_login = true },

  functions = {
    build = build,
    says = says,
    package = function(version, platform) return (build(version, platform) or {}).url end,
  },
}
