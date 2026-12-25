// Package pi is the pi coding agent's harness adapter (earendil-works/pi,
// PLAN.md §2.2), for every isolation: a microVM, gVisor, a dev container,
// and none (on macOS, Linux and Windows).
//
// pi keeps everything in its agent dir, which agentyard points at
// <state>/pi with PI_CODING_AGENT_DIR: the agent's state, so it survives
// instance recreation, and on the host never the user's own ~/.pi/agent.
// Before pi starts, agentyard renders into it (render.go):
//
//   - settings.json: quiet start, `pi update` made inert, and in a sandbox
//     the workspace trusted. Every other key is kept (pi saves the model
//     you pick there).
//   - mcp.json: agentyard owns mcpServers: its own server with its tools
//     declared to the model ("exposure": "direct") and an hour's timeout
//     (progress resets it, and a waiting a2a_send_task sends progress),
//     plus the spec's servers.
//   - extensions/agentyard.ts: pi has no hook commands, so a short
//     extension reports its events as `agentyard guest hook --harness pi
//     <event>`, adds the brief to the conversation, and asks before tools
//     run when the permissions say so.
//   - AGENTS.md: the spec's instructions (pi reads its agent dir's
//     AGENTS.md for every folder).
//   - auth.json (reuse and api_key): one entry, for the provider the
//     agent uses, whose key is a template pi fills from the environment:
//     the sandbox's placeholder. The host swaps the real secret in on
//     egress; no token is ever written here. Every other provider's entry
//     (a login made in the pane) is kept.
//
// The brief goes in through the extension; the instructions through
// AGENTS.md.
package pi

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

func init() { harness.Register(Adapter{}) }

// Adapter is pi's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: pi.
const Name = "pi"

// Version is the pinned pi; MinVersion the oldest agentyard runs (the
// extension events and MCP exposure it relies on were checked on it).
const (
	Version    = "1.10.0"
	MinVersion = "1.10.0"
)

// release is where pi's builds are, by "v<version>/".
const release = "https://github.com/earendil-works/pi/releases/download/"

// builds are each platform's archive in a release.
var builds = map[string]string{
	"linux/amd64":   "pi-linux-x64.tar.gz",
	"linux/arm64":   "pi-linux-arm64.tar.gz",
	"darwin/arm64":  "pi-darwin-arm64.tar.gz",
	"darwin/amd64":  "pi-darwin-x64.tar.gz",
	"windows/amd64": "pi-windows-x64.zip",
	"windows/arm64": "pi-windows-arm64.zip",
}

// Pins are the SHA-256 of each pi build agentyard knows, by version, then
// "os/arch": the release's SHA256SUMS (it has no signature, so they're
// pinned here; linux-x64 and windows-x64 were checked against a download).
var Pins = map[string]map[string]string{
	"1.10.0": {
		"linux/amd64":   "9d3ab63c88f9974b74526b206592f50b2ef6e5858a5016d174a0234b28a6bd82",
		"linux/arm64":   "8a481b3a167f8442813e2263b1f6025a99480ac39b1d02f841b4627a8b2aaaba",
		"darwin/arm64":  "f62b267c3f5a47b5cf2c560f883b599f530be1729e5a33b4df4769e9b32b1f8f",
		"darwin/amd64":  "ef00212bb6347f81c9c0ab1fde4d07ba958ffb26078e07e6c6202ab1907fe4e6",
		"windows/amd64": "ebfb395df6253aebf410f1efb27c8bc763d126b525f6a6b0adef6b952e5761cb",
		"windows/arm64": "28cd1c08118f53f643067af6f10b035cfa23138613da4356f67543400ed6f527",
	},
}

// Build is pi's pinned download of version for platform ("os/arch").
func Build(version, platform string) (harness.Artifact, bool) {
	sha, ok := Pins[version][platform]
	if !ok || builds[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: release + "v" + version + "/" + builds[platform], Name: builds[platform], SHA256: sha}, true
}

// TarMount is where a template build may find pi's Linux archive already
// downloaded (a read-only mount of a host dir holding it); without it the
// build downloads it.
const TarMount = "/agentyard-pi"

// GuestStateDir is pi's agent dir in a sandbox, in the mounted state.
const GuestStateDir = "/state/pi"

// ConfigDir is the agent's pi agent dir on the host: <state>/pi.
func ConfigDir(stateDir string) string { return filepath.Join(stateDir, "pi") }

// HomeEnv points pi at its agent dir.
const HomeEnv = "PI_CODING_AGENT_DIR"

// Rendered files, relative to the agent dir.
const (
	Settings      = "settings.json"
	MCPFile       = "mcp.json"
	Extension     = "extensions/agentyard.ts"
	Instructions  = "AGENTS.md"
	AuthFile      = "auth.json"
	sessionsDir   = "sessions"
	briefTypeName = "agentyard-brief"
)

// Env keeps pi off the network at startup (the version check, model
// catalogs, fd and rg downloads) and makes it report OSC 7501 status even
// when it can't ask the terminal.
var Env = []string{"PI_OFFLINE=1", "PI_SKIP_VERSION_CHECK=1", "PI_PROGRAM_STATUS=1"}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is pi.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// Providers pi reaches with a key from mesh.yaml: the provider in pi's
// terms, the variable its key is in, its API host and what its keys start
// with (so the swap proxy's placeholder looks like one).
type Provider struct {
	ID, Env, Host, Prefix, Label string
}

// providers are those agentyard knows, by pi's provider id. An api_key is
// for the provider of the spec's model ("openai/gpt-5.5"), Anthropic
// when it names none.
var providers = []Provider{
	{ID: "anthropic", Env: "ANTHROPIC_API_KEY", Host: anthropicAPI, Prefix: "sk-ant-api03-", Label: "Anthropic"},
	{ID: "openai", Env: "OPENAI_API_KEY", Host: "api.openai.com", Prefix: "sk-", Label: "OpenAI"},
	{ID: "google", Env: "GEMINI_API_KEY", Host: "generativelanguage.googleapis.com", Prefix: "AIza", Label: "Google Gemini"},
	// Providers whose keys pi sends to one fixed API host (pi 1.10.0's
	// providers/<id>.ts), so a reused or configured key can be swapped in.
	{ID: "openrouter", Env: "OPENROUTER_API_KEY", Host: "openrouter.ai", Prefix: "sk-or-", Label: "OpenRouter"},
	{ID: "xai", Env: "XAI_API_KEY", Host: "api.x.ai", Prefix: "xai-", Label: "xAI"},
	{ID: "groq", Env: "GROQ_API_KEY", Host: "api.groq.com", Prefix: "gsk_", Label: "Groq"},
	{ID: "cerebras", Env: "CEREBRAS_API_KEY", Host: "api.cerebras.ai", Label: "Cerebras"},
	{ID: "mistral", Env: "MISTRAL_API_KEY", Host: "api.mistral.ai", Label: "Mistral"},
	{ID: "deepseek", Env: "DEEPSEEK_API_KEY", Host: "api.deepseek.com", Prefix: "sk-", Label: "DeepSeek"},
	{ID: "fireworks", Env: "FIREWORKS_API_KEY", Host: "api.fireworks.ai", Label: "Fireworks"},
	{ID: "together", Env: "TOGETHER_API_KEY", Host: "api.together.ai", Label: "Together"},
	{ID: "huggingface", Env: "HF_TOKEN", Host: "router.huggingface.co", Prefix: "hf_", Label: "Hugging Face"},
	{ID: "zai", Env: "ZAI_API_KEY", Host: "api.z.ai", Label: "Z.ai"},
	{ID: "moonshotai", Env: "MOONSHOT_API_KEY", Host: "api.moonshot.ai", Prefix: "sk-", Label: "Moonshot"},
	{ID: "kimi-coding", Env: "KIMI_API_KEY", Host: "api.kimi.com", Label: "Kimi"},
	{ID: "minimax", Env: "MINIMAX_API_KEY", Host: "api.minimax.io", Label: "MiniMax"},
	{ID: "nvidia", Env: "NVIDIA_API_KEY", Host: "integrate.api.nvidia.com", Prefix: "nvapi-", Label: "NVIDIA"},
	{ID: "vercel-ai-gateway", Env: "AI_GATEWAY_API_KEY", Host: "ai-gateway.vercel.sh", Label: "Vercel AI Gateway"},
	{ID: "baseten", Env: "BASETEN_API_KEY", Host: "inference.baseten.co", Label: "Baseten"},
	{ID: "meta", Env: "META_API_KEY", Host: "api.meta.ai", Label: "Meta"},
}

// Hosts.
const (
	anthropicAPI   = "api.anthropic.com"
	anthropicLogin = "platform.claude.com" // OAuth sign-in and refresh: only in login mode
	claudeAI       = "claude.ai"
	openAIAuth     = "auth.openai.com"
	chatGPT        = "chatgpt.com"
	updateHost     = "pi.dev" // version check, catalogs, installer: never allowed
)

// loginHosts: login mode is the sandbox's own grant, made in the pane,
// for Anthropic (Claude Pro/Max) or ChatGPT; another provider's needs its
// hosts in the spec's egress.
var loginHosts = []string{anthropicAPI, anthropicLogin, claudeAI, "api.openai.com", openAIAuth, chatGPT}

// ProviderOf is the provider an api_key is for: the spec's model's
// ("openai/gpt-5.5" → openai), else Anthropic.
func ProviderOf(model string) Provider {
	if id, _, ok := strings.Cut(model, "/"); ok {
		for _, p := range providers {
			if p.ID == id {
				return p
			}
		}
	}
	return providers[0]
}

// TokenEnv carries the reused login's placeholder; auth.json's key is
// TokenPrefix + ${TokenEnv}, so pi sends it as an Anthropic OAuth token
// (pi tells one from an API key by that prefix) and never refreshes it.
const (
	TokenEnv    = "AGENTYARD_PI_TOKEN"
	TokenPrefix = "sk-ant-oat01-"
)

// TokenFile is the projected host login's access token (without
// TokenPrefix, which the sandbox's key template adds), under
// <home>/secrets.
const TokenFile = "pi-access-token"

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".pi-api-key"

// MCP: pi declares an MCP server's tools to the model only with
// "exposure": "direct" (the default leaves them to codemode scripts), and
// ends a request after its timeout unless progress resets it.
const (
	mcpExposure = "direct"
	mcpTimeout  = 3600 // seconds: as long as a2a_send_task waits at most
)

// Tools are agentyard's a2a tools.
var Tools = []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask}

// ToolName is the name pi gives an MCP tool of agentyard's.
func ToolName(tool string) string { return "mcp__agentyard__" + tool }

// Models are what the forms offer; pi takes provider/id.
var Models = []harness.Model{
	{ID: "", Label: "Default", Detail: "pi's own default (the model in its settings, else its provider's)"},
	{ID: "anthropic/claude-opus-5-5", Label: "Claude Opus 5.5", Detail: "Anthropic"},
	{ID: "anthropic/claude-sonnet-5-5", Label: "Claude Sonnet 5.5", Detail: "Anthropic"},
	{ID: "anthropic/claude-haiku-5-5", Label: "Claude Haiku 5.5", Detail: "Anthropic"},
}

func (Adapter) Info() harness.Info {
	arts := map[string]map[string]harness.Artifact{}
	for v, byPlatform := range Pins {
		arts[v] = map[string]harness.Artifact{}
		for pl := range byPlatform {
			arts[v][pl], _ = Build(v, pl)
		}
	}
	toks := []string{Name, ".pi", HomeEnv, "PI_OFFLINE", "PI_SKIP_VERSION_CHECK", "PI_PROGRAM_STATUS", "PI_SELF_UPDATE_COMMAND", TokenEnv, EnvLoginFile,
		TokenFile, KeyFile, TarMount, updateHost, "earendil-works", "mcp__agentyard__", briefTypeName}
	return harness.Info{
		Name: Name, Label: "pi", Short: "pi", Binary: "pi",
		Detail: "a minimal coding agent for many model providers", Vendor: "Earendil Works",
		Rank: 30, Version: Version, MinVersion: MinVersion, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: "anthropic/claude-sonnet-5-5",
		Models:     Models,
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "pi has no permission prompts, so agentyard's extension asks before each tool that writes or runs; reads and agentyard's tools don't ask",
			Allow:   "the default, except the tools the allow list names, which run without asking",
			Skip:    "no questions: pi runs every tool",
		},
		HomeVars: []string{HomeEnv},
		Tokens:   toks,
	}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	out := harness.Install{
		Env:      Env,
		Reserved: []string{TarMount},
		Host:     hostInstall(),
	}
	script, err := LayerScript(cmpOr(in.Version, Version))
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// LayerScript is the init.sh part that installs pi: the pinned Linux
// archive for the build's architecture, sha-checked, unpacked to /opt/pi
// (the binary needs the files beside it), a wrapper that keeps it
// offline at startup, and fd (pi's file finder; ripgrep is in the base).
// It runs as root.
func LayerScript(version string) (string, error) {
	var arches []string
	for _, arch := range []string{"amd64", "arm64"} {
		if _, ok := Build(version, "linux/"+arch); ok {
			arches = append(arches, arch)
		}
	}
	if len(arches) == 0 {
		return "", fmt.Errorf("pi: agentyard has no pinned Linux build of pi %s (it knows %s)", version, strings.Join(knownVersions(), ", "))
	}
	var b strings.Builder
	b.WriteString("# pi " + version + " for Linux: the pinned archive for this machine's architecture, sha-checked.\n")
	b.WriteString("case \"$(uname -m)\" in\n")
	for _, arch := range arches {
		art, _ := Build(version, "linux/"+arch)
		m := map[string]string{"amd64": "x86_64|amd64", "arm64": "aarch64|arm64"}[arch]
		fmt.Fprintf(&b, "%s) f=%s u=%s sha=%s ;;\n", m, art.Name, shellQuote(art.URL), art.SHA256)
	}
	b.WriteString("*) echo \"agentyard has no pinned pi " + version + " for $(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "tar=%s/$f\n", TarMount)
	b.WriteString("if [ ! -f \"$tar\" ]; then tar=/tmp/$f; curl -fsSL -o \"$tar\" \"$u\"; fi\n")
	b.WriteString("echo \"$sha  $tar\" | sha256sum -c -\n")
	b.WriteString("rm -rf /opt/pi\ntar -xzf \"$tar\" -C /opt\nrm -f \"/tmp/$f\"\nchmod 755 /opt/pi/pi\n")
	b.WriteString("cat > /usr/local/bin/pi <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash; nothing at startup goes to the network.\nPI_OFFLINE=1 PI_SKIP_VERSION_CHECK=1 exec /opt/pi/pi \"$@\"\nAGENTYARD_EOF\n")
	b.WriteString("chmod 755 /usr/local/bin/pi\n")
	// pi finds files with fd (Debian names it fdfind, which pi takes) and
	// would download it from github.com otherwise.
	b.WriteString("if command -v apt-get >/dev/null 2>&1 && ! command -v fdfind >/dev/null 2>&1 && ! command -v fd >/dev/null 2>&1; then apt-get install -yqq --no-install-recommends fd-find >/dev/null; fi\n")
	fmt.Fprintf(&b, "su - agent -c 'pi --version' | grep -Fx %s\n", shellQuote(version))
	// Whatever a first run left in a home (agents' pi uses /state/pi).
	b.WriteString("rm -rf /home/agent/.pi /root/.pi\n")
	return b.String(), nil
}

func knownVersions() []string {
	var out []string
	for v := range Pins {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	cfg := ConfigDir(in.StateDir)
	home := in.GuestState + "/pi" // where pi sees it: /state/pi
	none := in.Isolation == harness.IsolationNone
	if none {
		home = cfg
	}
	c := harness.Config{
		Home: harness.Home{Host: cfg, Guest: home},
		Env:  append([]string{HomeEnv + "=" + home, HarnessEnv}, Env...),
	}
	c.AuthMode, c.AuthNote = AuthMode(in.Auth, in.StateDir)
	if none && in.Auth.Mode == harness.AuthAPIKey && in.Auth.APIKey == "" {
		c.AuthMode = harness.AuthLogin
	}
	c.Credentials = credential(in, c.AuthMode)
	if !none {
		c.Egress = egress(in, c.AuthMode)
	}
	if c.AuthMode == harness.AuthReuse {
		if id, _, ok := strings.Cut(in.Model, "/"); ok {
			if p, _ := hostLogin(in.Auth); p.ID != id {
				c.Warnings = append(c.Warnings, "the host pi's login is for "+p.ID+", and the model "+in.Model+" is "+id+"'s, so it can't start: set the model to one of "+p.ID+"'s, or auth: { pi: { api_key: <ref> } } with a "+id+" key")
			}
		}
	}
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	files, err := render(in, cfg, c.AuthMode)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && a.HasConversation(in.StateDir, in.Workdir) && (in.HasConversation || none)
	c.Launch = launch(in, c.Continues)
	return c, nil
}

// AuthMode is pi's auth mode, with a note when it was picked by default.
// A default is sticky, as agy's: a state dir holding a login made in the
// pane keeps login, one holding agentyard's reuse entry keeps reuse; only
// a first start asks whether the host has a fresh pi login to reuse.
func AuthMode(in harness.AuthInput, stateDir string) (mode, note string) {
	if !in.Default {
		return in.Mode, ""
	}
	switch authState(stateDir) {
	case authOwn:
		return harness.AuthLogin, "default: the agent's own pi login (made in its window) is kept"
	case authOurs:
		return harness.AuthReuse, "default: reusing the host's pi Anthropic login, as at the first start"
	}
	if in.HostLogin != nil && in.HostLogin() {
		return harness.AuthReuse, "default: the host's pi has a fresh Anthropic login, so it's reused (pi bills a Claude subscription used this way as extra usage)"
	}
	return harness.AuthLogin, "default: no fresh pi login on the host: a start asks whether to sign in on its machine or for this agent only; or set auth: { pi: { api_key: keychain:<service> } }"
}

type authKind int

const (
	authNone authKind = iota
	authOurs          // agentyard's reuse entry
	authOwn           // a login made in the pane
)

// ourKey reports whether an auth.json key is one of agentyard's templates.
func ourKey(key string) bool {
	if strings.Contains(key, "${"+TokenEnv+"}") {
		return true
	}
	for _, p := range providers {
		if key == "${"+p.Env+"}" {
			return true
		}
	}
	return false
}

// authState looks at the agent's auth.json: which entries are agentyard's.
func authState(stateDir string) authKind {
	f := filepath.Join(ConfigDir(stateDir), AuthFile)
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return authNone
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return authNone
	}
	defer clear(b)
	var v map[string]struct {
		Type string `json:"type"`
		Key  string `json:"key"`
	}
	if json.Unmarshal(b, &v) != nil {
		return authNone
	}
	st := authNone
	for _, e := range v {
		switch {
		case e.Type == "api_key" && ourKey(e.Key):
			if st == authNone {
				st = authOurs
			}
		case e.Type != "":
			return authOwn
		}
	}
	return st
}

// credential is the secret binding for mode (none for login): smolvm's
// --credential in a VM, the daemon's swap proxy elsewhere. pi reads it
// from the environment, through auth.json's key template.
func credential(in harness.Input, mode string) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	var c harness.Credential
	switch mode {
	case harness.AuthAPIKey:
		if in.Auth.APIKey == "" {
			return nil
		}
		p := ProviderOf(in.Model)
		c = harness.Credential{
			Env: p.Env, Binding: p.ID, Hosts: []string{p.Host},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder; smolvm swaps in the " + p.Label + " key on requests to " + p.Host,
		}
		if !vm {
			c.Prefix, c.InEnvFile = p.Prefix, true
			c.InVM = "a placeholder; the daemon's swap proxy swaps in the " + p.Label + " key on requests to " + p.Host
		}
	case harness.AuthReuse:
		if p, kind := hostLogin(in.Auth); kind != harness.KindOAuth {
			c = harness.Credential{
				Env: TokenEnv, Binding: Name, Hosts: []string{p.Host}, HostLogin: true,
				Source: "the host pi's " + p.Label + " " + harness.KindText(kind) + " (its auth.json, or your login shell's " + p.Env + "): re-read from the host at every start",
				File:   filepath.Join(in.Home, "secrets", TokenFile),
				InVM:   "a placeholder (auth.json's " + p.ID + " key is ${" + TokenEnv + "}); smolvm swaps in the key on requests to " + p.Host,
			}
			if kind == harness.KindBearer {
				c.Env = "ANTHROPIC_AUTH_TOKEN"
				c.InVM = "a placeholder (ANTHROPIC_AUTH_TOKEN); smolvm swaps in the token on requests to " + p.Host
			}
			if !vm {
				c.InEnvFile, c.Prefix = true, p.Prefix
				if kind == harness.KindBearer {
					c.Prefix = ""
				}
				c.InVM = strings.Replace(c.InVM, "smolvm swaps", "the daemon's swap proxy swaps", 1)
			}
			return []harness.Credential{c}
		}
		c = harness.Credential{
			Env: TokenEnv, Binding: Name, Hosts: []string{anthropicAPI}, HostLogin: true,
			Source: "the host's pi Anthropic login (" + filepath.ToSlash(LoginFile) + "): access token only, never the refresh token; renewed on the host",
			File:   filepath.Join(in.Home, "secrets", TokenFile),
			InVM:   "a placeholder (auth.json's anthropic key is " + TokenPrefix + "${" + TokenEnv + "}); smolvm swaps in the token on requests to " + anthropicAPI,
		}
		if !vm {
			// The key template adds the prefix pi looks for, so the
			// placeholder is the bare one and the file the token without it.
			c.InEnvFile = true
			c.InVM = "a placeholder (auth.json's anthropic key is " + TokenPrefix + "${" + TokenEnv + "}); the daemon's swap proxy swaps in the token on requests to " + anthropicAPI
		}
	default:
		return nil
	}
	return []harness.Credential{c}
}

// hostLogin is the provider and kind of the login the host pi uses, as
// the daemon last found it (Anthropic's sign-in when unknown).
func hostLogin(a harness.AuthInput) (Provider, string) {
	if a.HostMeta != nil {
		if m, ok := a.HostMeta(); ok {
			if p := provider(m.AuthMethod); p != nil {
				return *p, m.Kind
			}
		}
	}
	return providers[0], harness.KindOAuth
}

// egress is pi's own hosts for mode. pi.dev (its version check, model
// catalogs) and github.com (its fd and rg downloads) are never among them.
func egress(in harness.Input, mode string) []string {
	switch mode {
	case harness.AuthAPIKey:
		return []string{ProviderOf(in.Model).Host}
	case harness.AuthReuse:
		p, _ := hostLogin(in.Auth)
		return []string{p.Host}
	}
	return loginHosts
}

// PromptFlag ends pi's options before the first prompt: no prompt, no
// flag.
const PromptFlag = "--"

// Continue continues the most recent conversation in the folder (pi
// starts a new one when there's none).
var Continue = []string{"--continue"}

// AuthVars are what a login shell may not change for an unisolated pi: its
// agent dir, its credentials' variables, and staying offline at startup.
func AuthVars() []string {
	out := []string{HomeEnv, TokenEnv, "PI_OFFLINE", "PI_SKIP_VERSION_CHECK", "PI_PROGRAM_STATUS", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_OAUTH_TOKEN"}
	for _, p := range providers {
		out = append(out, p.Env)
	}
	return out
}

// launch is pi's command line: the model, --continue, and the envelope as
// its first prompt (an interactive session, never -p).
func launch(in harness.Input, cont bool) harness.Launch {
	exe := "pi"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := []string{exe}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	if cont {
		argv = append(argv, Continue...)
	}
	l := harness.Launch{Argv: append(argv, PromptFlag, harness.Envelope), Continue: Continue, PromptFlag: PromptFlag}
	if in.Isolation == harness.IsolationNone {
		l.Keep = AuthVars()
	}
	return l
}

// HasConversation reports whether pi's agent dir holds a session for
// workdir (sessions/--<workdir, / \ and : as ->--/*.jsonl), so --continue
// has something to continue.
func (Adapter) HasConversation(stateDir, workdir string) bool {
	m, _ := filepath.Glob(filepath.Join(ConfigDir(stateDir), sessionsDir, SessionDir(workdir), "*.jsonl"))
	return len(m) > 0
}

// SessionDir is the folder pi keeps a cwd's sessions in.
func SessionDir(cwd string) string {
	s := cwd
	if s != "" && (s[0] == '/' || s[0] == '\\') {
		s = s[1:]
	}
	return "--" + strings.NewReplacer("/", "-", `\`, "-", ":", "-").Replace(s) + "--"
}

// --- Files ---

//go:embed extension.ts
var extensionSrc string

// ExtensionSource is the extension for an agent: exe runs agentyard's
// guest hook; ask makes it ask before tools that aren't in allow.
func ExtensionSource(exe string, ask bool, allow []string) string {
	j := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	if allow == nil {
		allow = []string{}
	}
	return strings.NewReplacer("__AGENTYARD__", j(exe), "__ASK__", j(ask), "__ALLOW__", j(allow)).Replace(extensionSrc)
}

// InstructionsHeader marks an AGENTS.md agentyard wrote.
const InstructionsHeader = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

// render is the files the adapter renders into pi's agent dir (cfg on the
// host). Unisolated, the host writes them as they are; in a sandbox
// Render merges them into what pi keeps there.
func render(in harness.Input, cfg, mode string) ([]harness.File, error) {
	none := in.Isolation == harness.IsolationNone
	settings := map[string]any{
		"quietStartup":      true,
		"collapseChangelog": true,
		// A `pi update` typed into the pane does nothing: the pin stays.
		"selfUpdateCommand": []string{"true"},
	}
	purpose := "merged: quiet start, pi update made inert"
	if !none {
		// The sandbox's workspace is the project: its .pi/ settings, MCP
		// servers and extensions load without a trust prompt. Unisolated,
		// pi asks (a repo's extension would run on the host).
		settings["defaultProjectTrust"] = "always"
		purpose += ", the workspace trusted"
	}
	st, err := marshal(settings)
	if err != nil {
		return nil, err
	}
	mcp, err := mcpJSON(in)
	if err != nil {
		return nil, err
	}
	ask := in.Permissions.Mode != harness.PermSkip
	var allow []string
	if in.Permissions.Mode == harness.PermAllow {
		allow = in.Permissions.Allow
	}
	extPurpose := "agentyard's extension: pi's events to agentyard, the brief into the conversation"
	if ask {
		extPurpose += ", and a question before each tool that writes or runs (pi has no permission prompts)"
	}
	merge := func(m string) string {
		if none {
			return harness.MergeReplace
		}
		return m
	}
	out := []harness.File{
		{Rel: Settings, Purpose: purpose, Content: st, Merge: merge(harness.MergeKeys)},
		{Rel: MCPFile, Purpose: "MCP servers: agentyard (its tools declared to the model, progress resets the hour's timeout) and the spec's", Content: mcp, Merge: merge(harness.MergeKeys)},
		{Rel: Extension, Purpose: extPurpose, Content: ExtensionSource(in.Agentyard.Command[0], ask, allow), Merge: merge(harness.MergeOwned)},
	}
	if in.Instructions != "" {
		out = append(out, harness.File{Rel: Instructions, Purpose: "the spec's instructions (pi reads its agent dir's AGENTS.md in every folder; the repo's own is still read)", Content: InstructionsHeader + in.Instructions, Merge: merge(harness.MergeOwned)})
	}
	if a, ok := authJSON(in, mode); ok {
		f := harness.File{Rel: AuthFile, Content: a, Merge: harness.MergeKeys}
		switch mode {
		case harness.AuthReuse:
			f.Purpose = "anthropic: " + TokenPrefix + "${" + TokenEnv + "}, the placeholder from the environment (no token, no refresh token); other providers' logins are kept"
			if p, kind := hostLogin(in.Auth); kind == harness.KindAPIKey {
				f.Purpose = p.ID + ": ${" + TokenEnv + "}, the placeholder of the host pi's key, from the environment; other providers' logins are kept"
			}
		default:
			p := ProviderOf(in.Model)
			f.Purpose = p.ID + ": ${" + p.Env + "}, the placeholder from the environment (a stored login would beat the variable); other providers' logins are kept"
		}
		if none {
			f.Merge = harness.MergeReplace
			f.Purpose = strings.Replace(f.Purpose, "; other providers' logins are kept", "", 1)
		}
		out = append(out, f)
	}
	for i := range out {
		out[i].Path = filepath.Join(cfg, filepath.FromSlash(out[i].Rel))
	}
	return out, nil
}

// authJSON is agentyard's auth.json entry for mode (none for login).
func authJSON(in harness.Input, mode string) (string, bool) {
	var id, key string
	switch mode {
	case harness.AuthReuse:
		id, key = providers[0].ID, TokenPrefix+"${"+TokenEnv+"}"
		switch p, kind := hostLogin(in.Auth); kind {
		case harness.KindBearer:
			return "", false // pi reads it from ANTHROPIC_AUTH_TOKEN alone
		case harness.KindAPIKey:
			id, key = p.ID, "${"+TokenEnv+"}"
		}
	case harness.AuthAPIKey:
		if in.Auth.APIKey == "" {
			return "", false
		}
		p := ProviderOf(in.Model)
		id, key = p.ID, "${"+p.Env+"}"
	default:
		return "", false
	}
	s, err := marshal(map[string]any{id: map[string]any{"type": "api_key", "key": key}})
	return s, err == nil
}

func mcpJSON(in harness.Input) (string, error) {
	ay := in.Agentyard
	k, v, _ := strings.Cut(HarnessEnv, "=")
	servers := map[string]any{
		ay.Name: map[string]any{
			"command": ay.Command[0], "args": ay.Command[1:],
			"env":         map[string]string{k: v},
			"exposure":    mcpExposure,
			"timeout":     mcpTimeout,
			"description": "agentyard: your peer agents and a2a tasks",
		},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			servers[m.Name] = map[string]any{"url": m.URL, "exposure": mcpExposure}
		default:
			srv := map[string]any{"command": m.Command[0], "args": m.Command[1:], "exposure": mcpExposure}
			if len(m.Env) > 0 {
				srv["env"] = m.Env
			}
			servers[m.Name] = srv
		}
	}
	return marshal(map[string]any{"mcpServers": servers})
}

func marshal(v any) (string, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n", err
}

func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_@%+=:,./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
