// Package opencode is the OpenCode harness adapter (PLAN.md §2.2), for
// every isolation: a microVM, gVisor, a dev container, and none (on macOS,
// Linux and Windows). It pins OpenCode 2.6.6, the v2 rewrite: native v2
// config keys only.
//
// OpenCode keeps its config in OPENCODE_CONFIG_DIR and its data (one
// SQLite database, opencode.db, holding sessions and saved logins) and
// state under the XDG roots. agentyard gives each agent its own, under its
// state dir, <state>/opencode/{config,data,state}: in a sandbox
// OPENCODE_CONFIG_DIR points at /state/opencode/config and the template
// links ~/.local/share/opencode and ~/.local/state/opencode into it;
// unisolated, OPENCODE_CONFIG_DIR and XDG_DATA_HOME/XDG_STATE_HOME point
// there for the harness alone, so an agent never joins the user's own
// sessions or logins. Before it starts agentyard renders into the config
// dir (render.go):
//
//   - opencode.json: agentyard's keys (model, update off, sharing off, web
//     search off, permissions, mcp.servers, the claude-agent provider
//     off); every other key is kept.
//   - plugins/agentyard.js: the plugin that reports OpenCode's events to
//     agentyard (`agentyard guest hook --harness opencode <event>`) and
//     puts the broker's brief into the session's instructions.
//   - AGENTS.md: the spec's instructions (the repo's own AGENTS.md is still
//     read).
//
// It always runs --standalone: its own in-process server, never the
// user's shared background one. Each agent's conversation is one session
// with a fixed id (--session ses_agentyard, which OpenCode resumes, or
// creates with that id), so a resume is never a guess.
//
// Logins are per provider. A sandbox (and an unisolated agent, through
// the daemon's swap proxy) only ever holds a placeholder of the
// provider's key in its env var: with an api_key, the key mesh.yaml
// names; with reuse (the default), the key the host's own OpenCode keeps
// in its opencode.db for that provider (Anthropic or OpenAI API keys:
// header tokens that never refresh). A refreshing OAuth login is never
// copied: those providers log in inside the agent (login mode).
package opencode

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/creds/sqlitedb"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

func init() { harness.Register(Adapter{}) }

// Adapter is OpenCode's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: opencode.
const Name = "opencode"

// Version is the pinned OpenCode.
const Version = "2.6.6"

// MinVersion is the oldest OpenCode agentyard runs: its config, plugin and
// session ids are 2.6's (the plugin API is still marked experimental, so
// a newer one is only used once it's pinned).
const MinVersion = "2.6.6"

// release is where OpenCode's builds are, by v<version>/<asset>.
const release = "https://github.com/anomalyco/opencode/releases/download/v"

// assets are each platform's build. On x86-64 the baseline builds (no
// AVX2 needed; Linux's is byte-for-byte the same as the plain one).
var assets = map[string]string{
	"linux/amd64":   "opencode-linux-x64.tar.gz",
	"linux/arm64":   "opencode-linux-arm64.tar.gz",
	"darwin/arm64":  "opencode-darwin-arm64.zip",
	"darwin/amd64":  "opencode-darwin-x64-baseline.zip",
	"windows/amd64": "opencode-windows-x64-baseline.zip",
	"windows/arm64": "opencode-windows-arm64.zip",
}

// Pins are the SHA-256 of each build agentyard knows, by version, then
// "os/arch", from the release's SHA256SUMS (there's no signature for
// Linux; the host install also checks the download against it).
var Pins = map[string]map[string]string{
	"2.6.6": {
		"linux/amd64":   "66c939505a2f03124afbe472501be419ab12c41458563ae09932c8bc6aa5072e",
		"linux/arm64":   "503b9673ef2d38ff0ac9253388b9eb51a239d7d11af2fc8388d9872e0a67bba2",
		"darwin/arm64":  "bb743972e90a818371c432e7076646b7fb2872b94c8b3ebd31717de4c636253d",
		"darwin/amd64":  "49824b8285542ca3fa1650b0292ac67cc907b7b8371fa81c910281db9573043f",
		"windows/amd64": "54bb4740b05b2be103e7dfaea15add8069a36eeffd4c3fbb940a69c2f1a0fa15",
		"windows/arm64": "e8bab42cbbb97230f08eb6cb62929037c15d41286f12b82a0b2efae314f61bbf",
	},
}

// Build is OpenCode's pinned download of version for platform ("os/arch").
func Build(version, platform string) (harness.Artifact, bool) {
	sha, ok := Pins[version][platform]
	if !ok || assets[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: release + version + "/" + assets[platform], Name: assets[platform], SHA256: sha}, true
}

// DownloadHosts are the hosts a build fetches OpenCode from (GitHub
// redirects release downloads to its asset host).
var DownloadHosts = []string{"github.com", "release-assets.githubusercontent.com"}

// TarMount is where a build may find the tarball already downloaded (a
// read-only mount of a host dir holding it); without it the build
// downloads it.
const TarMount = "/agentyard-opencode"

// The agent's OpenCode home, in the sandbox and under the state dir.
const (
	GuestHome = "/state/opencode"
	homeDir   = "opencode"
	// ConfigDirEnv points OpenCode at its config dir.
	ConfigDirEnv = "OPENCODE_CONFIG_DIR"
)

// HomeDir is the agent's OpenCode home on the host: <state>/opencode.
func HomeDir(stateDir string) string { return filepath.Join(stateDir, homeDir) }

// DB is the agent's OpenCode database: <state>/opencode/data/opencode/opencode.db.
func DB(stateDir string) string {
	return filepath.Join(HomeDir(stateDir), "data", "opencode", "opencode.db")
}

// Rendered files, relative to the OpenCode home.
const (
	ConfigFile       = "config/opencode.json"
	PluginFile       = "config/plugins/agentyard.js"
	InstructionsFile = "config/AGENTS.md"
)

// SessionID is every agent's one conversation: each agent has its own
// database, so the same id is never shared. OpenCode resumes it, or makes
// a session with this id.
const SessionID = "ses_agentyard"

// Env turns off what would move OpenCode from its pin or reach out on its
// own: self-update, the models.dev catalog fetch (the bundled one is
// used), reading Claude Code's files (~/.claude/CLAUDE.md and skills: one
// harness never picks up another's), and OpenCode's free models.
var Env = []string{
	"OPENCODE_DISABLE_AUTOUPDATE=1",
	"OPENCODE_DISABLE_MODELS_FETCH=1",
	"OPENCODE_DISABLE_CLAUDE_CODE=1",
	"OPENCODE_DISABLE_FREE_MODELS=1",
}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is opencode.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// Provider is one of OpenCode's model providers whose key agentyard can
// hand over as a placeholder: a header token that never refreshes.
type Provider struct {
	ID     string   // OpenCode's provider id ("anthropic")
	Env    string   // the variable OpenCode reads its key from
	Hosts  []string // where its key may go
	Prefix string   // the start of a real key, for a placeholder that looks like one
	Label  string
}

// Providers are the providers agentyard hands keys to, the default first.
var Providers = []Provider{
	{ID: "anthropic", Env: "ANTHROPIC_API_KEY", Hosts: []string{"api.anthropic.com"}, Prefix: "sk-ant-api03-", Label: "Anthropic"},
	{ID: "openai", Env: "OPENAI_API_KEY", Hosts: []string{"api.openai.com"}, Prefix: "sk-proj-", Label: "OpenAI"},
}

// ProviderOf is the provider of model ("provider/model"; no provider: the
// default one), and whether agentyard knows it.
func ProviderOf(model string) (Provider, bool) {
	id, _, ok := strings.Cut(model, "/")
	if !ok || id == "" {
		return Providers[0], true
	}
	for _, p := range Providers {
		if p.ID == id {
			return p, true
		}
	}
	return Provider{ID: id}, false
}

// ModelID is model as OpenCode's config takes it: "provider/model", the
// default provider's when it names none ("" stays "": OpenCode's own
// default for the provider it has a key for).
func ModelID(model string) string {
	if model == "" || strings.Contains(model, "/") {
		return model
	}
	return Providers[0].ID + "/" + model
}

// Models are what the app offers; the first is OpenCode's own default.
var Models = []harness.Model{
	{ID: "", Label: "Default", Detail: "OpenCode's own default for the provider"},
	{ID: "anthropic/claude-sonnet-5-5", Label: "Claude Sonnet 5.5", Detail: "Anthropic"},
	{ID: "anthropic/claude-opus-5-5", Label: "Claude Opus 5.5", Detail: "Anthropic"},
	{ID: "anthropic/claude-haiku-5-5", Label: "Claude Haiku 5.5", Detail: "Anthropic"},
}

// Tools are the agentyard tools as OpenCode names MCP tools:
// <server>_<tool>, with code mode off (codemode: false), so each is a
// tool of its own the model sees.
var Tools = []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask}

// ToolName is the name OpenCode gives an agentyard MCP tool.
func ToolName(tool string) string { return "agentyard_" + tool }

func (Adapter) Info() harness.Info {
	arts := map[string]map[string]harness.Artifact{}
	for v, byPlatform := range Pins {
		arts[v] = map[string]harness.Artifact{}
		for pl := range byPlatform {
			arts[v][pl], _ = Build(v, pl)
		}
	}
	toks := []string{Name, "OpenCode", ".opencode", "opencode.json", "opencode.db", ConfigDirEnv, "OPENCODE_DB", "OPENCODE_CONFIG",
		"OPENCODE_CONFIG_CONTENT", "OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_MODELS_FETCH", "OPENCODE_DISABLE_CLAUDE_CODE",
		"OPENCODE_DISABLE_FREE_MODELS", "AGENTYARD_OPENCODE_LOGIN_FILE", "ai.opencode/sessionID", "opencode.ai", "models.opencode.ai",
		"anomalyco", TarMount, TokenFile, KeyFile, SessionID}
	for _, p := range Providers {
		toks = append(toks, p.Env)
	}
	return harness.Info{
		Name: Name, Label: "OpenCode", Short: "OpenCode", Binary: "opencode",
		Detail: "the open-source coding agent, with the model provider you sign in to", Vendor: "Anomaly",
		Rank: 20, Version: Version, MinVersion: MinVersion, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: "anthropic/claude-sonnet-5-5",
		Models:     Models,
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "it asks before a shell command, a file edit or write, code it runs (execute) and a web fetch; reads, searches and MCP tools don't ask (rules in opencode.json: OpenCode's own build agent allows everything)",
			Allow:   "default's rules, then the allow list as allow rules (action or action(resource)), which win",
			Skip:    "--auto: it asks for nothing that isn't explicitly denied",
		},
		Tokens: toks,
	}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	out := harness.Install{
		Env: Env, Reserved: []string{TarMount}, Host: hostInstall(),
	}
	script, err := TemplateScript(in.Version)
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// TemplateScript is the init.sh part that installs OpenCode: the pinned
// Linux tarball for the build's architecture, sha-checked, unpacked to
// /opt/opencode, a wrapper with self-update off, a warm-up run (it unpacks
// its helpers into the agent's cache once, at build time), and the
// agent's data and state dirs as links into the agent state. It runs as
// root.
func TemplateScript(version string) (string, error) {
	var arches []string
	for _, arch := range []string{"amd64", "arm64"} {
		if Pins[version]["linux/"+arch] != "" {
			arches = append(arches, arch)
		}
	}
	if len(arches) == 0 {
		return "", fmt.Errorf("opencode: agentyard has no pinned Linux build of OpenCode %s (it knows %s)", version, strings.Join(knownVersions(), ", "))
	}
	var b strings.Builder
	b.WriteString("# OpenCode " + version + " for Linux: the pinned tarball for this machine's architecture, sha-checked.\n")
	b.WriteString("case \"$(uname -m)\" in\n")
	for _, arch := range arches {
		art, _ := Build(version, "linux/"+arch)
		m := map[string]string{"amd64": "x86_64|amd64", "arm64": "aarch64|arm64"}[arch]
		fmt.Fprintf(&b, "%s) f=%s u=%s sha=%s ;;\n", m, art.Name, shellQuote(art.URL), art.SHA256)
	}
	b.WriteString("*) echo \"agentyard has no pinned OpenCode " + version + " for $(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "tar=%s/$f\n", TarMount)
	b.WriteString("if [ ! -f \"$tar\" ]; then tar=/tmp/$f; curl -fsSL -o \"$tar\" \"$u\"; fi\n")
	b.WriteString("echo \"$sha  $tar\" | sha256sum -c -\n")
	b.WriteString("mkdir -p /opt/opencode\ntar -xzf \"$tar\" -C /opt/opencode\nrm -f \"/tmp/$f\"\nchmod 755 /opt/opencode/opencode\n")
	b.WriteString("cat > /usr/local/bin/opencode <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash, so never update.\n" +
		"OPENCODE_DISABLE_AUTOUPDATE=1 exec /opt/opencode/opencode \"$@\"\nAGENTYARD_EOF\n")
	b.WriteString("chmod 755 /usr/local/bin/opencode\n")
	fmt.Fprintf(&b, "su - agent -c 'opencode --version' | grep -F %s\n", shellQuote("v"+version))
	// A shell that runs opencode by hand uses the agent's own data too.
	for _, d := range []struct{ local, state string }{{"share", "data"}, {"state", "state"}} {
		fmt.Fprintf(&b, "mkdir -p /home/agent/.local/%s && rm -rf /home/agent/.local/%s/opencode && ln -s %s/%s/opencode /home/agent/.local/%s/opencode\n",
			d.local, d.local, GuestHome, d.state, d.local)
	}
	b.WriteString("chown -R agent:agent /home/agent/.local\n")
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
	hostHome := HomeDir(in.StateDir)
	home := GuestHome // where OpenCode sees it
	if in.Isolation == harness.IsolationNone {
		home = hostHome
	}
	cfgDir := joinHome(in, home, "config")
	c := harness.Config{
		Home: harness.Home{Host: hostHome, Guest: home, Env: ConfigDirEnv + "=" + cfgDir},
		Env:  append([]string{HarnessEnv}, Env...),
	}
	if in.Isolation == harness.IsolationNone {
		// The harness's own data and state, not the user's (its sessions
		// and logins): for the OpenCode process alone.
		c.Env = append(c.Env, ConfigDirEnv+"="+cfgDir, "XDG_DATA_HOME="+joinHome(in, home, "data"), "XDG_STATE_HOME="+joinHome(in, home, "state"))
	}
	prov, known := ProviderOf(in.Model)
	c.AuthMode, c.AuthNote = AuthMode(in, prov, known)
	if c.AuthMode == harness.AuthReuse && in.Auth.HostMeta != nil {
		if m, ok := in.Auth.HostMeta(); ok && m.AuthMethod != "" && m.AuthMethod != prov.ID {
			c.Warnings = append(c.Warnings, OtherProvider(m.AuthMethod, prov.ID, in.Model)+", so it can't start")
		}
	}
	c.Credentials = credential(in, prov, c.AuthMode)
	if in.Isolation != harness.IsolationNone {
		c.Egress = egress(prov, known)
	}
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	files, err := render(in, hostHome)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && a.HasConversation(in.StateDir, in.Workdir)
	c.Launch = launch(in)
	return c, nil
}

// joinHome is a path under the OpenCode home as OpenCode sees it (the
// host's own separators unisolated).
func joinHome(in harness.Input, home, rel string) string {
	if in.Isolation == harness.IsolationNone {
		return filepath.Join(home, rel)
	}
	return path.Join(home, rel)
}

// AuthMode is the auth an OpenCode agent gets, and why when it isn't the
// spec's. A provider agentyard can't hand a key to (a login that
// refreshes, or one it doesn't know) logs in inside the agent.
func AuthMode(in harness.Input, p Provider, known bool) (mode, note string) {
	mode = in.Auth.Mode
	if mode == "" {
		mode = harness.AuthReuse
	}
	if known || mode == harness.AuthLogin {
		return mode, ""
	}
	return harness.AuthLogin, fmt.Sprintf("agentyard hands over keys only for %s: OpenCode's %s provider logs in inside the agent (/connect in its window), kept in its state dir",
		providerLabels(), p.ID)
}

func providerLabels() string {
	var out []string
	for _, p := range Providers {
		out = append(out, p.Label)
	}
	return strings.Join(out, " and ")
}

// TokenFile is the projected host login's key, under <home>/secrets.
const TokenFile = "opencode-access-token"

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".opencode-api-key"

// credential is the provider key's binding for mode (none for login):
// smolvm's --credential in a VM, the daemon's swap proxy elsewhere
// (placeholders shaped like the provider's keys). OpenCode reads it from
// the provider's own variable.
func credential(in harness.Input, p Provider, mode string) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	swapper := "the daemon's swap proxy"
	if vm {
		swapper = "smolvm"
	}
	var c harness.Credential
	switch mode {
	case harness.AuthAPIKey:
		c = harness.Credential{
			Env: p.Env, Binding: "opencode-" + p.ID, Hosts: p.Hosts,
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
		}
	case harness.AuthReuse:
		c = harness.Credential{
			Env: p.Env, Binding: "opencode", Hosts: p.Hosts, HostLogin: true,
			Source: "the " + p.Label + " API key the host's own OpenCode keeps (its opencode.db); rewritten when it changes there",
			File:   filepath.Join(in.Home, "secrets", TokenFile),
		}
	default:
		return nil
	}
	c.InVM = "a placeholder in " + p.Env + "; " + swapper + " swaps in the key on requests to " + strings.Join(p.Hosts, ", ")
	if !vm {
		c.Prefix, c.InEnvFile = p.Prefix, true
	}
	return []harness.Credential{c}
}

// egress is the harness's own hosts in a sandbox: a provider agentyard
// knows needs only its API (an API key typed into /connect too); another
// one's sign-in inside the agent needs its login hosts.
func egress(p Provider, known bool) []string {
	if known {
		return p.Hosts
	}
	return LoginHosts[p.ID]
}

// LoginHosts are what a provider's sign-in inside the agent needs, for
// the providers agentyard hands no key to.
var LoginHosts = map[string][]string{
	"github-copilot": {"github.com", "api.github.com", "api.githubcopilot.com"},
	"google":         {"accounts.google.com", "oauth2.googleapis.com", "generativelanguage.googleapis.com"},
	"opencode":       {"opencode.ai"},
	"openrouter":     {"openrouter.ai"},
}

// PromptFlag, right before the envelope, is the flag the first prompt
// takes: it opens the TUI and submits it.
const PromptFlag = "--prompt"

// Continue resumes the agent's one session (or makes it, with that id).
var Continue = []string{"--session", SessionID}

// KeepVars are what a login shell may not change for an unisolated
// OpenCode: its homes, its pin, and the provider keys agentyard set.
func KeepVars() []string {
	out := []string{ConfigDirEnv, "XDG_DATA_HOME", "XDG_STATE_HOME", "OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_MODELS_FETCH",
		"OPENCODE_DISABLE_CLAUDE_CODE", "OPENCODE_DISABLE_FREE_MODELS"}
	for _, p := range Providers {
		out = append(out, p.Env)
	}
	return out
}

// launch is OpenCode's command line: --standalone (its own server, never
// the user's shared one), --auto with permissions skipped, its one
// session (a resume), and the envelope with --prompt, so it's the first
// turn of the interactive session (never `opencode run`).
func launch(in harness.Input) harness.Launch {
	exe := "opencode"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := []string{exe, "--standalone"}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, "--auto")
	}
	if in.Session == "resume" {
		argv = append(argv, Continue...)
	}
	l := harness.Launch{Argv: append(argv, PromptFlag, harness.Envelope), Continue: Continue, PromptFlag: PromptFlag}
	if in.Isolation == harness.IsolationNone {
		l.Keep = KeepVars()
	}
	return l
}

// render is the files the adapter renders into the OpenCode home (host
// is its path on the host).
func render(in harness.Input, host string) ([]harness.File, error) {
	cfg, err := marshal(config(in))
	if err != nil {
		return nil, err
	}
	plugin, err := Plugin(in.HookExe)
	if err != nil {
		return nil, err
	}
	purpose := "merged: update and sharing off, web search off, permissions, MCP servers (agentyard and the spec's), the claude-agent provider off"
	if m := ModelID(in.Model); m != "" {
		purpose += ", model " + m
	}
	out := []harness.File{
		{Rel: ConfigFile, Purpose: purpose, Content: cfg, Merge: harness.MergeKeys},
		{Rel: PluginFile, Purpose: fmt.Sprintf("agentyard's plugin: reports OpenCode's events (%d) to agentyard and puts the brief in the session's instructions", len(PluginEvents)), Content: plugin, Merge: harness.MergeReplace},
	}
	if in.Instructions != "" {
		out = append(out, harness.File{Rel: InstructionsFile, Purpose: "the spec's instructions (the repo's own AGENTS.md is still read)", Content: in.Instructions, Merge: harness.MergeOwned})
	}
	for i := range out {
		out[i].Path = filepath.Join(host, filepath.FromSlash(out[i].Rel))
	}
	return out, nil
}

// owned are the top-level opencode.json keys agentyard sets (Render
// replaces them and keeps the rest; "model" is removed when the spec
// names none).
var owned = []string{"$schema", "model", "update", "share", "websearch", "permissions", "mcp", "plugins"}

// config is agentyard's part of opencode.json.
func config(in harness.Input) map[string]any {
	c := map[string]any{
		"$schema":   "https://opencode.ai/config.json",
		"update":    "disable",
		"share":     "disabled",
		"websearch": false,
		// The claude-agent provider shells out to Claude Code and uses its
		// login: never another harness's login.
		"plugins":     []string{"-opencode.provider.claude-agent"},
		"permissions": permissions(in),
		"mcp":         map[string]any{"servers": servers(in)},
	}
	if m := ModelID(in.Model); m != "" {
		c["model"] = m
	}
	return c
}

// permissions are OpenCode's ordered rules (the last match wins). Its own
// build agent allows everything, so under default and allow agentyard
// asks first, as Claude Code does: before a shell command, a file edit or
// write, code run by its execute tool, and a web fetch (AskActions);
// reads, searches and MCP tools (agentyard's among them) don't ask. Under
// allow the spec's allow list comes after, each "action" or
// "action(resource)" in OpenCode's terms (shell, edit, read, webfetch,
// …), so it wins. Under skip there are no rules: --auto approves all.
// Never a rule for every action: OpenCode asks for provider.use too, and
// an agent would block before its first model call.
func permissions(in harness.Input) []any {
	out := []any{}
	if in.Permissions.Mode == harness.PermSkip {
		return out
	}
	for _, a := range AskActions {
		out = append(out, map[string]any{"action": a, "resource": "*", "effect": "ask"})
	}
	if in.Permissions.Mode == harness.PermAllow {
		for _, a := range in.Permissions.Allow {
			action, resource := a, "*"
			if i := strings.IndexByte(a, '('); i > 0 && strings.HasSuffix(a, ")") {
				action, resource = a[:i], a[i+1:len(a)-1]
			}
			out = append(out, map[string]any{"action": strings.ToLower(action), "resource": resource, "effect": "allow"})
		}
	}
	return out
}

// AskActions are the OpenCode 2.6 permission actions that ask under
// default and allow: running commands and code, changing files, the web.
var AskActions = []string{"shell", "edit", "write", "execute", "webfetch"}

// servers are mcp.servers: agentyard's (code mode off, so each tool is the
// model's own; no execution limit beyond OpenCode's 12 hours, and the
// legacy protocol, which agentyard's server speaks) and the spec's.
func servers(in harness.Input) map[string]any {
	ay := in.Agentyard
	k, v, _ := strings.Cut(HarnessEnv, "=")
	out := map[string]any{
		ay.Name: map[string]any{
			"type": "local", "command": ay.Command, "environment": map[string]string{k: v},
			"codemode": false, "protocol": "legacy",
		},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			out[m.Name] = map[string]any{"type": "remote", "url": m.URL, "codemode": false}
		default:
			srv := map[string]any{"type": "local", "command": m.Command, "codemode": false}
			if len(m.Env) > 0 {
				srv["environment"] = m.Env
			}
			out[m.Name] = srv
		}
	}
	return out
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

// shellWords splits a command line agentyard wrote (bare words, and words
// in single quotes with a backslash before a quote, as shellQuote makes
// them) into its words.
func shellWords(s string) []string {
	var out []string
	var cur strings.Builder
	in, have := false, false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\'':
			in, have = !in, true
		case ch == '\\' && !in && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
			have = true
		case (ch == ' ' || ch == '\t') && !in:
			if have {
				out = append(out, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteByte(ch)
			have = true
		}
	}
	if have {
		out = append(out, cur.String())
	}
	return out
}

// HasConversation reports whether the agent's OpenCode database holds its
// session (SessionID). The database may be a sandbox's, written through a
// shared folder whose locks the host doesn't see, so it's read as it is on
// disk; one that can't be read but is there counts.
func (Adapter) HasConversation(stateDir, _ string) bool {
	db := DB(stateDir)
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return false
	}
	rows, err := sqlitedb.Query(db, sqlitedb.Options{Immutable: true}, "SELECT 1 FROM session_v2 WHERE id = ?", SessionID)
	return err != nil || len(rows) > 0
}
