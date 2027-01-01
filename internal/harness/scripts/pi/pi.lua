-- pi (earendil-works/pi), for every isolation.
--
-- pi keeps everything in its agent dir, which agentyard points at <state>/pi with
-- PI_CODING_AGENT_DIR: the agent's state, and never the user's own ~/.pi/agent.
-- Before pi starts, render writes into it:
--
--   settings.json: quiet start, `pi update` made inert, and in a sandbox the
--     workspace trusted. Every other key is kept (pi saves the model you pick
--     there).
--   mcp.json: agentyard owns mcpServers: its own server with its tools declared
--     to the model ("exposure": "direct") and an hour's timeout (progress resets
--     it, and a waiting a2a_send_task sends progress), and the spec's servers.
--   extensions/agentyard.ts: extension.ts. pi has no hook commands, so it reports
--     pi's events as `agentyard guest hook --harness pi <event>`, adds the brief
--     to the conversation, and asks before tools run when the permissions say so.
--   AGENTS.md: the spec's instructions (pi reads its agent dir's for every folder).
--   auth.json (reuse and api_key): one entry, for the provider the agent uses,
--     whose key is a template that pi fills from the environment with the
--     sandbox's placeholder. No token is ever written. Every other provider's
--     entry, a login made in the pane, is kept.

connector {
  api = 6,
  version = 1,
  kind = "harness",
  name = "pi",
  title = "pi",
  about = "A minimal coding agent for many model providers",
  hosts = {
    -- its builds
    "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com",
    -- the providers
    "api.anthropic.com", "api.openai.com", "generativelanguage.googleapis.com", "openrouter.ai", "api.x.ai", "api.groq.com",
    "api.cerebras.ai", "api.mistral.ai", "api.deepseek.com", "api.fireworks.ai", "api.together.ai", "router.huggingface.co",
    "api.z.ai", "api.moonshot.ai", "api.kimi.com", "api.minimax.io", "integrate.api.nvidia.com", "ai-gateway.vercel.sh",
    "inference.baseten.co", "api.meta.ai",
    -- a sign-in inside the agent
    "platform.claude.com", "claude.ai", "auth.openai.com", "chatgpt.com",
  },
  reads = {
    files = {
      "~/.pi/agent/auth.json", "~/.pi/agent/settings.json",
      "$PI_CODING_AGENT_DIR/auth.json", "$PI_CODING_AGENT_DIR/settings.json",
    },
    -- The AWS ones only tell that pi would use Bedrock.
    env = { "PI_CODING_AGENT_DIR", "AWS_PROFILE", "AWS_ACCESS_KEY_ID" },
    keys = {
      "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY", "OPENAI_API_KEY", "GEMINI_API_KEY", "OPENROUTER_API_KEY",
      "XAI_API_KEY", "GROQ_API_KEY", "CEREBRAS_API_KEY", "MISTRAL_API_KEY", "DEEPSEEK_API_KEY", "FIREWORKS_API_KEY", "TOGETHER_API_KEY",
      "HF_TOKEN", "ZAI_API_KEY", "MOONSHOT_API_KEY", "KIMI_API_KEY", "MINIMAX_API_KEY", "NVIDIA_API_KEY", "AI_GATEWAY_API_KEY",
      "BASETEN_API_KEY", "META_API_KEY",
      -- of providers whose login isn't reused
      "AWS_BEARER_TOKEN_BEDROCK", "AZURE_OPENAI_API_KEY", "GOOGLE_CLOUD_API_KEY", "COPILOT_GITHUB_TOKEN", "CLOUDFLARE_API_KEY",
      "RADIUS_API_KEY", "OPENCODE_API_KEY", "ANT_LING_API_KEY",
    },
  },
}

-- The pinned pi, and the oldest agentyard runs (the extension events and the MCP
-- exposure it relies on were checked on it).
local VERSION, MIN_VERSION = "1.12.0", "1.10.0"

-- Each platform's build, under v<version>/ in release.
local release = "https://github.com/earendil-works/pi/releases/download/v"
local builds = {
  ["linux/amd64"] = "pi-linux-x64.tar.gz",
  ["linux/arm64"] = "pi-linux-arm64.tar.gz",
  ["darwin/arm64"] = "pi-darwin-arm64.tar.gz",
  ["darwin/amd64"] = "pi-darwin-x64.tar.gz",
  ["windows/amd64"] = "pi-windows-x64.zip",
  ["windows/arm64"] = "pi-windows-arm64.zip",
}

-- Their SHA-256, from each release's SHA256SUMS. It has no signature, so they're
-- pinned here.
local pins = {
  ["1.12.0"] = {
    ["linux/amd64"] = "993e539ef8b49a0b90e6ea2bf343521af1f340917e4bbeef66c30b71711a0966",
    ["linux/arm64"] = "5c3c02ebf6df79153b7dba9642b57f42868e00bc6439f43c258b80bb6ac270b7",
    ["darwin/arm64"] = "fbf4a8baf545d3f020c75f69bc4a4222ccad5c30a526c17d54716d7c7069f208",
    ["darwin/amd64"] = "9f80ba641a765dbc97279397f41b635e0a2888094fca70031c132852756e6bcb",
    ["windows/amd64"] = "e5a6085dabaeb534bf3893efab2976c56513dc14b61434e8e70c62af624950ee",
    ["windows/arm64"] = "db7358c9f332f7e722cc9fc5a28c399e9943cecac97562cb0a96e956890a29c1",
  },
  ["1.10.0"] = {
    ["linux/amd64"] = "9d3ab63c88f9974b74526b206592f50b2ef6e5858a5016d174a0234b28a6bd82",
    ["linux/arm64"] = "8a481b3a167f8442813e2263b1f6025a99480ac39b1d02f841b4627a8b2aaaba",
    ["darwin/arm64"] = "f62b267c3f5a47b5cf2c560f883b599f530be1729e5a33b4df4769e9b32b1f8f",
    ["darwin/amd64"] = "ef00212bb6347f81c9c0ab1fde4d07ba958ffb26078e07e6c6202ab1907fe4e6",
    ["windows/amd64"] = "ebfb395df6253aebf410f1efb27c8bc763d126b525f6a6b0adef6b952e5761cb",
    ["windows/arm64"] = "28cd1c08118f53f643067af6f10b035cfa23138613da4356f67543400ed6f527",
  },
}

local function build(version, platform)
  local sum = install.sum(pins, version, platform)
  if sum == "" or not builds[platform] then return nil, false end
  return { url = release .. version .. "/" .. builds[platform], name = builds[platform], sum = sum }, true
end

local function artifacts()
  local out = {}
  for v, sums in pairs(pins) do
    out[v] = {}
    for p in pairs(sums) do out[v][p] = build(v, p) or {} end
  end
  return out
end

---- Providers
--
-- Those whose keys pi sends to one fixed API host (its providers/<id>.ts), so a
-- key can be swapped in there, by pi's id. prefix is how a real key starts, for a
-- placeholder that looks like one. An api_key is for the provider of the spec's
-- model ("openai/gpt-5.5"), and the first when it names none.

local PROVIDERS = {
  { id = "anthropic", env = "ANTHROPIC_API_KEY", host = "api.anthropic.com", prefix = "sk-ant-api03-", label = "Anthropic" },
  { id = "openai", env = "OPENAI_API_KEY", host = "api.openai.com", prefix = "sk-", label = "OpenAI" },
  { id = "google", env = "GEMINI_API_KEY", host = "generativelanguage.googleapis.com", prefix = "AIza", label = "Google Gemini" },
  { id = "openrouter", env = "OPENROUTER_API_KEY", host = "openrouter.ai", prefix = "sk-or-", label = "OpenRouter" },
  { id = "xai", env = "XAI_API_KEY", host = "api.x.ai", prefix = "xai-", label = "xAI" },
  { id = "groq", env = "GROQ_API_KEY", host = "api.groq.com", prefix = "gsk_", label = "Groq" },
  { id = "cerebras", env = "CEREBRAS_API_KEY", host = "api.cerebras.ai", label = "Cerebras" },
  { id = "mistral", env = "MISTRAL_API_KEY", host = "api.mistral.ai", label = "Mistral" },
  { id = "deepseek", env = "DEEPSEEK_API_KEY", host = "api.deepseek.com", prefix = "sk-", label = "DeepSeek" },
  { id = "fireworks", env = "FIREWORKS_API_KEY", host = "api.fireworks.ai", label = "Fireworks" },
  { id = "together", env = "TOGETHER_API_KEY", host = "api.together.ai", label = "Together" },
  { id = "huggingface", env = "HF_TOKEN", host = "router.huggingface.co", prefix = "hf_", label = "Hugging Face" },
  { id = "zai", env = "ZAI_API_KEY", host = "api.z.ai", label = "Z.ai" },
  { id = "moonshotai", env = "MOONSHOT_API_KEY", host = "api.moonshot.ai", prefix = "sk-", label = "Moonshot" },
  { id = "kimi-coding", env = "KIMI_API_KEY", host = "api.kimi.com", label = "Kimi" },
  { id = "minimax", env = "MINIMAX_API_KEY", host = "api.minimax.io", label = "MiniMax" },
  { id = "nvidia", env = "NVIDIA_API_KEY", host = "integrate.api.nvidia.com", prefix = "nvapi-", label = "NVIDIA" },
  { id = "vercel-ai-gateway", env = "AI_GATEWAY_API_KEY", host = "ai-gateway.vercel.sh", label = "Vercel AI Gateway" },
  { id = "baseten", env = "BASETEN_API_KEY", host = "inference.baseten.co", label = "Baseten" },
  { id = "meta", env = "META_API_KEY", host = "api.meta.ai", label = "Meta" },
}
local ANTHROPIC = PROVIDERS[1]

local BY_ID, BY_ENV = {}, {}
for _, p in ipairs(PROVIDERS) do BY_ID[p.id], BY_ENV[p.env] = p, p end

-- each_of is a field of every provider.
local function each_of(field)
  local out = json.list {}
  for i, p in ipairs(PROVIDERS) do out[i] = p[field] end
  return out
end

-- pi's own order of providers for a default model.
local ORDER = {
  "amazon-bedrock", "ant-ling", "anthropic", "openai", "azure", "openai-codex", "radius", "nvidia", "deepseek", "google",
  "google-vertex", "google-ai-ultra", "github-copilot", "openrouter", "vercel-ai-gateway", "xai", "groq", "cerebras", "zai",
  "zai-coding-cn", "mistral", "minimax", "minimax-cn", "moonshotai", "moonshotai-cn", "huggingface", "fireworks", "together",
  "baseten", "opencode", "opencode-go", "kimi-coding", "meta", "cloudflare-workers-ai", "cloudflare-ai-gateway",
}

-- The variables pi reads a provider's key from when auth.json has none for it, in
-- its order, where that isn't the one above.
local ENV_OF = {
  anthropic = { "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN", "ANTHROPIC_API_KEY" },
  ["amazon-bedrock"] = { "AWS_BEARER_TOKEN_BEDROCK", "AWS_PROFILE", "AWS_ACCESS_KEY_ID" },
  azure = { "AZURE_OPENAI_API_KEY" },
  ["google-vertex"] = { "GOOGLE_CLOUD_API_KEY" },
  ["github-copilot"] = { "COPILOT_GITHUB_TOKEN" },
  ["cloudflare-workers-ai"] = { "CLOUDFLARE_API_KEY" },
  ["cloudflare-ai-gateway"] = { "CLOUDFLARE_API_KEY" },
  radius = { "RADIUS_API_KEY" },
  opencode = { "OPENCODE_API_KEY" },
  ["opencode-go"] = { "OPENCODE_API_KEY" },
  ["ant-ling"] = { "ANT_LING_API_KEY" },
}

-- Providers whose sign-in's access token pi sends as it sends a key: a bearer on
-- the provider's API host.
local OAUTH_AS_KEY = set { "openai", "openrouter" }

local function env_of(id)
  if ENV_OF[id] then return ENV_OF[id] end
  return BY_ID[id] and { BY_ID[id].env } or {}
end

-- provider_of is the provider an api_key is for.
local function provider_of(model)
  local id, _, named = text.cut(model, "/")
  return named and BY_ID[id] or ANTHROPIC
end

---- Names

local GUEST_DIR = "pi" -- its agent dir, in the agent's state
local HOME_ENV = "PI_CODING_AGENT_DIR"

-- Rendered files, relative to the agent dir.
local SETTINGS = "settings.json"
local MCP = "mcp.json"
local EXTENSION = "extensions/agentyard.ts"
local INSTRUCTIONS = "AGENTS.md"
local AUTH = "auth.json"
-- Where a login made in the pane goes when agentyard's entry for the same provider
-- replaces it, so switching modes never silently loses it.
local LOGIN_BACKUP = AUTH .. ".agentyard-login-backup"

-- Marks an AGENTS.md agentyard wrote.
local HEADER = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

-- pi stays off the network at startup (the version check, model catalogs, fd and
-- rg downloads), and reports its status (OSC 7501) even when it can't ask the
-- terminal.
local ENV = { "PI_OFFLINE=1", "PI_SKIP_VERSION_CHECK=1", "PI_PROGRAM_STATUS=1" }

local LOGIN_FILE = ".pi/agent/auth.json" -- under the user's home, on every OS
local TOKEN_FILE = "pi-access-token"     -- the host login's token, in the secrets folder
local KEY_FILE = ".pi-api-key"           -- an agent's API key, there

-- TOKEN has the reused login's placeholder, and auth.json's key is a template of
-- it. pi tells an Anthropic sign-in from a key by OAUTH, so the template has that
-- in front and the token file the token without it; pi then never refreshes it.
local TOKEN = "AGENTYARD_PI_TOKEN"
local OAUTH = "sk-ant-oat01-"

-- pi ends a request to an MCP server after its timeout, unless progress resets it:
-- as long as a2a_send_task waits at most.
local MCP_TIMEOUT = 3600

local CONTINUE = { "--continue" } -- the folder's newest conversation, or a new one
local PROMPT_FLAG = "--"          -- ends pi's options before the first prompt

local function config_dir(state) return path.join(state, GUEST_DIR) end
local function template(name) return "${" .. name .. "}" end
local function tool_name(tool) return "mcp__agentyard__" .. tool end
local function hook_command(exe, event) return exe .. " guest hook --harness pi " .. event end

---- Install

local function pinned(version) return { pins = "pi", name = "pi", version = version, artifact = later("build") } end

-- macOS and Linux (sh, $1 the version). The archive unpacks a pi/ folder, and the
-- program needs the files beside it.
local function host_script(version)
  return install.sh(pinned(version), path.to_slash(install.folder(version)), '"$d"', "download.tar.gz") .. [[
rm -rf "$d/pi"
tar -xzf "$t" -C "$d"
rm -f "$t"
chmod 755 "$d/pi/pi"
"$d/pi/pi" --version >/dev/null
]]
end

-- Windows: PowerShell, a script block the version is put after. The zip holds
-- pi.exe and the files beside it.
local function win_script(version)
  return install.powershell(pinned(version), path.join(install.folder(version), "pi"), true) .. [[
$zip = "$d.download.zip"
New-Item -ItemType Directory -Force -Path (Split-Path $d) | Out-Null
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $zip
if ((Get-FileHash -Algorithm $alg $zip).Hash.ToLower() -ne $sha) { Remove-Item $zip; throw 'the pi download does not match its checksum' }
if (Test-Path $d) { Remove-Item -Recurse -Force $d }
Expand-Archive -Path $zip -DestinationPath $d
Remove-Item $zip
Get-ChildItem -Recurse $d | Unblock-File
& (Join-Path $d 'pi.exe') --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "pi $v doesn't run" }
} ]]
end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local via = "the build from pi's GitHub release (checked against its published checksum)"
  return {
    layer = install.linux {
      title = "pi", binary = "pi", artifact = later("build"), program = "pi/pi", -- it needs the files beside it
      env = { "PI_OFFLINE=1", "PI_SKIP_VERSION_CHECK=1" },
    },
    -- pi finds files with fd (Debian names it fdfind, which pi takes), and would
    -- download it from github.com otherwise.
    packages = { "fd-find" },
    -- A pi the user has already is used instead only when it's on this version's
    -- release line.
    host = {
      version = version,
      script = host_script(version),
      win_script = win_script(version),
      via = via, win_via = via,
      ["local"] = path.join(install.folder(version), "pi"),
      link = "pi",
      same_line = true,
      sign_in = "agents reuse this account's pi login (pi auth login <provider>, once), or set auth: { pi: { api_key: keychain:<service> } }",
      download = path.join(install.folder(version), "*download*"), -- the scripts download to download*, or <name>.download
      package = later("package", version),
    },
  }
end

---- The agent's own auth.json
--
-- One entry per provider, {"type": "oauth", access, refresh, expires} or {"type":
-- "api_key", key}.

local ENTRY = json.shape { type = "string", access = "secret", key = "secret", expires = "integer" }
-- What each reader asks for: a wrong type elsewhere is no matter to it.
local ENTRY_KEY = json.shape { type = "string", key = "secret" }
local ENTRY_SIGN_IN = json.shape { type = "string", access = "secret", expires = "integer" }
local ENTRIES = json.shape { ["*"] = { type = "string", key = "secret" } }
local RAW = json.shape { ["*"] = "raw" }

local function empty(s) return s == nil or s:is("") end

-- ours: an entry is agentyard's, whose key is one of its templates.
local function ours(e)
  if e.type ~= "api_key" or not e.key then return false end
  return e.key:contains("${AGENTYARD_PI_TOKEN}") or BY_ENV[e.key:variable() or ""] ~= nil
end

-- auth_state is "own" when the agent has a login made in its pane, "ours" when it
-- has only agentyard's entry, or "none".
local function auth_state(state)
  local f = path.join(config_dir(state), AUTH)
  local is = files.look(f)
  if not is or is.kind ~= "file" or is.size > 1 << 20 then return "none" end
  local b = try(files.read, f)
  if not b then return "none" end
  local v, e = json.read(b, ENTRIES)
  if e then return "none" end
  local st = "none"
  for _, entry in pairs(v or {}) do
    if ours(entry) then
      st = "ours"
    elseif first(entry.type) ~= "" then
      return "own"
    end
  end
  return st
end

-- auth_mode is pi's auth mode, with a note when it was picked by default. A
-- default is sticky: a login made in the pane keeps login, agentyard's reuse
-- entry keeps reuse, and only a first start asks whether the host has a login.
local function auth_mode(auth, state)
  if not auth.default then return auth.mode, "" end
  local is = auth_state(state)
  if is == "own" then return "login", "default: the agent's own pi login (made in its window) is kept" end
  if is == "ours" then return "reuse", "default: reusing the host's pi Anthropic login, as at the first start" end
  if auth.host_login and auth.host_login() then
    return "reuse", "default: the host's pi has a fresh Anthropic login, so it's reused (pi bills a Claude subscription used this way as extra usage)"
  end
  return "login", "default: no fresh pi login on the host: a start asks whether to sign in on its machine or for this agent only; or set auth: { pi: { api_key: keychain:<service> } }"
end

---- The host's logins
--
-- From pi 1.10.0's packages/ai/src/auth, env-api-keys.ts, and the coding agent's
-- auth-storage.ts and model-resolver.ts:
--
--   - its agent dir is $PI_CODING_AGENT_DIR, else ~/.pi/agent, on every OS, and
--     auth.json there holds one entry per provider, where a key "!command" is what
--     the command prints and "$VAR" or "${VAR}" the environment's;
--   - a provider's stored entry comes before its variables;
--   - the provider is settings.json's defaultProvider when it has a login, else
--     the first with one in pi's own order.
--
-- The login reused is that provider's: its sign-in or key, as a key the agent's
-- auth.json reads from the placeholder. A provider that signs its requests
-- (Bedrock, Vertex), sends them to the user's own resource (Azure, Cloudflare) or
-- needs a token exchange or a proof the placeholder can't stand in for (Copilot,
-- ChatGPT's Codex, Google AI Ultra) isn't reused. The refresh token is never
-- asked for.

-- not_reusable gives an error, and true for it.
local function not_reusable(id, why)
  return nil, err.not_reusable("the host pi login can't be reused: the host pi uses " .. id .. ", which " .. why
    .. ": set auth: { pi: { api_key: <ref> } } with a key for a provider agentyard knows (" .. table.concat(each_of("id"), ", ") .. "), or mode: login"), true
end

-- anthropic_token is an Anthropic sign-in's token without OAUTH, which the
-- agent's key template adds back.
local function anthropic_token(token)
  if empty(token) then return nil, err.no_login("no access token in pi's Anthropic login") end
  local rest, is = token:cut("sk-ant-oat01-")
  if not is or rest:is("") then
    return nil, err.new("pi's Anthropic access token doesn't start " .. OAUTH .. ", the shape agentyard knows; refusing it")
  end
  return rest
end

-- anthropic_login is its sign-in, with what else there is to say of it, which a
-- token that's refused has too.
local function anthropic_login(token, l)
  local rest, e = anthropic_token(token)
  l.access_token = rest
  return l, e
end

-- kind_shown is an entry's type in a sentence.
local function kind_shown(t) return text.quote(is_sealed(t) and "hidden" or t or "") end

-- from_entry is the login an auth.json entry holds.
local function from_entry(h, id, raw, at)
  local e, wrong = json.read(raw, ENTRY)
  if wrong then return nil, err.new("the host pi " .. id .. " login isn't the expected JSON: " .. err.text(wrong)) end
  e = e or {}
  local p, from = BY_ID[id], "its " .. id .. " entry in " .. at
  if e.type == "oauth" then
    local expires = e.expires or 0
    if p == ANTHROPIC then
      if expires > 0 and expires - time.unix() * 1000 < 45 * 60 * 1000 then
        -- Refreshed in place under pi's own lock, as pi itself does before a
        -- request.
        h.renew()
        local b = try(h.read, at)
        local all, e2 = json.read(b or "", RAW)
        for k, kind in pairs { access = "secret", expires = "integer" } do -- what's there, of each that's well
          local new, e3 = json.read(not e2 and all and all[id] or "", { [k] = kind })
          if new and not e3 and new[k] then e[k] = new[k] end
        end
      end
      return anthropic_login(e.access, { expires_at = e.expires or 0, from = from, auth_method = id })
    elseif OAUTH_AS_KEY[id] then
      if empty(e.access) then return nil, err.no_login("no access token in pi's " .. id .. " login") end
      if expires > 1 << 52 then expires = 0 end -- a key that never expires (OpenRouter's)
      return { access_token = e.access, kind = "api_key", expires_at = expires, from = from, auth_method = id }
    end
    return not_reusable(id .. "'s sign-in", "needs a token exchange or a proof agentyard's placeholder can't stand in for")
  elseif e.type == "api_key" then
    if not p then return not_reusable(id, "sends to a host agentyard doesn't swap keys for") end
    if not e.key then return nil, err.no_login("pi's " .. id .. " key is empty") end
    local key, failed = try(h.value, e.key, "$!")
    if failed then
      return nil, err.new("the host pi " .. id .. " key (" .. at .. "): its command failed: " .. err.text(failed))
    end
    key = key:trim()
    if key:is("") then return nil, err.no_login("pi's " .. id .. " key is empty") end
    if p == ANTHROPIC and key:contains("sk-ant-oat") then -- pi sends it as a sign-in
      return anthropic_login(key, { from = from, auth_method = id })
    end
    return { access_token = key, kind = "api_key", from = from, auth_method = id }
  end
  return nil, err.no_login("pi's " .. id .. " entry is " .. kind_shown(e.type) .. ", not a login")
end

-- from_env is the login a provider's variables hold.
local function from_env(h, id)
  local p = BY_ID[id]
  if not p then return not_reusable(id, "signs its requests or sends them to your own resource") end
  for _, k in ipairs(env_of(id)) do
    local v = h.env(k)
    if v and not v:blank() then
      v = v:trim()
      local l = { from = k .. " in " .. env_place(h.os), env = k, auth_method = id }
      if k ~= "ANTHROPIC_AUTH_TOKEN" and p == ANTHROPIC and v:contains("sk-ant-oat") then return anthropic_login(v, l) end
      l.access_token, l.kind = v, k == "ANTHROPIC_AUTH_TOKEN" and "bearer" or "api_key"
      return l
    end
  end
  return nil, err.no_login("no " .. id .. " key")
end

-- key_envs are the variables a provider's key is looked for in.
local function key_envs()
  local out, seen = {}, {}
  for _, id in ipairs(ORDER) do
    for _, k in ipairs(env_of(id)) do
      if not seen[k] then seen[k], out[#out + 1] = true, k end
    end
  end
  return out
end

-- find_login is the login the host pi would use.
local function find_login(h)
  local dir = first(h.env(HOME_ENV), path.join(h.home, ".pi", "agent"))
  local at = path.join(dir, AUTH)
  local stored = {}
  local b = try(h.read, at)
  if b then
    local all, e = json.read(b:trim(), RAW)
    if e then return nil, err.new("the host pi login file isn't JSON: " .. err.text(e)) end
    stored = all or {}
  end
  b = try(h.read, path.join(dir, SETTINGS))
  local default = plain((b and json.read(b, { defaultProvider = "string" }) or {}).defaultProvider)
  local function has_login(id)
    if stored[id] then return true end
    for _, k in ipairs(env_of(id)) do
      if first(h.env(k)) ~= "" then return true end
    end
    return false
  end
  -- One agentyard can't give an agent is passed over for the next it can; with no
  -- other, it's what the error is about.
  local cant
  for _, id in ipairs(join(default and default ~= "" and { default } or {}, ORDER)) do
    if has_login(id) then
      local l, e, passed
      if stored[id] then l, e, passed = from_entry(h, id, stored[id], at) else l, e, passed = from_env(h, id) end
      if not passed then return l, e end
      cant = cant or e
    end
  end
  if cant then return nil, cant end
  return nil, err.nowhere(err.no_login("pi has no login on this machine (" .. at .. ", or a provider's key in your login shell): pi auth login anthropic"),
    place.file(at), place.env(table.unpack(key_envs())))
end

-- parse_login reads an auth.json that was named, for its Anthropic sign-in.
local function parse_login(b)
  local all, e = json.read(b:trim(), RAW)
  if e then return nil, err.new("the host pi login file isn't JSON: " .. err.text(e)) end
  local raw = (all or {})[ANTHROPIC.id]
  if not raw then return nil, err.no_login("pi has no Anthropic login (pi auth login anthropic)") end
  local v
  v, e = json.read(raw, ENTRY_SIGN_IN)
  if e then return nil, err.new("the host pi Anthropic login isn't the expected JSON: " .. err.text(e)) end
  v = v or {}
  if v.type ~= "oauth" then
    return nil, err.no_login("pi's Anthropic entry is " .. kind_shown(v.type) .. ", not a login (an API key in pi's auth.json isn't reused: name it as auth: { pi: { api_key: … } })")
  end
  local token
  token, e = anthropic_token(v.access)
  if e then return nil, e end
  return { access_token = token, expires_at = v.expires }
end

---- Configure

-- host_login is the provider and the kind of the login the host pi uses, as the
-- daemon last found it (Anthropic's sign-in when unknown).
local function host_login(auth)
  if auth.host_meta then
    local m, ok = auth.host_meta()
    if ok and BY_ID[m.auth_method] then return BY_ID[m.auth_method], m.kind end
  end
  return ANTHROPIC, ""
end

local KINDS = { api_key = "API key", bearer = "bearer token" } -- "": a sign-in

-- credential is the secret binding for mode (none for login): smolvm's in a VM,
-- the daemon's swap proxy elsewhere.
local function credential(inp, mode)
  local vm = inp.isolation == "vm"
  local swaps = vm and "smolvm swaps in the " or "the daemon's swap proxy swaps in the "
  local function secret(name) return path.join(inp.home, "secrets", name) end
  local c
  if mode == "api_key" then
    if inp.auth.api_key == "" then return json.list {} end
    local p = provider_of(inp.model)
    c = {
      env = p.env, binding = p.id, hosts = { p.host }, prefix = p.prefix,
      source = inp.auth.api_key .. " (from mesh.yaml auth)",
      file = secret(inp.name .. KEY_FILE),
      in_vm = "a placeholder; " .. swaps .. p.label .. " key on requests to " .. p.host,
    }
  elseif mode == "reuse" then
    local p, kind = host_login(inp.auth)
    c = { env = TOKEN, binding = "pi", hosts = { p.host }, host_login = true, file = secret(TOKEN_FILE) }
    if kind == "" then
      c.hosts = { ANTHROPIC.host }
      c.source = "the host's pi Anthropic login (" .. LOGIN_FILE .. "): access token only, never the refresh token; renewed on the host"
      c.in_vm = "a placeholder (auth.json's anthropic key is " .. OAUTH .. template(TOKEN) .. "); " .. swaps .. "token on requests to " .. ANTHROPIC.host
    else
      c.source = "the host pi's " .. p.label .. " " .. (KINDS[kind] or "sign-in") .. " (its auth.json, or your login shell's " .. p.env .. "): re-read from the host at every start"
      if kind == "bearer" then
        c.env = "ANTHROPIC_AUTH_TOKEN"
        c.in_vm = "a placeholder (ANTHROPIC_AUTH_TOKEN); " .. swaps .. "token on requests to " .. p.host
      else
        c.prefix = p.prefix
        c.in_vm = "a placeholder (auth.json's " .. p.id .. " key is " .. template(TOKEN) .. "); " .. swaps .. "key on requests to " .. p.host
      end
    end
  else
    return json.list {}
  end
  if vm then c.prefix = nil else c.in_env_file = true end
  return { c }
end

-- egress is pi's own hosts for mode. In login mode it's the agent's own sign-in,
-- made in the pane, for Anthropic (Claude Pro/Max) or ChatGPT: another provider's
-- needs its hosts in the spec's egress. pi.dev (its version check and model
-- catalogs) and github.com (its fd and rg downloads) are never among them.
local function egress(inp, mode)
  if mode == "api_key" then return { provider_of(inp.model).host } end
  if mode == "reuse" then return { (host_login(inp.auth)).host } end
  return { ANTHROPIC.host, "platform.claude.com", "claude.ai", "api.openai.com", "auth.openai.com", "chatgpt.com" }
end

-- has_conversation: pi's agent dir holds a session for workdir, so --continue has
-- something to continue.
local function session_dir(cwd)
  if re.match([=[^[/\\]]=], cwd) then cwd = cwd:sub(2) end -- golua's gsub takes a "^" to be true at every place
  return "--" .. re.replace([=[[/\\:]]=], cwd, "-") .. "--"
end
local function has_conversation(state, workdir)
  return #files.glob(path.join(config_dir(state), "sessions", session_dir(workdir), "*.jsonl")) > 0
end

-- launch has the envelope as the first prompt of an interactive session, never
-- with -p.
local function launch(inp, continues)
  local unisolated = inp.isolation == "none"
  local argv = { unisolated and first(inp.host_binary, "pi") or "pi" }
  if inp.model ~= "" then argv = join(argv, { "--model", inp.model }) end
  if continues then argv = join(argv, CONTINUE) end
  return {
    argv = join(argv, { PROMPT_FLAG, "<envelope>" }), continue = CONTINUE, prompt_flag = PROMPT_FLAG,
    -- What a login shell may not change for an unisolated pi: its agent dir, its
    -- credentials' variables, and staying offline at startup.
    keep = unisolated and join({ HOME_ENV, TOKEN, "PI_OFFLINE", "PI_SKIP_VERSION_CHECK", "PI_PROGRAM_STATUS", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN" }, each_of("env")) or nil,
  }
end

-- servers are mcp.json. pi declares a server's tools to the model only when it's
-- exposed directly: the default leaves them to codemode scripts.
local function servers(inp)
  local ay = inp.agentyard
  local out = {
    [ay.name] = {
      command = ay.command[1], args = from(ay.command, 2), env = { AGENTYARD_HARNESS = "pi" }, exposure = "direct", timeout = MCP_TIMEOUT,
      description = "agentyard: your peer agents and a2a tasks",
    },
  }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      out[m.name] = { url = m.url, exposure = "direct" }
    else
      out[m.name] = { command = m.command[1], args = from(m.command, 2), exposure = "direct", env = m.env and next(m.env) and m.env or nil }
    end
  end
  return json.file { mcpServers = out }
end

-- auth_entry is agentyard's entry in auth.json for mode, its provider, its key,
-- and what it's for (nil: none).
local function auth_entry(inp, mode)
  local p, key, about
  if mode == "reuse" then
    local kind
    p, kind = host_login(inp.auth)
    if kind == "bearer" then return nil end -- pi reads it from ANTHROPIC_AUTH_TOKEN alone
    if kind == "api_key" then
      key, about = template(TOKEN), p.id .. ": " .. template(TOKEN) .. ", the placeholder of the host pi's key, from the environment"
    else
      p, key = ANTHROPIC, OAUTH .. template(TOKEN)
      about = "anthropic: " .. key .. ", the placeholder from the environment (no token, no refresh token)"
    end
  elseif mode == "api_key" and inp.auth.api_key ~= "" then
    p = provider_of(inp.model)
    key = template(p.env)
    about = p.id .. ": " .. key .. ", the placeholder from the environment (a stored login would beat the variable)"
  else
    return nil
  end
  return json.file { [p.id] = { type = "api_key", key = key } }, about
end

local function planned_files(inp, dir, mode)
  -- Unisolated, the host writes them as they are; in a sandbox render merges them
  -- into what pi keeps there.
  local unisolated = inp.isolation == "none"
  local function merge(how) return unisolated and "replace" or how end

  local settings = {
    quietStartup = true, collapseChangelog = true,
    selfUpdateCommand = { "true" }, -- a `pi update` typed into the pane does nothing: the pin stays
  }
  local about = "merged: quiet start, pi update made inert"
  if not unisolated then
    -- The sandbox's workspace is the project: its .pi/ settings, MCP servers and
    -- extensions load without a trust prompt. Unisolated, pi asks (a repo's
    -- extension would run on the host).
    settings.defaultProjectTrust = "always"
    about = about .. ", the workspace trusted"
  end

  local asks = inp.permissions.mode ~= "skip"
  local auto = inp.permissions.mode == "auto"
  local allow = inp.permissions.mode == "allow" and inp.permissions.allow or json.list {}
  local extension = text.fill(asset("extension.ts"), {
    __AGENTYARD__ = json.encode(inp.agentyard.command[1]), __ASK__ = json.encode(asks), __AUTO__ = json.encode(auto), __ALLOW__ = json.encode(allow),
  })

  local out = {
    { rel = SETTINGS, merge = merge("keys"), purpose = about, content = json.file(settings) },
    { rel = MCP, merge = merge("keys"), content = servers(inp),
      purpose = "MCP servers: agentyard (its tools declared to the model, progress resets the hour's timeout) and the spec's" },
    { rel = EXTENSION, merge = merge("owned"), content = extension,
      purpose = "agentyard's extension: pi's events to agentyard, the brief into the conversation"
        .. (auto and ", and a question before it changes a file outside the project (pi has no permission prompts)"
          or asks and ", and a question before each tool that writes or runs (pi has no permission prompts)" or "") },
  }
  if inp.instructions ~= "" then
    table.insert(out, { rel = INSTRUCTIONS, merge = merge("owned"), content = HEADER .. inp.instructions,
      purpose = "the spec's instructions (pi reads its agent dir's AGENTS.md in every folder; the repo's own is still read)" })
  end
  local entry, what = auth_entry(inp, mode)
  if entry then
    table.insert(out, { rel = AUTH, merge = merge("keys"), content = entry, purpose = what .. (unisolated and "" or "; other providers' logins are kept") })
  end
  for _, f in ipairs(out) do f.path = path.join(dir, path.from_slash(f.rel)) end
  return out
end

local function configure(inp)
  local unisolated = inp.isolation == "none"
  local dir = config_dir(inp.state_dir)
  local home = unisolated and dir or inp.guest_state .. "/" .. GUEST_DIR -- where pi sees it
  local mode, note = auth_mode(inp.auth, inp.state_dir)
  if unisolated and inp.auth.mode == "api_key" and inp.auth.api_key == "" then mode = "login" end

  local c = {
    home = { host = dir, guest = home },
    env = join({ HOME_ENV .. "=" .. home, "AGENTYARD_HARNESS=pi" }, ENV),
    auth_mode = mode, auth_note = note,
    credentials = credential(inp, mode),
    egress = not unisolated and egress(inp, mode) or nil,
    files = planned_files(inp, dir, mode),
  }
  if mode == "reuse" then
    local id, _, named = text.cut(inp.model, "/")
    local p = host_login(inp.auth)
    if named and p.id ~= id then
      c.warnings = { "the host pi's login is for " .. p.id .. ", and the model " .. inp.model .. " is " .. id .. "'s, so it can't start: set the model to one of "
        .. p.id .. "'s, or auth: { pi: { api_key: <ref> } } with a " .. id .. " key" }
    end
  end
  c.continues = inp.session == "resume" and has_conversation(inp.state_dir, inp.workdir) and (inp.has_conversation or unisolated)
  c.launch = launch(inp, c.continues)
  return c
end

---- Render, in a sandbox. Nothing secret is written.

-- planned is a planned file's object.
local function planned(f)
  local v, e = try(json.object, f.content)
  if v == nil then error(err.new("planned " .. f.rel .. " isn't a JSON object: " .. (e and err.text(e) or "<nil>"))) end
  return v
end

-- entries are those of auth.json, each as it stands there. A file that's broken
-- has none: pi rewrites it anyway.
local function entries(b)
  local v, e = json.read(b or "", RAW)
  return not e and v or {}
end

-- write_entries writes them as they were.
local function write_entries(home, rel, all)
  local out = {}
  for id, raw in pairs(all) do out[id] = json.raw(raw) end
  home.write_json(rel, out)
end

-- write_auth puts agentyard's entry (f; nil in login mode) into auth.json, taking
-- out any other entry of agentyard's from an earlier mode and keeping every login
-- made in the pane. One of the same provider is replaced, as a stored login would
-- beat the placeholder, and moved aside.
local function write_auth(home, f)
  local all, changed = entries(home.read(AUTH)), false
  for _, id in ipairs(keys(all)) do
    local e, wrong = json.read(all[id], ENTRY_KEY)
    if not wrong and e and ours(e) then all[id], changed = nil, true end
  end
  if f then
    local mine, e = json.read(f.content, RAW)
    if e then error(err.new("planned " .. AUTH .. " isn't a JSON object: " .. err.text(e))) end
    local aside
    for id in pairs(mine or {}) do
      if all[id] then
        aside = aside or entries(home.read(LOGIN_BACKUP))
        aside[id] = all[id]
      end
    end
    if aside then
      local _, failed = try(write_entries, home, LOGIN_BACKUP, aside)
      if failed then error(err.wrap(failed, "moving the agent's own pi login aside: " .. err.text(failed))) end
    end
    for id, raw in pairs(mine or {}) do all[id] = raw end
    changed = true
  end
  if changed then write_entries(home, AUTH, all) end
end

local function write_instructions(home, f)
  if f and not empty(f.content) then
    home.write(INSTRUCTIONS, f.content)
    return
  end
  local b = home.read(INSTRUCTIONS)
  if b and b:starts("<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n") then
    home.remove(INSTRUCTIONS) -- agentyard's own, gone with the spec's
  end
end

local function render(home, list)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  for _, name in ipairs { SETTINGS, MCP, EXTENSION } do
    if not of[name] then error(err.new("the plan renders no pi " .. name .. " (harness pi)")) end
  end
  home.folder("extensions")

  local settings = planned(of[SETTINGS])
  local cur = home.json(SETTINGS)
  for k, v in pairs(settings) do cur[k] = v end
  home.write_json(SETTINGS, cur)

  local mcp = planned(of[MCP]).mcpServers
  if not is_object(mcp) then error(err.new("planned " .. MCP .. " has no mcpServers object")) end
  cur = home.json(MCP)
  cur.mcpServers = mcp
  home.write_json(MCP, cur)

  home.write(EXTENSION, of[EXTENSION].content)
  write_instructions(home, of[INSTRUCTIONS])
  write_auth(home, of[AUTH])
end

---- Events
--
-- What extension.ts reports. agent_settled, not agent_end, is the end of a turn:
-- pi may still retry, compact or take a queued follow-up after agent_end.

local HOOKS = {
  "session_start", "input", "agent_start", "tool_execution_start", "tool_execution_end",
  "ui_prompt_start", "ui_prompt_end", "agent_settled", "session_compact", "session_shutdown",
}

local HOOK = json.shape {
  hook_event_name = "string", reason = "string", text = "string", source = "string", toolName = "string", isError = "boolean",
  nested = "boolean", kind = "string", aborted = "boolean", outcome = "string", error = "string", streaming = "string",
}

-- sentence is pi's error without the JSON it quotes the provider's answer in:
-- `402 {"error":{"message":"No credit"}}` is "402 No credit".
local ANSWER = json.shape { message = "string", error = { message = "string" } }
local function sentence(s)
  local i = s:find("{", 1, true)
  if not i then return s end
  local o, e = json.read(s:sub(i), ANSWER)
  if e or not o then return s end
  local said = first(o.error and o.error.message, o.message)
  return said ~= "" and s:sub(1, i - 1) .. said or s
end

local STARTS = { resume = "resume", fork = "resume", new = "clear" }

local EVENTS = {
  session_start = function(ev) ev.kind, ev.source = "session_start", STARTS[ev.reason] or "startup" end,
  input = function(ev, v) ev.kind, ev.prompt = "prompt", v.text end,
  agent_start = function(ev) ev.kind = "busy" end,
  tool_execution_start = function(ev, v) ev.kind, ev.subagent = "tool_start", v.nested end,
  tool_execution_end = function(ev, v)
    ev.kind, ev.subagent = "tool_end", v.nested
    if v.isError then ev.error = "the tool failed" end
  end,
  ui_prompt_start = function(ev, v) ev.kind = v.kind == "confirm" and "permission" or "question" end,
  ui_prompt_end = function(ev) ev.kind = "permission_answered" end,
  agent_settled = function(ev, v)
    if v.aborted or v.outcome == "aborted" then -- Esc
      ev.kind = "interrupted"
    elseif v.outcome == "error" then
      ev.kind, ev.error = "error", sentence(v.error or "")
    else
      ev.kind = "turn_end"
    end
  end,
  session_compact = function(ev) ev.kind, ev.manual, ev.done = "compact", ev.reason == "manual", true end,
  -- quit is the user's; otherwise a new session follows.
  session_shutdown = function(ev)
    ev.kind, ev.user_exit, ev.continues = "session_end", ev.reason == "quit", ev.reason ~= "" and ev.reason ~= "quit"
  end,
}

local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  event = first(event, v.hook_event_name)
  if event == "" then return "", raw, nil end
  local ev = { kind = "other", name = event, tool = v.toolName, reason = v.reason or "" }
  if EVENTS[event] then EVENTS[event](ev, v) end
  return event, raw, { ev }
end

-- reply is the brief, at the start and with a prompt when the peers changed: the
-- extension adds it to the conversation with the next prompt.
local function reply(event, brief)
  if event == "session_start" or event == "input" then return brief end
  return ""
end

---- Context

-- tool puts a tool's description in pi's terms: it keeps the call open, however
-- long.
local function tool(name, d, schema)
  if name == "a2a_send_task" then
    d = text.replace_span(d, "However long the peer takes", "\n\n",
      "The call stays open until the peer replies (up to the timeout), however long that takes; pi shows it as a running tool, and Esc ends the wait.")
  end
  return d, schema ~= "" and schema or nil
end

local function tokens()
  return { "pi", ".pi", HOME_ENV, "PI_OFFLINE", "PI_SKIP_VERSION_CHECK", "PI_PROGRAM_STATUS", "PI_SELF_UPDATE_COMMAND", TOKEN, "AGENTYARD_PI_LOGIN_FILE",
    TOKEN_FILE, KEY_FILE, "pi.dev", "earendil-works", "mcp__agentyard__", "agentyard-brief" }
end

local function picks()
  local out = {}
  for i, p in ipairs(PROVIDERS) do out[i] = { id = p.id, label = p.label } end
  return out
end

harness {
  info = {
    short = "pi", binary = "pi", detail = "a minimal coding agent for many model providers", vendor = "Earendil Works",
    rank = 30, version = VERSION, min_version = MIN_VERSION, artifacts = artifacts(), prompt_flag = PROMPT_FLAG, model_hint = "anthropic/claude-sonnet-5-5",
    models = {
      { id = "", label = "Default", detail = "pi's own default (the model in its settings, else its provider's)" },
      { id = "anthropic/claude-opus-5-5", label = "Claude Opus 5.5", detail = "Anthropic" },
      { id = "anthropic/claude-sonnet-5-5", label = "Claude Sonnet 5.5", detail = "Anthropic" },
      { id = "anthropic/claude-haiku-5-5", label = "Claude Haiku 5.5", detail = "Anthropic" },
    },
    newest = function(get) return install.github(get, "earendil-works/pi", "v", builds) end,
    release = function(get, version) return install.github(get, "earendil-works/pi", "v", builds, version) end,
    check = { key = "sk-ant-api03-made-up-for-the-check-0000000000000000000000000000AA", model = "anthropic/claude-sonnet-5-5" },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "pi has no permission prompts, so agentyard's extension asks before each tool that writes or runs; reads and agentyard's tools don't ask",
      allow = "the default, except the tools the allow list names, which run without asking",
      auto = "pi works without asking, and agentyard's extension asks before it edits a file outside the project's folder (its commands don't ask)",
      skip = "no questions: pi runs every tool",
    },
    home_vars = { HOME_ENV },
    skills = { { id = "agents", who = "pi", dir = ".agents", signs = { ".pi" } } },
    tokens = tokens(),
  },

  install = install_it,
  configure = configure,
  render = render,
  has_conversation = has_conversation,

  auth = {
    key_file = KEY_FILE,
    key_hint = "keychain:anthropic-key",
    modes = { "reuse", "api_key", "login" },
    swap_hosts = each_of("host"),
    pick = auth_mode,
    host = {
      -- An account's sign-in, or a key it asks for.
      sign_in = function()
        return { args = { "auth", "login" }, remote_args = { "auth", "login", "--no-browser" }, adds = true, pick = picks(),
          ["then"] = "Finish in the browser it opens, or paste the key it asks for." }
      end,
      in_agent = function(isolation)
        local how = "Type /login in its window and choose the provider."
        if isolation ~= "none" then
          how = how .. " Its sandbox reaches Claude's and ChatGPT's sign-in: any other provider's hosts go in its egress first."
        end
        return { how = how }
      end,
      own = function(state) return auth_state(state) == "own" end,
      refresh_for = { "reuse" },
      token = TOKEN_FILE,
      file = path.from_slash(LOGIN_FILE),
      env_file = "AGENTYARD_PI_LOGIN_FILE",
      parse = parse_login,
      find = find_login,
      -- Refreshes the login in place, under pi's own lock on its auth.json, when
      -- it has less than 45 minutes left: what pi itself does before a request.
      renew = { "pi", "auth", "print-bearer-token", "--provider", "anthropic", "--min-expiry", "45m" },
      margin = 30 * 60,
      fresh = 5 * 60,
      text = {
        reusing = "reusing the host pi login",
        renew = "renewed on the host with pi auth print-bearer-token (under pi's own lock), or whenever you use pi there",
        stale = "it expires soon and couldn't be renewed: run pi on the host once (or pi auth login anthropic), or set an api_key",
        no_reuse = "%w; or set auth: { pi: { mode: login } } to log in inside the agent, or an api_key",
        no_source = "%w: no pi login source configured",
        file_hint = " (log in with pi on the host: pi auth login anthropic)",
        login = "login mode: nothing projected; log in once in the agent's window (/login in pi), and the login is kept in its state dir",
        notice = "the host pi Anthropic login expires at %s and couldn't be renewed: run pi on the host once, or set an api_key",
      },
      detail = { harness = "pi" },
    },
  },

  events = { hooks = HOOKS, translate = translate, reply = reply, waits = { "session_start" }, command = hook_command },

  status = {
    osc_app = "pi",
    blocks_alone = true, -- its dialogs (the trust selector, /login, a picker) fire no event; its status says blocked
    process = "pi",
    text = {
      waiting_for = "its session_start event (from agentyard's extension)",
      first_run = "pi is up but waiting for you: on this account it's usually its project trust question or a sign-in, answered once in its window",
      first_run_hint = "agentyard attach %s and answer it there; the agent is ready as soon as pi shows its input box",
      resume_hint = "pi --resume (a picker), or pi --session <id>",
      asks = "pi works without asking, and asks (through agentyard's extension) before it edits a file outside the project's folder",
      no_login_hint = "log in with pi on the host once (pi auth login anthropic; agentyard reuses that login), or set auth: { pi: { api_key: keychain:<service> } }",
      auth_blocked = "blocked: pi is at a sign-in screen",
      auth_blocked_hint = "agentyard open %s and sign in once (/login; the login is kept in its state dir); or set auth: { pi: { api_key: keychain:<service> } }",
    },
  },

  context = {
    tool_name = tool_name,
    tools = tool,
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own VM. "
      .. "Delegate changes in a peer's project with a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call a2a_reply once.",
    -- The project's own, which pi reads once the project is trusted.
    project_mcp = { { rel = ".pi/mcp.json", parse = function(b) return mcp.servers(b, "url") end } },
    -- Ctrl-C twice quits pi; Esc interrupts its turn.
    never_keys = { "\x03" },
    interrupt = "\x1b",
  },

  ui = { login_file = LOGIN_FILE, sandbox_login = true },

  functions = {
    build = build,
    package = function(version, platform) return (build(version, platform) or {}).url end,
  },
}
