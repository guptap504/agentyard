-- OpenCode, for every isolation, in its v2 rewrite: native v2 config keys only.
--
-- OpenCode keeps its config in OPENCODE_CONFIG_DIR (or ~/.config/opencode with
-- OPENCODE_CONFIG layered on top) and its data (one SQLite database,
-- opencode.db, with its sessions and saved logins) and state under the XDG
-- roots. agentyard gives each agent its own, under its state dir,
-- <state>/opencode/{config,data,state}. In a sandbox (and unisolated when
-- apart) OPENCODE_CONFIG_DIR points at the agent's config folder, and the
-- layer's wrapper links ~/.local/{share,state}/opencode into it; unisolated on
-- the user's own account, OPENCODE_CONFIG points at config/opencode.json so the
-- user's own ~/.config/opencode is read first and agentyard's keys come on top,
-- while XDG_* keep the agent's data, state and cache apart from the user's.
-- Before it starts, render writes into it:
--
--   config/opencode.json: agentyard's keys (model, update off, sharing off, web
--     search off, permissions, mcp.servers, the claude-agent provider off, and
--     on the user's own account the paths to agentyard's plugin and instructions).
--     Every other key is kept.
--   config/plugins/agentyard.js (or config/plugins/agentyard/index.js on the
--     user's own account, where configured plugin paths must be directories):
--     plugin.js, which reports OpenCode's events to agentyard, puts the brief
--     in the session's instructions and signs OpenCode in.
--   config/AGENTS.md: the spec's instructions (the repo's own is still read).
--   config/agentyard-logins.json (auth reuse): what that plugin signs in with,
--     placeholders and no refresh token.
--
-- It always runs --standalone: its own server, never the user's shared one. A
-- resume is --continue, the newest conversation in the agent's own database.
-- agentyard never names a session: OpenCode sends the id to the model's provider
-- with every request, so one fixed id would be every agent's.
--
-- Logins are per provider. An agent only ever holds placeholders: with an
-- api_key, in the provider's own variable; with reuse (the default), of every
-- login the host's own OpenCode has that agentyard can swap.

connector {
  api = 6,
  version = 2,
  kind = "harness",
  name = "opencode",
  title = "OpenCode",
  about = "The open-source coding agent",
  hosts = {
    -- its builds, its model list and its free models
    "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com",
    "models.dev", "opencode.ai",
    -- the providers
    "api.anthropic.com", "api.openai.com", "chatgpt.com", "auth.openai.com",
    "api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com", "api.enterprise.githubcopilot.com",
    "api.x.ai", "auth.x.ai", "generativelanguage.googleapis.com", "accounts.google.com", "oauth2.googleapis.com",
    "openrouter.ai", "api.groq.com", "api.mistral.ai", "api.deepseek.com", "api.together.xyz", "api.fireworks.ai",
    "api.cerebras.ai", "api.moonshot.ai", "api.cohere.ai", "api.deepinfra.com",
  },
  reads = {
    files = { "~/.local/share/opencode", "$XDG_DATA_HOME/opencode" },
    env = { "XDG_DATA_HOME" },
  },
}

-- The pinned OpenCode. Its config, plugin and session ids are 2.6.6's and
-- later; the plugin API is still marked experimental, so a newer one is only
-- used once it's pinned.
local VERSION, MIN_VERSION = "2.7.0", "2.6.6"

-- Each platform's build, under v<version>/ in release. On x86-64 the baseline
-- builds, which need no AVX2 (Linux's is the same as the plain one).
local release = "https://github.com/anomalyco/opencode/releases/download/v"
local builds = {
  ["linux/amd64"] = "opencode-linux-x64.tar.gz",
  ["linux/arm64"] = "opencode-linux-arm64.tar.gz",
  ["darwin/arm64"] = "opencode-darwin-arm64.zip",
  ["darwin/amd64"] = "opencode-darwin-x64-baseline.zip",
  ["windows/amd64"] = "opencode-windows-x64-baseline.zip",
  ["windows/arm64"] = "opencode-windows-arm64.zip",
}

-- Their SHA-256, from each release's SHA256SUMS.
local pins = {
  ["2.7.0"] = {
    ["linux/amd64"] = "da3079ad0a80fa2c4c751ac5a14e1d6f7877f2529cbc417a039fe563e7171c60",
    ["linux/arm64"] = "15ed34ebf68256a86b808ccbd99d32e9ab654186487c06d8199acb662edb498a",
    ["darwin/arm64"] = "241b846a3008c6b5ca091f50d9cedcfcebd21b298d51e9b83c451bb2821a055c",
    ["darwin/amd64"] = "9bcce90660ab5f1e95e255d6f4fb7c4eaabfbd521fedd701e72d24b6bfa5c2bd",
    ["windows/amd64"] = "1f908035437f885563af1c1613b9f23d6bb88b10ce758acf3b1bc6666700b469",
    ["windows/arm64"] = "72c504b5b96a5bb300c0603dd97d223ebd289a9f48e38c0cd08755eca74b1b71",
  },
  ["2.6.7"] = {
    ["linux/amd64"] = "528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217",
    ["linux/arm64"] = "0dfa90d9c80b232d017b6d14432306e47ed491eb9e99efdf2a8c2b4e261ee184",
    ["darwin/arm64"] = "d9e33dc8611784f98bfdf290a43fa3cd08c6c3da81e241bea583fe09c728ce51",
    ["darwin/amd64"] = "f903b6fc3554c1531b8425da925681b14f29a489ca35858851731ed85d7754f1",
    ["windows/amd64"] = "3c983d26dba540fd984ba5c49af219ac5dc59067ee45ed3b293e500b6dbd3ea6",
    ["windows/arm64"] = "bef0125416678332c391f9ef3f806b4b83961350572017f8639c6ded2660c385",
  },
  ["2.6.6"] = {
    ["linux/amd64"] = "66c939505a2f03124afbe472501be419ab12c41458563ae09932c8bc6aa5072e",
    ["linux/arm64"] = "503b9673ef2d38ff0ac9253388b9eb51a239d7d11af2fc8388d9872e0a67bba2",
    ["darwin/arm64"] = "bb743972e90a818371c432e7076646b7fb2872b94c8b3ebd31717de4c636253d",
    ["darwin/amd64"] = "49824b8285542ca3fa1650b0292ac67cc907b7b8371fa81c910281db9573043f",
    ["windows/amd64"] = "54bb4740b05b2be103e7dfaea15add8069a36eeffd4c3fbb940a69c2f1a0fa15",
    ["windows/arm64"] = "e8bab42cbbb97230f08eb6cb62929037c15d41286f12b82a0b2efae314f61bbf",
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
-- OpenCode's model providers, by the id of its credential store and models.dev,
-- in the order an agent with no model picks among the host's logins.
--
--   env: the variable OpenCode reads its API key from
--   hosts: where its API key goes (nil: agentyard knows none)
--   prefix: how a real key starts, for a placeholder that looks like one
--   sign_ins: its sign-ins that are reused, by OpenCode's method id
--   no_sign_in, no_key: why another sign-in, or its key, isn't
--   also: other providers whose models use this one's login
--
-- and of a sign-in
--
--   hosts, paths: where its access token goes; paths limits it on a host that
--     serves something else too (a token endpoint)
--   keep: the metadata that the agent's copy has, ids and never a secret
--   token_is_refresh: OpenCode sends what it keeps as the refresh token
--   check: why its metadata sends the token where hosts doesn't say, or nil

local COPILOT = { "api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com", "api.enterprise.githubcopilot.com", "api.github.com" }

-- shown is a text of the host's login in a sentence.
local function shown(v) return is_sealed(v) and "hidden" or v end
-- filled is v when it's a text that isn't empty.
local function filled(v) return is_text(v) and v ~= "" and not (is_sealed(v) and v:is("")) and v or nil end

-- copilot_check refuses a GitHub Enterprise sign-in, whose hosts are the user's
-- own, and an API endpoint agentyard doesn't know.
local function copilot_check(meta)
  local e = filled(meta.enterpriseUrl)
  if e then return "it's a GitHub Enterprise sign-in (" .. shown(e) .. "), whose hosts agentyard doesn't swap tokens for" end
  e = filled(meta.apiEndpoint)
  if e then
    local u = url.parts(e)
    if not u or u.scheme ~= "https" or not has(COPILOT, u.host) then
      return "its Copilot API endpoint (" .. shown(e) .. ") isn't one agentyard swaps tokens for"
    end
  end
end

-- console_check refuses a sign-in to another OpenCode Console than opencode.ai's.
local function console_check(meta)
  local s = filled(meta.server)
  if not s or s == "https://opencode.ai/console" or text.starts(s, "https://console.opencode.ai") then return nil end
  return "it's a sign-in to another OpenCode Console (" .. shown(s) .. "), whose host agentyard doesn't swap tokens for"
end

local CODEX = { ["chatgpt.com"] = { "/backend-api/codex" } }
local SIGV4 = "Bedrock signs every request with AWS SigV4, and a placeholder can't be swapped into a signature"

local PROVIDERS = {
  { id = "anthropic", label = "Anthropic", env = "ANTHROPIC_API_KEY", hosts = { "api.anthropic.com" }, prefix = "sk-ant-api03-",
    no_sign_in = "OpenCode " .. VERSION .. " has no Claude Pro/Max sign-in (an older OpenCode's, or a plugin's, can't be used by the agent's): add an Anthropic API key to OpenCode on the host, or set an api_key" },
  { id = "openai", label = "OpenAI", env = "OPENAI_API_KEY", hosts = { "api.openai.com" }, prefix = "sk-proj-",
    sign_ins = {
      { method = "chatgpt-token-sharing", label = "ChatGPT sign-in", hosts = { "api.openai.com" }, keep = { "clientID", "scopes", "email" } },
      { method = "chatgpt-browser", label = "ChatGPT sign-in (Codex)", hosts = { "chatgpt.com" }, paths = CODEX, keep = { "accountID" } },
      { method = "chatgpt-headless", label = "ChatGPT sign-in (Codex device code)", hosts = { "chatgpt.com" }, paths = CODEX, keep = { "accountID" } },
    } },
  { id = "github-copilot", label = "GitHub Copilot", hosts = COPILOT, prefix = "gho_",
    -- The token is a whole GitHub token: on api.github.com only Copilot's own
    -- account lookup gets it. OpenCode keeps it as the refresh token too.
    sign_ins = { { method = "device", label = "GitHub Copilot sign-in", hosts = COPILOT, paths = { ["api.github.com"] = { "/copilot_internal" } },
      prefix = "gho_", keep = { "apiEndpoint" }, token_is_refresh = true, check = copilot_check } } },
  { id = "opencode", label = "OpenCode Zen (and Go)", env = "OPENCODE_API_KEY", hosts = { "opencode.ai" }, also = { "opencode-go" },
    -- The Console's token endpoint is on the same host: the token goes only to
    -- inference and the Console's API.
    sign_ins = { { method = "device", label = "OpenCode sign-in", hosts = { "opencode.ai" }, paths = { ["opencode.ai"] = { "/inference", "/zen", "/console/api" } },
      keep = { "orgID", "orgName" }, check = console_check } } },
  { id = "xai", label = "xAI", env = "XAI_API_KEY", hosts = { "api.x.ai" }, prefix = "xai-",
    sign_ins = { { method = "device", label = "xAI sign-in", hosts = { "api.x.ai" } }, { method = "browser", label = "xAI sign-in", hosts = { "api.x.ai" } } } },
  { id = "google", label = "Google", env = "GOOGLE_GENERATIVE_AI_API_KEY", hosts = { "generativelanguage.googleapis.com" }, prefix = "AIza" },
  { id = "google-ai-plan", label = "Google AI plan", no_key = "it has no API key",
    -- Its DPoP signing key stays on the host: the agent's copy never refreshes.
    sign_ins = { { method = "google", label = "Google AI plan sign-in", hosts = { "generativelanguage.googleapis.com" }, keep = { "email", "sub" } } } },
  { id = "openrouter", label = "OpenRouter", env = "OPENROUTER_API_KEY", hosts = { "openrouter.ai" }, prefix = "sk-or-v1-" },
  { id = "groq", label = "Groq", env = "GROQ_API_KEY", hosts = { "api.groq.com" }, prefix = "gsk_" },
  { id = "mistral", label = "Mistral", env = "MISTRAL_API_KEY", hosts = { "api.mistral.ai" } },
  { id = "deepseek", label = "DeepSeek", env = "DEEPSEEK_API_KEY", hosts = { "api.deepseek.com" }, prefix = "sk-" },
  { id = "togetherai", label = "Together AI", env = "TOGETHER_AI_API_KEY", hosts = { "api.together.xyz" } },
  { id = "fireworks", label = "Fireworks", env = "FIREWORKS_API_KEY", hosts = { "api.fireworks.ai" }, prefix = "fw_" },
  { id = "cerebras", label = "Cerebras", env = "CEREBRAS_API_KEY", hosts = { "api.cerebras.ai" }, prefix = "csk-" },
  { id = "moonshotai", label = "Moonshot AI", env = "MOONSHOT_API_KEY", hosts = { "api.moonshot.ai" }, prefix = "sk-" },
  { id = "cohere", label = "Cohere", env = "COHERE_API_KEY", hosts = { "api.cohere.ai" } },
  { id = "deepinfra", label = "DeepInfra", env = "DEEPINFRA_API_KEY", hosts = { "api.deepinfra.com" } },
  -- Known, and why not.
  { id = "amazon-bedrock", label = "Amazon Bedrock", no_key = SIGV4, no_sign_in = SIGV4 },
  { id = "azure", label = "Azure OpenAI", no_key = "its host is the user's own Azure resource, which agentyard doesn't know", no_sign_in = "its Azure CLI login stays with the Azure CLI on the host" },
  { id = "google-vertex", label = "Google Vertex AI", no_key = "it signs in with Google Cloud credentials, which stay on the host", no_sign_in = "it signs in with Google Cloud credentials, which stay on the host" },
  { id = "gitlab", label = "GitLab", no_key = "its host is the user's own GitLab instance", no_sign_in = "its host is the user's own GitLab instance" },
}

-- What a provider's sign-in inside the agent (login mode) needs.
local LOGIN_HOSTS = {
  ["github-copilot"] = { "github.com", "api.github.com", "api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com" },
  google = { "accounts.google.com", "oauth2.googleapis.com", "generativelanguage.googleapis.com" },
  opencode = { "opencode.ai" },
  openrouter = { "openrouter.ai" },
  openai = { "auth.openai.com", "api.openai.com", "chatgpt.com" },
  xai = { "auth.x.ai", "api.x.ai" },
}

local BY_ID = {}
for _, p in ipairs(PROVIDERS) do
  BY_ID[p.id] = p
  for _, id in each(p.also) do BY_ID[id] = p end
end

-- provider is the one with id, or whose login id's models use, and whether
-- agentyard knows it.
local function provider(id)
  local p = BY_ID[id]
  if p then return p, true end
  return { id = id, label = text.label(id) }, false
end

local function sign_in_of(p, method)
  for _, s in each(p.sign_ins) do
    if s.method == method then return s end
  end
end

-- key_reused: agentyard knows where its API key goes.
local function key_reused(p) return p.hosts ~= nil and p.no_key == nil end

-- union is the lists as one, each text once.
local function union(lists)
  local out, seen = json.list {}, {}
  for _, l in ipairs(lists) do
    for _, v in ipairs(l) do
      if not seen[v] then seen[v], out[#out + 1] = true, v end
    end
  end
  return out
end

-- Every host that a provider's key or sign-in goes to.
local function all_hosts()
  local lists = {}
  for _, p in ipairs(PROVIDERS) do
    if key_reused(p) then table.insert(lists, p.hosts) end
    for _, s in each(p.sign_ins) do table.insert(lists, s.hosts) end
  end
  return union(lists)
end

-- OpenCode's free models are its own provider's with no input price, which is
-- its own rule. They need no login, and their service refuses them ("Free usage
-- limit reached") to any client whose TLS isn't OpenCode's, so always through a
-- proxy that opens it. So plugin.js sends them itself, through a tunnel nobody
-- opens, as a signed-out OpenCode would. (Go's, opencode-go/, need its plan.)
local FREE, FREE_HOST = "opencode", "opencode.ai"
local OPTIONAL = { FREE .. "/" }
local UNOPENED_USER = "agentyard-unopened" -- asks agentyard's proxy for such a tunnel

-- What its model list needs whatever the provider.
local CATALOG_HOSTS = { "models.dev", "opencode.ai" }

---- Names

local GUEST_HOME = "/state/opencode"
local CONFIG_DIR = "OPENCODE_CONFIG_DIR"
local CONFIG_ENV = "OPENCODE_CONFIG"

-- Rendered files, relative to the agent's OpenCode home.
local CONFIG = "config/opencode.json"
local PLUGIN = "config/plugins/agentyard.js"
local PLUGIN_DIR = "config/plugins/agentyard"
local PLUGIN_ENTRY = PLUGIN_DIR .. "/index.js"
local INSTRUCTIONS = "config/AGENTS.md"
-- The logins plugin.js signs OpenCode in with, one of each provider. It looks
-- at the file as long as OpenCode runs.
local LOGINS = "config/agentyard-logins.json"
-- Held the one login an agent had up to agentyard 0.9.7.
local OLD_LOGIN = "config/agentyard-login.json"
local MODEL_FILE = OLD_LOGIN .. ".model" -- the model it was last started with

local TOKEN_FILE = "opencode-access-token" -- a host login's token, in the secrets folder, with .<provider>
local KEY_FILE = ".opencode-api-key"       -- an agent's API key, there
-- Has a reused login's placeholder (the first's; the others' with _<PROVIDER>).
-- OpenCode gets them from plugin.js, never from a variable.
local TOKEN = "AGENTYARD_OPENCODE_TOKEN"

-- plugin.js labels the logins it stores with the first, and registers the
-- second to store a sign-in exactly as the host's.
local LOGIN_LABEL, LOGIN_METHOD = "agentyard", "agentyard-host-login"

-- It never moves from its pin, and never reads Claude Code's files: one harness
-- never picks up another's.
local ENV = { "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_CLAUDE_CODE=1" }

local function token_env(id) return TOKEN .. "_" .. text.upper(text.replace(id, "-", "_")) end
local function home_of(state) return path.join(state, "opencode") end
local function db_of(state) return path.join(home_of(state), "data", "opencode", "opencode.db") end

-- model_id is a model as OpenCode's config takes it, "provider/model".
local function model_id(model)
  if model == "" or text.contains(model, "/") then return model end
  return PROVIDERS[1].id .. "/" .. model
end

local function tool_name(tool) return "agentyard_" .. tool end
local function hook_command(exe, event) return exe .. " guest hook --harness opencode " .. event end

---- Install

local function pinned(version) return { pins = "OpenCode", name = "OpenCode", version = version, artifact = later("build") } end

-- macOS and Linux (sh, $1 the version): a zip, and a tarball.
local function host_script(version)
  return install.sh(pinned(version), path.to_slash(install.folder(version)), '"$d"', "download") .. [[
case "$u" in
*.zip) unzip -oq "$t" -d "$d" ;;
*) tar -xzf "$t" -C "$d" ;;
esac
rm -f "$t"
chmod 755 "$d/opencode"
"$d/opencode" --version >/dev/null
]]
end

-- Windows: PowerShell, a script block the version is put after.
local function win_script(version)
  return install.powershell(pinned(version), install.folder(version), false) .. [[
New-Item -ItemType Directory -Force -Path $d | Out-Null
$z = Join-Path $d 'download.zip'
Invoke-WebRequest -UseBasicParsing -Uri $u -OutFile $z
if ((Get-FileHash -Algorithm $alg $z).Hash.ToLower() -ne $sha) { Remove-Item $z; throw 'the OpenCode download does not match its checksum' }
Expand-Archive -Force -Path $z -DestinationPath $d
Remove-Item $z
$f = Join-Path $d 'opencode.exe'
Unblock-File $f
& $f --version | Out-Null
if ($LASTEXITCODE -ne 0) { throw "OpenCode $v doesn't run" }
} ]]
end

-- own_data has a shell that runs opencode by hand use the agent's data too.
-- Where there's no agent (its layer being filled) it leaves the home as it is:
-- opencode can't start with a link that leads nowhere.
local function own_data()
  local out = ""
  for _, d in ipairs { { "share", "data" }, { "state", "state" } } do
    out = out .. text.fill([[
[ ! -d GUEST ] || [ -e "$HOME/.local/KIND/opencode" ] || { mkdir -p "$HOME/.local/KIND" GUEST/OURS/opencode && ln -s GUEST/OURS/opencode "$HOME/.local/KIND/opencode"; } 2>/dev/null
]], { GUEST = GUEST_HOME, KIND = d[1], OURS = d[2] })
  end
  return out
end

local function install_it(inp)
  local version = first(inp.version, VERSION)
  local dir, via = install.folder(version), "the build from OpenCode's GitHub release (checked against its published checksum)"
  return {
    layer = install.linux {
      title = "OpenCode", binary = "opencode", artifact = later("build"), program = "opencode",
      env = { ENV[1] }, before = own_data(),
    },
    -- An OpenCode the user has already is used instead only when it's on this
    -- version's release line, as its plugin API is experimental. It runs with
    -- the agent's own config and data either way.
    host = {
      version = version,
      script = host_script(version),
      win_script = win_script(version),
      via = via, win_via = via,
      ["local"] = dir,
      link = "opencode",
      same_line = true,
      sign_in = "agents reuse the logins your own OpenCode has, API keys and sign-ins (add one once with opencode auth login), or set auth: { opencode: { api_key: keychain:<service> } }; providers agentyard doesn't know sign in inside the agent (/connect)",
      download = path.join(dir, "*download*"), -- the scripts download to download*, or <name>.download
      package = later("package", version),
    },
  }
end

---- The host's logins
--
-- OpenCode's data dir is $XDG_DATA_HOME/opencode, else ~/.local/share/opencode,
-- on every OS, Windows included:
--
--   - 2.0 and later: opencode.db, its credential table, a row per login
--     (integration_id, value as JSON, active, time_created). A value is {type:
--     key, key, metadata} (before 2.1 its metadata was "configuration"), {type:
--     oauth, methodID, access, refresh, expires, metadata} or {type: external,
--     methodID}, which another tool keeps.
--   - 1.x: auth.json beside it, {<provider>: {type: api, key} | {type: oauth,
--     access, refresh, expires, accountId, enterpriseUrl} | {type: wellknown,
--     key, token}}. 2.x imports it once, when it makes its database.
--
-- The refresh token is never asked for.

local DATA, DB, LEGACY = ".local/share/opencode", "opencode.db", "auth.json"

local VALUE = json.shape {
  type = "string", methodID = "string", access = "secret", key = "secret", token = "secret", expires = "integer",
  metadata = { ["*"] = "any" }, configuration = { ["*"] = "any" }, accountId = "string", enterpriseUrl = "string",
}

-- decode is a login of provider id, or nil for one OpenCode wouldn't read.
local function decode(id, value, store)
  local v, e = json.read(value, VALUE)
  if e then return nil end
  v = v or {}
  local c = { integration = id, type = plain(v.type) or "", method = plain(v.methodID) or "", expires = 0, metadata = v.metadata, store = store }
  if c.type == "key" or c.type == "api" then
    c.type, c.token, c.metadata = "key", v.key, c.metadata or v.configuration
  elseif c.type == "wellknown" then
    c.type, c.token = "key", v.token
  elseif c.type == "oauth" then
    c.token, c.expires = v.access, v.expires or 0
    for to, from in pairs { accountID = filled(v.accountId), enterpriseUrl = filled(v.enterpriseUrl) } do
      c.metadata = c.metadata or {}
      c.metadata[to] = from
    end
    -- 1.x keeps a Copilot sign-in's GitHub token as the refresh token, which
    -- agentyard never reads (its access token is a short-lived Copilot one).
    if id == "github-copilot" and path.base(store) == LEGACY then c.method = "legacy-copilot" end
  end
  return c
end

-- The methods 2.x gives the sign-ins it imports from 1.x.
local LEGACY_METHODS = { openai = "chatgpt-browser", ["github-copilot"] = "device", opencode = "device", xai = "device" }

-- looks_secret reports whether a map key from auth.json looks like a token
-- rather than a provider name (a provider id is a short slug or a URL).
local function looks_secret(s)
  if re.match([[(?:^|[^A-Za-z0-9])(?:sk-|sk_|ya29\.|gh[opusr]_|github_pat_|AIza|xai-|gsk_|xox[abprs]-|eyJ|csk-|fw_|hf_)[A-Za-z0-9_.-]{12,}]], s) then
    return true
  end
  return #s >= 36 and not text.contains(s, "://") and re.match([[^[A-Za-z0-9+/=_.~-]+$]], s)
end

local function read_legacy(at)
  local b, e = try(files.read, at)
  if not b then return nil, err.new("reading the host's OpenCode logins (" .. at .. "): " .. err.text(e)) end
  local m
  m, e = json.read(b:trim(), { ["*"] = "raw" })
  if e then return nil, err.new("the host's OpenCode " .. at .. " isn't the expected JSON: " .. err.text(e)) end
  local out = {}
  for _, id in ipairs(keys(m)) do
    local name = (id:gsub("/+$", ""))
    if name ~= "" and not looks_secret(name) then
      local c = decode(name, m[id], at)
      if c and c.type == "oauth" and c.method == "" then c.method = LEGACY_METHODS[c.integration] or "oauth" end
      out[#out + 1] = c
    end
  end
  return out
end

-- read_db reads 2.x's credential table, each provider's logins in the order
-- OpenCode picks its active one.
local function read_db(at)
  local rows, e = try(sqlite.rows, at, {
    from = "credential", columns = { "integration_id", "value", "id" }, filled = { "integration_id" },
    order = { { by = "integration_id" }, { by = "active", zero = true, down = true }, { by = "time_created", down = true }, { by = "id", down = true } },
  })
  if err.is(e, "busy") then
    return nil, err.wrap(e, "the host's OpenCode database (" .. at .. ") is busy: OpenCode is writing to it, and it stayed locked past agentyard's wait; it's tried again at the next start or refresh: " .. err.text(e))
  elseif err.is(e, "no_table") then
    return nil, err.new("no credential table"), true
  elseif e then
    return nil, err.new("reading the host's OpenCode database (" .. at .. "): " .. err.text(e))
  end
  local out = {}
  for _, r in ipairs(rows) do
    local id = plain(r[1])
    if id and id ~= "" then
      local c = decode(id, r[2], at)
      if c then c.id, out[#out + 1] = plain(r[3]) or "", c end
    end
  end
  return out
end

-- read_store reads every login at a place: OpenCode's data dir, or one of the
-- two files itself (a dev file). It gives them, the file they're in, and an
-- error: one that's locked or can't be read isn't one with no logins. Each is
-- opened read-only and closed at once, so a running OpenCode isn't blocked.
local function read_store(at)
  local xdg = env("XDG_DATA_HOME")
  if xdg and xdg ~= "" and text.ends(path.to_slash(at), DATA) then at = path.join(xdg, "opencode") end
  local is, e = try(files.stat, at)
  if e then return nil, at, err.new("reading the host's OpenCode logins: " .. err.text(e)) end
  if not is then
    return nil, at, err.nowhere(err.no_login("no " .. at .. " (add a login with opencode auth login on this machine)"), place.file(at))
  end
  local out, none
  if is.kind ~= "folder" then
    out, e = (text.ends(at, ".json") and read_legacy or read_db)(at)
    return out, at, e
  end
  local db, legacy = path.join(at, DB), path.join(at, LEGACY)
  if try(files.stat, db) then
    out, e, none = read_db(db)
    if not none then return out, db, e end
  end
  if try(files.stat, legacy) then
    out, e = read_legacy(legacy)
    return out, legacy, e
  end
  return nil, at, err.nowhere(err.no_login("the host's OpenCode keeps no logins in " .. at .. " (neither " .. DB .. " nor " .. LEGACY .. "): add one with opencode auth login"), place.file(db), place.file(legacy))
end

-- kind_text is how a login is named in sentences.
local function kind_text(c)
  local p = provider(c.integration)
  if c.type == "key" then return p.label .. " API key" end
  if c.type == "oauth" then return (sign_in_of(p, c.method) or { label = p.label .. " sign-in" }).label end
  if c.type == "external" then return p.label .. " login kept by another tool" end
  return p.label .. " login"
end

-- unusable says why an agent can't use the login c (nil: it can).
local function unusable(c)
  local p, known = provider(c.integration)
  local empty = not c.token or c.token:is("")
  if c.type == "external" then return "it's kept by another tool (" .. c.method .. "), not in OpenCode's own store" end
  if c.method == "legacy-copilot" then
    return "this older OpenCode keeps a Copilot sign-in's GitHub token as its refresh token, which agentyard never reads: update OpenCode on the host (2.x keeps it as the access token too) and sign in again, or sign in inside the agent"
  end
  if not known then
    return "agentyard doesn't know where OpenCode sends the " .. p.label .. " provider's " .. (({ key = "key", oauth = "token" })[c.type] or "")
  end
  if c.type == "key" then
    if not key_reused(p) then return p.no_key end
    return empty and "its key is empty" or nil
  end
  if c.type ~= "oauth" then return "it's a " .. c.type .. " login, which agentyard doesn't know" end
  local s = sign_in_of(p, c.method)
  if not s then return p.no_sign_in or "agentyard doesn't know where its " .. c.method .. " sign-in's token goes" end
  if empty then return "it has no access token (sign in again with opencode on the host)" end
  return s.check and s.check(c.metadata or {})
end

-- meta_of is the part of c that's no secret: its provider (auth_method, which
-- is the account's name), kind and expiry, what the agent's copy needs, and why
-- it can't be used.
local function meta_of(c)
  local m = { auth_method = c.integration, token_type = c.type, fields = { store = path.base(c.store) } }
  if c.type == "oauth" then
    m.expires_at, m.fields.method = c.expires, c.method
    local kept = {}
    for _, k in each((sign_in_of(provider(c.integration), c.method) or {}).keep) do
      kept[k] = plain((c.metadata or {})[k])
    end
    if next(kept) then m.fields.metadata = kept end
    if type(kept.email) == "string" then m.email = kept.email end
  end
  if c.id ~= "" then m.fields.id = c.id end
  m.fields.unusable = unusable(c)
  return m
end

-- have_text says what logins the host has.
local function have_text(cs)
  local have, seen = {}, {}
  for _, c in ipairs(cs) do
    if not seen[c.integration] then seen[c.integration], have[#have + 1] = true, kind_text(c) end
  end
  if #have == 0 then return "it has none (add one with opencode auth login on this machine)" end
  return "it has: " .. table.concat(have, ", ")
end

-- accounts are the host's logins, each provider's active one.
local function accounts(at)
  local cs, _, e = read_store(at)
  if e then return nil, e end
  local out, seen = {}, {}
  for _, c in ipairs(cs) do
    if not seen[c.integration] then seen[c.integration], out[#out + 1] = true, meta_of(c) end
  end
  return #out > 0 and out or nil
end

-- read_account is the host's login of one provider, its active one.
local function read_account(at, account)
  local cs, store, e = read_store(at)
  if e then return nil, e end
  for _, c in ipairs(cs) do
    if c.integration == account then
      local why, kind = unusable(c), kind_text(c)
      if why then
        return nil, err.nowhere(err.no_login("the host's OpenCode has a " .. kind .. ", which the agent can't use: " .. why),
          { { kind = "file", name = store, note = "it has a " .. kind .. ", which agents can't use: " .. why } })
      end
      local l = meta_of(c)
      l.access_token = c.token
      return l
    end
  end
  local label = provider(account).label
  return nil, err.nowhere(err.no_login("the host's OpenCode (" .. store .. ") has no " .. label .. " login; " .. have_text(cs)),
    { { kind = "file", name = store, note = #cs > 0 and "no " .. label .. " login; " .. have_text(cs) or "" } })
end

---- The host's logins as agentyard last listed them, with nothing secret

local function field(m, name) return m.fields and m.fields[name] end
local function text_field(m, name)
  local v = field(m, name)
  return type(v) == "string" and v or ""
end
local function why_not(m) return text_field(m, "unusable") end
local function login_of(m) return { integration = m.auth_method, type = m.token_type, method = text_field(m, "method") } end

local function describe(m)
  local what = kind_text(login_of(m))
  if m.email ~= "" then what = what .. " (" .. m.email .. ")" end
  return "reusing the host OpenCode's " .. what
end

-- of_provider is the login of a provider: the first agents can use, else the
-- first.
local function of_provider(logins, id)
  local m
  for _, l in each(logins) do
    if l.auth_method == id and (not m or why_not(m) ~= "" and why_not(l) == "") then m = l end
  end
  return m
end

-- reusable are the logins agents can reuse, one of each provider.
local function reusable(logins)
  local out = {}
  for _, p in ipairs(PROVIDERS) do
    local m = of_provider(logins, p.id)
    if m and why_not(m) == "" then out[#out + 1] = m end
  end
  return out
end

-- not_reused says which of the host's logins agents can't use, and why ("":
-- none). One of a provider that has another they can is no matter.
local function not_reused(logins)
  local most = 5
  local out, seen = {}, {}
  for _, m in each(logins) do
    if not seen[m.auth_method] then
      seen[m.auth_method] = true
      local best = of_provider(logins, m.auth_method)
      if why_not(best) ~= "" then out[#out + 1] = kind_text(login_of(best)) .. " (" .. why_not(best) .. ")" end
    end
  end
  if #out == 0 then return "" end
  local more = #out > most and ("; and %d more"):format(#out - most) or ""
  return "not reused: " .. table.concat(out, "; ", 1, math.min(#out, most)) .. more
end

-- pick is the login, of those reusable gives, that an agent with no model must
-- have: one of this machine's own before a forwarded one, and one that has ended
-- only when all have.
local function pick(logins)
  local now = time.unix() * 1000
  for _, lasts in ipairs { true, false } do
    for _, own in ipairs { true, false } do
      for _, m in ipairs(logins) do
        if (m.via == "") == own and (m.expires_at == 0 or m.expires_at > now) == lasts then return m end
      end
    end
  end
end

---- Configure

local NONE = { auth_method = "", token_type = "", via = "", expires_at = 0 } -- a login that isn't known here

local function reused(p, m, extra)
  m = m or NONE
  return { prov = p, meta = m, sign_in = m.token_type == "oauth" and sign_in_of(p, text_field(m, "method")) or nil, extra = extra }
end

-- plan_auth picks the agent's auth. With reuse it gets every login the host's
-- OpenCode has that agentyard can swap, one of each provider: its model may
-- change while it runs, as in the user's own OpenCode. The one that has to be
-- there is its model's provider's; with no model, the first there is. A provider
-- agentyard doesn't know logs in inside the agent.
local function plan_auth(inp)
  local auth, model = inp.auth, inp.model
  local pl = { mode = first(auth.mode, "reuse"), note = "", logins = {} }
  local id, _, named = text.cut(model, "/")
  if not named or id == "" then id = PROVIDERS[1].id end
  local known
  pl.prov, known = provider(id)
  if pl.mode == "login" then return pl end
  if pl.mode == "api_key" then
    if not known or not pl.prov.env then
      pl.mode = "login"
      pl.note = "agentyard hands an API key to OpenCode only for a provider it knows the variable of: OpenCode's " .. pl.prov.label .. " provider logs in inside the agent (/connect in its window), kept in its state dir"
    end
    return pl
  end

  -- What can't be listed here, the start reads and says.
  local listed, logins, e = auth.host_logins ~= nil, nil, nil
  if listed then logins, e = auth.host_logins() end
  local readable = listed and (e == nil or err.missing(e))
  local have = reusable(logins)
  if model == "" then
    local m = pick(have)
    pl.prov = provider(m and m.auth_method or readable and #have == 0 and FREE or PROVIDERS[1].id)
    known = true
  end
  -- The others come along in PROVIDERS' order, whatever the model is: a sandbox
  -- is made for them all.
  local function plan(need)
    for _, p in ipairs(PROVIDERS) do
      local m = of_provider(have, p.id)
      if need and p.id == need.prov.id then
        table.insert(pl.logins, need)
      elseif m then
        table.insert(pl.logins, reused(p, m, true))
      end
    end
    return pl
  end
  if not known then
    pl.mode = "login"
    pl.note = "agentyard doesn't know where OpenCode's " .. pl.prov.label .. " provider sends its key or token: it logs in inside the agent (/connect in its window), kept in its state dir"
    return plan()
  end
  local m = of_provider(logins, pl.prov.id)
  local why = m and why_not(m) or ""
  if (not m or why ~= "") and pl.prov.id == FREE and (model == "" or text.starts(model, OPTIONAL[1])) and readable then
    pl.mode = "login"
    pl.note = "this machine's OpenCode has no " .. pl.prov.label .. " login an agent can reuse: OpenCode's free models work without one; for the others sign in with opencode auth login on this machine, or inside the agent (/connect in its window)"
    return plan()
  end
  if listed and e == nil then
    if not m then
      local cs = {}
      for _, l in each(logins) do cs[#cs + 1] = login_of(l) end
      pl.warn = "the host's OpenCode has no " .. pl.prov.label .. " login to reuse (" .. have_text(cs) .. "): sign in with opencode auth login on this machine, or set an api_key (or mode: login)"
    elseif why ~= "" then
      pl.warn = "the host's OpenCode " .. pl.prov.label .. " login can't be reused: " .. why .. "; set an api_key (or mode: login)"
    end
  end
  local need = reused(pl.prov, m, false)
  if not m and not key_reused(pl.prov) then
    need.sign_in = (pl.prov.sign_ins or {})[1] -- its one sign-in, rather than a key
  end
  pl.note = not_reused(logins)
  return plan(need)
end

-- route is where a reused login's token goes: its sign-in, or the provider for
-- its key.
local function route(r) return r.sign_in or r.prov end

local function reused_text(r) return r.sign_in and r.sign_in.label or r.prov.label .. " API key" end

-- rev tells a login of the host's from another in its place, or the same
-- renewed. It says nothing of the token.
local function rev(m)
  return json.encode { m.token_type, m.via, m.expires_at, null_or(field(m, "id")), null_or(field(m, "method")), null_or(field(m, "metadata")) }
end

local function credentials(inp, pl)
  local vm = inp.isolation == "vm"
  local swapper = vm and "smolvm" or "the daemon's swap proxy"
  local out = {}
  if pl.mode == "api_key" then
    local p = pl.prov
    out[1] = {
      env = p.env, binding = "opencode-" .. p.id, hosts = p.hosts, prefix = p.prefix,
      source = inp.auth.api_key .. " (from mesh.yaml auth)",
      file = path.join(inp.home, "secrets", inp.name .. KEY_FILE),
      in_vm = "a placeholder in " .. p.env .. "; " .. swapper .. " swaps in the key on requests to " .. table.concat(p.hosts, ", "),
    }
  end
  for i, r in ipairs(pl.logins) do
    local to, id = route(r), r.prov.id
    local where = table.concat(to.hosts or {}, ", ")
    for _, h in each(to.hosts) do
      local only = (to.paths or {})[h]
      if only then where = text.replace(where, h, h .. " (" .. table.concat(only, ", ") .. " only)") end
    end
    out[#out + 1] = {
      env = i == 1 and TOKEN or token_env(id), binding = i == 1 and "opencode" or "opencode-" .. id,
      hosts = to.hosts, paths = to.paths, prefix = to.prefix, host_login = true, account = id,
      extra = r.extra, login = reused_text(r), rev = rev(r.meta),
      source = "the host OpenCode's " .. reused_text(r) .. " (its own login store: " .. (r.sign_in and "the access token only, never the refresh token" or "the key") .. "); rewritten when it changes there",
      file = path.join(inp.home, "secrets", TOKEN_FILE .. "." .. id),
      in_vm = "a placeholder in the agent's own OpenCode login (no refresh token, never expiring); " .. swapper .. " swaps in the host's current one on requests to " .. where,
    }
  end
  for _, c in ipairs(out) do
    if vm then c.prefix = nil else c.in_env_file = true end
  end
  return out
end

-- egress is the reused logins' or the API key's hosts only, never a token
-- endpoint; in login mode, what the provider's sign-in inside the agent needs.
local function egress(pl)
  local lists = {}
  if pl.mode == "api_key" then
    lists[1] = pl.prov.hosts
  elseif pl.mode == "login" then
    lists[1] = LOGIN_HOSTS[pl.prov.id] or pl.prov.hosts
  end
  for _, r in ipairs(pl.logins) do table.insert(lists, route(r).hosts) end
  table.insert(lists, CATALOG_HOSTS)
  return union(lists)
end

-- own_dirs refuses an unisolated agent whose OpenCode would use the user's own
-- data: what's wrong, or nil.
local function own_dirs(inp, home)
  if inp.user_home == "" then return nil end
  for _, rel in ipairs { "data", "state", "cache", "config" } do
    local d = path.join(home, rel)
    for _, theirs in ipairs { ".local/share", ".local/state", ".cache", ".config" } do
      if d == path.join(inp.user_home, path.from_slash(theirs)) then
        return err.new("opencode: the agent's OpenCode " .. rel .. " dir would be the user's own (" .. d .. "): its state dir must be its own")
      end
    end
  end
end

-- has_conversation: the agent's database holds a session. It may be a
-- sandbox's, written through a shared folder whose locks don't show here, so
-- it's read as it is on disk; one that's there and can't be read counts.
local function has_conversation(state)
  local db = db_of(state)
  local function exists(p)
    local f = try(files.stat, p)
    return f ~= nil and f.size > 0
  end
  if not exists(db) then return false end
  local rows, e = try(sqlite.rows, db, { from = "session_v2", limit = 1, immutable = true })
  if rows and #rows > 0 then return true end
  if not exists(db .. "-wal") then return e ~= nil end
  -- It ended before its log was written into the database.
  rows, e = try(sqlite.rows, db, { from = "session_v2", limit = 1, copy = true })
  if e then return not err.is(e, "no_table") end
  return #rows > 0
end

-- permissions are OpenCode's ordered rules (the last match wins). Its own build
-- agent allows everything, so under default and allow agentyard asks first, as
-- Claude Code does: before running commands and code, changing files, the web.
-- The spec's allow list comes after, each "action" or "action(resource)" in
-- OpenCode's terms, so it wins. Never a rule for every action: OpenCode asks for
-- provider.use too, and an agent would block before its first model call.
local function permissions(inp)
  local out = json.list {}
  if inp.permissions.mode == "skip" then return out end -- --auto approves all
  if inp.permissions.mode == "auto" then return out end -- its own rules: all in the folder, and it asks before others
  for _, a in ipairs { "shell", "edit", "write", "execute", "webfetch" } do
    out[#out + 1] = { action = a, resource = "*", effect = "ask" }
  end
  if inp.permissions.mode == "allow" then
    for _, a in each(inp.permissions.allow) do
      local action, resource = a, "*"
      local i = a:find("(", 1, true)
      if i and i > 1 and a:sub(-1) == ")" then action, resource = a:sub(1, i - 1), a:sub(i + 1, -2) end
      out[#out + 1] = { action = text.lower(action), resource = resource, effect = "allow" }
    end
  end
  return out
end

-- servers are mcp.servers. agentyard's has code mode off, so each tool is the
-- model's own, no limit on a call but OpenCode's 12 hours, and the legacy
-- protocol, which is the one it speaks.
local function servers(inp)
  local ay = inp.agentyard
  local out = {
    [ay.name] = { type = "local", command = null_or(ay.command), environment = { AGENTYARD_HARNESS = "opencode" }, codemode = false, protocol = "legacy" },
  }
  for _, m in each(inp.mcp) do
    if m.url ~= "" then
      out[m.name] = { type = "remote", url = m.url, codemode = false }
    else
      out[m.name] = { type = "local", command = null_or(m.command), codemode = false, environment = m.env and next(m.env) and m.env or nil }
    end
  end
  return out
end

-- plugin is plugin.js for this agent, home being where OpenCode sees its own.
local function plugin(inp, at)
  local words = join(text.shell_words(inp.hook_exe), { "guest", "hook", "--harness", "opencode" })
  return text.fill(asset("plugin.js"), {
    __HOOK__ = json.encode(words),
    __LOGINS__ = json.encode(at(LOGINS)),
    __MODEL_FILE__ = json.encode(at(MODEL_FILE)),
    __DB__ = json.encode(at("data/opencode/opencode.db")),
    __STATE_MODEL__ = json.encode(at("state/opencode/model.json")),
    __LABEL__ = json.encode(LOGIN_LABEL),
    __METHOD__ = json.encode(LOGIN_METHOD),
    __MODEL__ = json.encode(model_id(inp.model)),
    __UNOPENED__ = json.encode(inp.unopened_proxy),
    __UNOPENED_USER__ = json.encode(UNOPENED_USER),
    __FREE__ = json.encode(FREE),
    __FREE_HOST__ = json.encode(FREE_HOST),
  })
end

local PLUGIN_EVENTS = {
  "start", "prompt", "session.execution.started", "tool.before", "tool.after", "permission.asked", "permission.replied",
  "form.created", "form.replied", "form.cancelled", "session.execution.succeeded", "session.execution.interrupted", "session.execution.failed",
}

local function planned_files(inp, host, pl, at, own_account)
  local model = model_id(inp.model)
  -- It shells out to Claude Code and uses its login: never another harness's.
  local plugins = { "-opencode.provider.claude-agent" }
  local plugin_rel = PLUGIN
  local instructions
  if own_account then
    -- Without OPENCODE_CONFIG_DIR OpenCode doesn't scan the agent's config
    -- folder, so agentyard's plugin (a directory with index.js) and the spec's
    -- instructions are loaded by path from OPENCODE_CONFIG.
    table.insert(plugins, at(PLUGIN_DIR))
    plugin_rel = PLUGIN_ENTRY
    if inp.instructions ~= "" then instructions = { at(INSTRUCTIONS) } end
  end
  local config = {
    ["$schema"] = "https://opencode.ai/config.json",
    update = "disable",
    share = "disabled",
    websearch = false,
    plugins = plugins,
    instructions = instructions,
    permissions = permissions(inp),
    mcp = { servers = servers(inp) },
    model = model ~= "" and model or nil,
  }
  local out = {
    { rel = CONFIG, merge = "keys", content = json.file(config),
      purpose = "merged: update and sharing off, web search off, permissions, MCP servers (agentyard and the spec's), the claude-agent provider off" .. (model ~= "" and ", model " .. model or "") },
    { rel = plugin_rel, merge = "replace", content = plugin(inp, at),
      purpose = ("agentyard's plugin: reports OpenCode's events (%d) to agentyard and puts the brief in the session's instructions"):format(#PLUGIN_EVENTS) },
  }
  if inp.instructions ~= "" then
    table.insert(out, { rel = INSTRUCTIONS, merge = "owned", content = inp.instructions, purpose = "the spec's instructions (the repo's own AGENTS.md is still read)" })
  end
  local purpose = "nothing to sign in with: agentyard's plugin removes its placeholder logins (a login made in OpenCode's window stays)"
  if #pl.logins > 0 then
    local kinds = {}
    for i, r in ipairs(pl.logins) do kinds[i] = reused_text(r) end
    purpose = "what OpenCode signs in with, through agentyard's plugin: " .. table.concat(kinds, ", ") .. " (placeholders, no refresh token, never expiring; rewritten at every start, and when the host's logins change)"
  end
  table.insert(out, { rel = LOGINS, merge = "login", purpose = purpose })
  for _, f in ipairs(out) do f.path = path.join(host, path.from_slash(f.rel)) end
  return out
end

-- What a login shell may not change for an unisolated OpenCode: its config
-- overlay (or config dir when apart), its data/state/cache homes, its pin, and
-- the provider keys agentyard set.
local function keep_vars(apart)
  local cfg = CONFIG_ENV
  if apart then cfg = CONFIG_DIR end
  local out = { cfg, "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_CLAUDE_CODE", TOKEN }
  for _, p in ipairs(PROVIDERS) do
    if p.env then table.insert(out, p.env) end
    if key_reused(p) or p.sign_ins then table.insert(out, token_env(p.id)) end
  end
  if apart then table.insert(out, "XDG_CONFIG_HOME") end
  return out
end

-- launch has the envelope with --prompt, so it's the first turn of the
-- interactive session (never `opencode run`). With no conversation to continue,
-- OpenCode opens its first page and leaves the prompt it was given (2.7.0).
local function launch(inp, continues)
  local unisolated = inp.isolation == "none"
  local argv = { unisolated and first(inp.host_binary, "opencode") or "opencode", "--standalone" }
  if inp.permissions.mode == "skip" then table.insert(argv, "--auto") end
  if continues then table.insert(argv, "--continue") end
  return {
    argv = join(argv, { "--prompt", "<envelope>" }), continue = { "--continue" }, prompt_flag = "--prompt",
    keep = unisolated and keep_vars(inp.apart) or nil,
  }
end

local function configure(inp)
  local unisolated = inp.isolation == "none"
  local own_account = unisolated and not inp.apart
  local host = home_of(inp.state_dir)
  local home = host -- where OpenCode sees it
  if not unisolated then home = path.slash(inp.guest_state, "opencode") end
  local function at(rel) return (unisolated and path.join or path.slash)(home, rel) end

  local config_env = CONFIG_DIR .. "=" .. at("config")
  if own_account then config_env = CONFIG_ENV .. "=" .. at(CONFIG) end
  local c = {
    home = { host = host, guest = home, env = config_env },
    env = join({ "AGENTYARD_HARNESS=opencode" }, ENV),
  }
  local function add(...) c.env = join(c.env, { ... }) end
  local data, state = "XDG_DATA_HOME=" .. at("data"), "XDG_STATE_HOME=" .. at("state")
  if unisolated then
    -- Its own data and state, not the user's, for the OpenCode process alone.
    -- On the user's own account OPENCODE_CONFIG layers agentyard's settings on
    -- top of ~/.config/opencode (OPENCODE_CONFIG_DIR would replace it); when
    -- apart, OPENCODE_CONFIG_DIR and XDG_CONFIG_HOME isolate config too.
    add(config_env, data, state, "XDG_CACHE_HOME=" .. at("cache"))
    if inp.apart then add("XDG_CONFIG_HOME=" .. at("global")) end
    local e = own_dirs(inp, host)
    if e then return c, e end
  elseif home ~= GUEST_HOME then -- a sandbox's shells use the main agent's
    add(data, state)
  end
  local pl = plan_auth(inp)
  c.auth_mode, c.auth_note = pl.mode, pl.note
  c.warnings = pl.warn and { pl.warn } or nil
  c.credentials = credentials(inp, pl)
  if not unisolated then c.egress = egress(pl) end
  c.files = planned_files(inp, host, pl, at, own_account)
  c.continues = inp.session == "resume" and has_conversation(inp.state_dir)
  c.launch = launch(inp, c.continues)
  return c
end

---- Render

-- The top-level keys of opencode.json that are agentyard's: replaced, or
-- removed when there's none (model, instructions).
local OWNED = { "$schema", "model", "update", "share", "websearch", "permissions", "mcp", "plugins", "instructions" }

-- So far ahead that the agent's OpenCode never refreshes its copy of a sign-in,
-- which it does 5 minutes before the end: the real token's life is the host's
-- business.
local FAR = 10 * 365 * 24 * 3600 * 1000

-- login_for is the agent's copy of a host login, in OpenCode's own shape: a
-- key, or the sign-in with the same method and the metadata that's kept.
local function login_for(m, placeholder, now)
  local p, known = provider(m.auth_method)
  if not known then error(err.new("the projected OpenCode login is for " .. text.quote(m.auth_method) .. ", a provider agentyard doesn't know")) end
  local ph = placeholder ~= "" and placeholder or nil
  if m.token_type == "key" then return { integrationID = p.id, type = "key", key = ph } end
  local method = text_field(m, "method")
  local s = sign_in_of(p, method)
  if not s then error(err.new("the projected OpenCode login is a " .. p.label .. " sign-in agentyard doesn't reuse (" .. method .. ")")) end
  local l = {
    integrationID = p.id, type = "oauth", methodID = method, access = ph,
    refresh = s.token_is_refresh and placeholder or "",
    expires = m.expires_at ~= 0 and now + FAR or 0, -- 0: it has none
  }
  local md, kept = field(m, "metadata"), {}
  if is_object(md) then
    for _, k in each(s.keep) do kept[k] = md[k] end
  end
  l.metadata = next(kept) and kept or nil
  return l
end

-- write_logins writes the agent's copies of the logins it reuses, which the
-- plugin of an OpenCode that runs takes up too; with none it removes them, and
-- the plugin then its own. A login made in OpenCode's window stays.
local function write_logins(home, inp)
  local logins = inp.logins and must(inp.logins())
  if not logins or #logins == 0 then
    home.remove(LOGINS)
    return
  end
  local out = {}
  for i, r in ipairs(logins) do out[i] = login_for(r.meta, r.placeholder, inp.now) end
  home.write(LOGINS, json.file({ logins = out }, { "integrationID", "type", "key", "methodID", "access", "refresh", "expires", "metadata" }))
end

local function render(home, list, inp)
  local of = {}
  for _, f in each(list) do of[f.rel] = f end
  if not of[CONFIG] then error(err.new("the plan renders no OpenCode " .. CONFIG .. " (harness opencode)")) end
  local plugin_file = of[PLUGIN] or of[PLUGIN_ENTRY]
  if not plugin_file then error(err.new("the plan renders no OpenCode " .. PLUGIN .. " (harness opencode)")) end
  -- The data and state dirs are where the sandbox's links lead.
  for _, dir in ipairs { "config/plugins", "data/opencode", "state/opencode" } do home.folder(dir) end
  local ours, e = try(json.object, of[CONFIG].content)
  if ours == nil then error(err.new("planned " .. CONFIG .. " isn't a JSON object: " .. (e and err.text(e) or "<nil>"))) end
  local cur = home.json(CONFIG)
  for _, k in ipairs(OWNED) do cur[k] = ours[k] end
  home.write_json(CONFIG, cur)
  if plugin_file.rel == PLUGIN_ENTRY then
    home.folder(PLUGIN_DIR)
    home.write(PLUGIN_ENTRY, plugin_file.content)
    home.remove(PLUGIN)
  else
    home.write(PLUGIN, plugin_file.content)
    if try(home.read, PLUGIN_ENTRY) ~= nil then
      home.remove(PLUGIN_ENTRY)
      try(home.remove, PLUGIN_DIR)
    end
  end
  if of[INSTRUCTIONS] then
    home.write(INSTRUCTIONS, of[INSTRUCTIONS].content)
  else -- agentyard's own file: gone with the spec's instructions
    home.remove(INSTRUCTIONS)
  end
  home.remove(OLD_LOGIN)
  write_logins(home, inp)
end

---- Events
--
-- What plugin.js reports, each as `agentyard guest hook --harness opencode
-- <event>`. A child session's events are a subagent's.

local KINDS = {
  start = "session_start", -- the plugin's setup: OpenCode is up
  prompt = "prompt",
  ["session.execution.started"] = "busy",
  ["tool.before"] = "tool_start", ["tool.after"] = "tool_end",
  ["permission.asked"] = "permission", ["permission.replied"] = "permission_answered",
  ["form.created"] = "question", -- the question tool's form
  ["form.replied"] = "permission_answered", ["form.cancelled"] = "permission_answered",
  ["session.execution.succeeded"] = "turn_end",
  ["session.execution.interrupted"] = "interrupted", -- Esc Esc
  ["session.execution.failed"] = "error",
}

-- reused: the turn used a login plugin.js gave OpenCode. login, at a start: how
-- its sign-in went ("ok", "failed: …", "").
local HOOK = json.shape {
  event = "string", sessionID = "string", sub = "boolean", text = "string", tool = "string", status = "string",
  error = "string", reused = "boolean", login = "string",
}

-- The agent can't renew the login itself: it has no refresh token.
local REFUSED = "the provider refused the host login this agent reuses; agentyard never refreshes it here: use opencode on the host (it renews its own sign-in), or sign in there again"

-- auth_error: a failed turn's error is about the login.
local function auth_error(e)
  return re.match("auth|401|403|unauthori|forbidden|refresh|token|credential|expired", text.lower(e))
end

local function translate(event, raw)
  local v = json.read(raw or "", HOOK) or {}
  if event == "" then event = v.event or "" end
  if event == "" then return "", raw, nil end
  local ev = { kind = KINDS[event] or "other", name = event, session_id = v.sessionID, subagent = v.sub, tool = v.tool }
  if event == "start" then
    ev.source = "startup"
    if text.starts(v.login or "", "failed") then
      ev.error = "agentyard's plugin couldn't sign OpenCode in with the reused host login (" .. v.login .. ")"
      ev.reason = ev.error -- the one of the two that a start's record shows
    end
  elseif event == "prompt" then
    ev.prompt = v.text
  elseif event == "tool.after" then
    if v.status == "error" or v.status == "failed" then ev.error = v.status end
  elseif event == "session.execution.failed" then
    ev.error = v.error
    if v.reused and auth_error(v.error or "") then
      ev.error = v.error .. ": " .. REFUSED
      ev.reason = ev.error
    end
  end
  return event, raw, { ev }
end

-- reply is the brief, at the start and with a prompt when the peers changed:
-- plugin.js puts it into the session's instructions.
local function reply(event, brief)
  if event == "start" or event == "prompt" then return text.trim(brief) end
  return ""
end

---- Context

local function brief(t)
  return re.replace([[\ba2a_(list_peers|send_task|get_task|check_inbox|reply|cancel_task)\b]], t, tool_name("a2a_$1"))
end

-- tool puts a tool's description in OpenCode's terms: its calls simply wait, up
-- to 12 hours.
local function tool(name, d, schema)
  if name == "a2a_send_task" then
    d = text.replace_span(d, "wait=true (the default)", "\n\n",
      "wait=true (the default): the call waits for the reply and returns it as its result, however long the peer takes (up to its timeout). "
      .. "Use it when your next step depends on the reply. Don't poll and don't send the task again.")
  end
  return d, schema ~= "" and schema or nil
end

-- project_servers reads the project's own config, which OpenCode reads too.
local PROJECT = json.shape { mcp = { servers = { ["*"] = { command = { "string" }, environment = { ["*"] = "string" }, url = "string" } } } }

local function project_servers(b)
  local v, e = json.read(b, PROJECT)
  if e then return nil, e end
  local all, out = v and v.mcp and v.mcp.servers, {}
  for _, name in ipairs(keys(all)) do
    local s = all[name]
    out[#out + 1] = { name = name, command = s.command, env = s.environment, url = s.url }
  end
  return #out > 0 and out or nil
end

---- Models

-- opencode models prints a provider/model a line, of the providers it has a
-- login for. --standalone: the user's own server is never started for it.
local function parse_models(out)
  local ms = {}
  for _, line in ipairs(text.lines(out or "")) do
    local id = text.trim(line)
    local prov, model = text.cut(id, "/")
    if prov ~= "" and model ~= "" and not text.any_of(id, " \t") then -- else a notice, or a line of its log
      local p, known = provider(prov)
      ms[#ms + 1] = { id = id, label = model, detail = known and p.label or prov }
    end
  end
  if #ms == 0 then return nil, err.new("OpenCode listed no models: sign in to a provider with opencode auth login") end
  return ms
end

local function tokens()
  local out = { "opencode", "OpenCode", ".opencode", "opencode.json", "opencode.db", CONFIG_DIR, "OPENCODE_DB", "OPENCODE_CONFIG",
    "OPENCODE_CONFIG_CONTENT", "OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_MODELS_FETCH", "OPENCODE_DISABLE_CLAUDE_CODE",
    "OPENCODE_DISABLE_FREE_MODELS", "AGENTYARD_OPENCODE_LOGIN_FILE", "ai.opencode/sessionID", "opencode.ai", "models.opencode.ai",
    "anomalyco", TOKEN_FILE, KEY_FILE, TOKEN }
  for _, p in ipairs(PROVIDERS) do
    if p.env then table.insert(out, p.env) end
  end
  return out
end

harness {
  info = {
    short = "OpenCode", binary = "opencode", detail = "the open-source coding agent, with the model provider you sign in to", vendor = "Anomaly",
    rank = 20, version = VERSION, min_version = MIN_VERSION, artifacts = artifacts(), prompt_flag = "--prompt", model_hint = "anthropic/claude-sonnet-5-5",
    models = {
      { id = "", label = "Default", detail = "OpenCode's own default for the provider" },
      { id = "anthropic/claude-sonnet-5-5", label = "Claude Sonnet 5.5", detail = "Anthropic" },
      { id = "anthropic/claude-opus-5-5", label = "Claude Opus 5.5", detail = "Anthropic" },
      { id = "anthropic/claude-haiku-5-5", label = "Claude Haiku 5.5", detail = "Anthropic" },
    },
    list_models = { args = { "models", "--standalone" }, parse = parse_models },
    newest = function(get) return install.github(get, "anomalyco/opencode", "v", builds) end,
    release = function(get, version) return install.github(get, "anomalyco/opencode", "v", builds, version) end,
    check = { key = "sk-ant-api03-made-up-for-the-check-0000000000000000000000000000AA", model = "anthropic/claude-sonnet-5-5" },
    isolations = { "vm", "gvisor", "devcontainer", "none" },
    host_os = { "darwin", "linux", "windows" },
    permissions = {
      default = "it asks before a shell command, a file edit or write, code it runs (execute) and a web fetch; reads, searches and MCP tools don't ask (rules in opencode.json: OpenCode's own build agent allows everything)",
      allow = "default's rules, then the allow list as allow rules (action or action(resource)), which win",
      auto = "OpenCode's own rules: it works in the project's folder without asking, and asks before it goes to another",
      skip = "--auto: it asks for nothing that isn't explicitly denied",
    },
    home_vars = { CONFIG_DIR, "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT" },
    skills = { { id = "agents", who = "OpenCode", dir = ".agents", signs = { ".config/opencode" } } },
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
    default = "reuse",
    swap_hosts = all_hosts(),
    unopened = { FREE_HOST },
    host = {
      sign_in = function() -- it asks for the provider itself
        return { args = { "auth", "login" }, adds = true, ["then"] = "Choose the provider your agent's model is from, then follow it." }
      end,
      in_agent = function(isolation)
        local how = "Type /connect in its window and choose the provider. OpenCode's free models need no login: they work at once."
        if isolation ~= "none" then
          how = how .. " Its sandbox reaches only the providers of the logins it reuses and of its model: any other's hosts go in its egress first."
        end
        return { how = how }
      end,
      -- A login in the agent's own database that plugin.js didn't put there.
      own = function(state)
        local rows = try(sqlite.rows, db_of(state), { from = "credential", filled = { "integration_id" }, ["not"] = { label = LOGIN_LABEL }, limit = 1, immutable = true })
        return rows ~= nil and #rows > 0
      end,
      optional = OPTIONAL,
      refresh_for = { "reuse" },
      token = TOKEN_FILE,
      file = DATA,
      env_file = "AGENTYARD_OPENCODE_LOGIN_FILE",
      parse = function() return nil, err.no_login("OpenCode keeps one login per provider: name it (an agent's model's provider)") end,
      accounts = accounts,
      read_account = read_account,
      describe = describe,
      relogin = write_logins,
      margin = 15 * 60,
      text = {
        optional = "its free models work without one",
        reusing = "reusing the host OpenCode's login",
        renew = "renewed whenever you use opencode on the host",
        stale = "it expires soon and the host's OpenCode hasn't renewed it: use opencode on the host once (it renews its sign-ins as it runs), or set an api_key",
        no_reuse = "%w; or set auth: { opencode: { api_key: keychain:<service> } }, or { mode: login } to sign in inside the agent",
        no_source = "%w: no OpenCode source configured",
        file_hint = " (sign in with opencode auth login on this machine)",
        login = "login mode: nothing projected; OpenCode's free models need no login, and for the others sign in once in the agent's window (/connect in OpenCode): the login is kept in its state dir",
        notice = "a host OpenCode sign-in agents reuse expires at %s and the host's OpenCode hasn't renewed it: use opencode on the host once, or set an api_key",
      },
      detail = { harness = "opencode" },
    },
  },

  events = {
    hooks = PLUGIN_EVENTS, translate = translate, reply = reply, waits = { "start" },
    command = hook_command,
  },

  -- OpenCode shows no status of its own (its title is "OC | <session title>",
  -- busy or idle), so its state comes from the plugin's events alone.
  status = {
    process = "opencode",
    -- The start event comes once its server and database are up: about 5 s, but
    -- 18 s was seen on a loaded host.
    start_timeout = 30,
    -- It comes a while after the tool that asks.
    aside = function(line) return re.match([[^\s*Press \S+ to move running work to the background\s*$]], line) end,
    text = {
      waiting_for = "its plugin's start event",
      first_run = "OpenCode is up but waiting for you: usually a sign-in (/connect) or a dialog, answered once in its window",
      first_run_hint = "agentyard attach %s and finish it there; the agent is ready as soon as OpenCode shows its input box",
      resume_hint = "opencode --session <id>, or /sessions in its window",
      asks = "OpenCode works in the project's folder without asking, and asks before it goes to another",
      no_login_hint = "sign in to the model's provider in OpenCode on the host, with a key or an account (opencode auth login; agentyard reuses it), set auth: { opencode: { api_key: keychain:<service> } }, or sign in inside the agent (/connect)",
      auth_blocked = "blocked: OpenCode has no login for its provider yet",
      auth_blocked_hint = "agentyard open %s and sign in once with /connect (the login is kept in its state dir), or set auth: { opencode: { api_key: keychain:<service> } }",
    },
  },

  context = {
    brief = brief,
    tool_name = tool_name,
    tools = tool,
    mcp_instructions = "agentyard links you to peer agents, each working in its own project in its own VM. "
      .. "Delegate changes in a peer's project with agentyard_a2a_send_task instead of making them yourself. "
      .. "agentyard task ids look like t-N. "
      .. "Messages typed into your conversation that start with [a2a · from <agent> · task t-N] are tasks for you: do the work, then call agentyard_a2a_reply once.",
    -- It sends no tool-call id, so the audit trail gets its session's.
    meta = "ai.opencode/sessionID", id_prefix = "opencode:",
    project_mcp = { { rel = "opencode.json", parse = project_servers }, { rel = ".opencode/opencode.json", parse = project_servers } },
    -- Ctrl-C on an empty prompt quits OpenCode at the first press; Esc, then a
    -- second Esc, interrupts its turn.
    never_keys = { "\x03" },
    interrupt = "\x1b\x1b",
  },

  ui = { login_file = DATA, sandbox_login = true, project_settings = "opencode.json" },

  functions = {
    build = build,
    package = function(version, platform) return (build(version, platform) or {}).url end,
  },
}
