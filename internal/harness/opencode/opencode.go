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
// user's shared background one. A resume is --continue: the newest
// conversation in the agent's own database, or a new one. agentyard never
// names a session: OpenCode sends the id to the model's provider with every
// request (x-opencode-session), so one fixed id would be every agent's.
//
// Logins are per provider. A sandbox (and an unisolated agent, through
// the daemon's swap proxy) only ever holds placeholders: with an api_key,
// in the provider's key variable, the key mesh.yaml names; with reuse
// (the default), in the agent's own OpenCode login, whatever login the
// host's own OpenCode has for that provider: an API key or a sign-in
// (parts.go, login.go, providers.go). A sign-in's refresh token never
// leaves the host.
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
	// LoginRel is the login agentyard's plugin signs OpenCode in with at
	// its start (reuse): the reused login's placeholder, never a secret.
	LoginRel = "config/agentyard-login.json"

	ConfigFile       = "config/opencode.json"
	PluginFile       = "config/plugins/agentyard.js"
	InstructionsFile = "config/AGENTS.md"
)

// Env turns off what would move OpenCode from its pin, self-update, and
// its reading of Claude Code's files (~/.claude/CLAUDE.md and skills: one
// harness never picks up another's). Its model list is left as the user's
// own OpenCode has it: the current catalog (CatalogHosts) and OpenCode's
// free models, which a workspace that disables every paid model leaves as
// the only ones.
var Env = []string{
	"OPENCODE_DISABLE_AUTOUPDATE=1",
	"OPENCODE_DISABLE_CLAUDE_CODE=1",
}

// CatalogHosts are what OpenCode's model list needs whatever the
// provider: the models.dev catalog, and opencode.ai for its free models.
var CatalogHosts = []string{"models.dev", "opencode.ai"}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is opencode.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// ProviderOf is the provider of model ("provider/model"; a bare model is
// the default provider's), and whether agentyard knows it. An empty model
// names none: ("", false).
func ProviderOf(model string) (Provider, bool) {
	if model == "" {
		return Provider{}, false
	}
	id, _, ok := strings.Cut(model, "/")
	if !ok || id == "" {
		return Providers[0], true
	}
	return providerByID(id)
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
		"anomalyco", TarMount, TokenFile, KeyFile}
	toks = append(toks, tokenEnv)
	for _, p := range Providers {
		if p.Env != "" && !slices.Contains(toks, p.Env) {
			toks = append(toks, p.Env)
		}
	}
	return harness.Info{
		Name: Name, Label: "OpenCode", Short: "OpenCode", Binary: "opencode",
		Detail: "the open-source coding agent, with the model provider you sign in to", Vendor: "Anomaly",
		Rank: 20, Version: Version, MinVersion: MinVersion, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: "anthropic/claude-sonnet-5-5",
		Models:     Models,
		ListModels: listModels,
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "it asks before a shell command, a file edit or write, code it runs (execute) and a web fetch; reads, searches and MCP tools don't ask (rules in opencode.json: OpenCode's own build agent allows everything)",
			Allow:   "default's rules, then the allow list as allow rules (action or action(resource)), which win",
			Skip:    "--auto: it asks for nothing that isn't explicitly denied",
		},
		HomeVars: []string{ConfigDirEnv, "OPENCODE_CONFIG", "OPENCODE_CONFIG_CONTENT"},
		Tokens:   toks,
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
		c.Env = append(c.Env, ConfigDirEnv+"="+cfgDir, "XDG_DATA_HOME="+joinHome(in, home, "data"), "XDG_STATE_HOME="+joinHome(in, home, "state"),
			"XDG_CACHE_HOME="+joinHome(in, home, "cache"))
		if in.Apart { // else the user's own config is read too, before the agent's
			c.Env = append(c.Env, "XDG_CONFIG_HOME="+joinHome(in, home, "global"))
		}
	}
	if in.Isolation == harness.IsolationNone {
		if err := ownDirs(in, hostHome); err != nil {
			return c, err
		}
	}
	pl := planAuth(in)
	c.AuthMode, c.AuthNote = pl.mode, pl.note
	if pl.warn != "" {
		c.Warnings = append(c.Warnings, pl.warn)
	}
	c.Credentials = credential(in, pl)
	if in.Isolation != harness.IsolationNone {
		c.Egress = egress(pl)
	}
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	files, err := render(in, hostHome, pl)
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

// authPlan is the auth an OpenCode agent gets: its mode (and why, when it
// isn't the spec's), its provider, and with reuse the host login of that
// provider it reuses (kind and sign-in method, from the host's list).
type authPlan struct {
	mode, note string
	warn       string // reuse: why the host's login can't be used, when the host's list says
	prov       Provider
	known      bool
	login      harness.LoginMeta // reuse: the host's login (AuthMethod "" when not known here)
	signIn     *SignIn           // reuse: the sign-in it is (nil: an API key)
}

// planAuth picks the agent's auth. With reuse it reuses the host
// OpenCode's login of the model's provider (an API key or a sign-in, by
// what the host has); a model naming no provider takes the first usable
// login the host has, in Providers' order. A provider agentyard doesn't
// know logs in inside the agent.
func planAuth(in harness.Input) authPlan {
	pl := authPlan{mode: in.Auth.Mode}
	if pl.mode == "" {
		pl.mode = harness.AuthReuse
	}
	pl.prov, pl.known = ProviderOf(in.Model)
	if in.Model == "" && pl.mode != harness.AuthReuse {
		pl.prov, pl.known = Providers[0], true
	}
	switch pl.mode {
	case harness.AuthLogin:
		return pl
	case harness.AuthAPIKey:
		if !pl.known || pl.prov.Env == "" {
			pl.mode = harness.AuthLogin
			pl.note = fmt.Sprintf("agentyard hands an API key to OpenCode only for a provider it knows the variable of: OpenCode's %s provider logs in inside the agent (/connect in its window), kept in its state dir", pl.prov.ID)
		}
		return pl
	}
	logins, listed, lerr := hostLogins(in) // unknown or unreadable here: the start reads it and says
	if in.Model == "" {
		if m, ok := pickLogin(logins, ""); ok {
			pl.prov, pl.known = providerByID(m.AuthMethod)
		} else {
			pl.prov, pl.known = Providers[0], true
			if none(logins, listed, lerr) {
				pl.prov, _ = providerByID(freeProvider)
			}
		}
	}
	if !pl.known {
		pl.mode = harness.AuthLogin
		pl.note = fmt.Sprintf("agentyard doesn't know where OpenCode's %s provider sends its key or token: it logs in inside the agent (/connect in its window), kept in its state dir", pl.prov.ID)
		return pl
	}
	m, ok := pickLogin(logins, pl.prov.ID)
	if (!ok || m.Fields["unusable"] != nil) && pl.prov.ID == freeProvider && harness.OptionalFor(optional, in.Model) && listed && (lerr == nil || harness.IsMissing(lerr)) {
		pl.mode = harness.AuthLogin
		pl.note = "this machine's OpenCode has no " + pl.prov.Label + " login an agent can reuse: OpenCode's free models work without one; for the others sign in with opencode auth login on this machine, or inside the agent (/connect in its window)"
		return pl
	}
	if listed && lerr == nil {
		if !ok {
			pl.warn = fmt.Sprintf("the host's OpenCode has no %s login to reuse (%s): sign in with opencode auth login on this machine, or set an api_key (or mode: login)", pl.prov.Label, haveMeta(logins))
		} else if why, _ := m.Fields["unusable"].(string); why != "" {
			pl.warn = fmt.Sprintf("the host's OpenCode %s login can't be reused: %s; set an api_key (or mode: login)", pl.prov.Label, why)
		}
	}
	if ok {
		pl.login = m
		if m.TokenType == "oauth" {
			method, _ := m.Fields["method"].(string)
			if s, ok := pl.prov.signIn(method); ok {
				pl.signIn = &s
			}
		}
		return pl
	}
	// Not listed here (or none of that provider's): plan its API key, or
	// its one sign-in; the start says what the host has.
	if !pl.prov.keyReused() && len(pl.prov.SignIns) > 0 {
		pl.signIn = &pl.prov.SignIns[0]
	}
	return pl
}

// none reports whether the host's OpenCode has no login an agent can use.
func none(logins []harness.LoginMeta, listed bool, err error) bool {
	_, ok := pickLogin(logins, "")
	return listed && !ok && (err == nil || harness.IsMissing(err))
}

// OpenCode's free models are its own provider's with no input price (its
// own rule, so its list is never agentyard's business). They need no login,
// and their service refuses them ("Free usage limit reached") to any client
// whose TLS isn't OpenCode's: through a proxy that opens it, always. So
// agentyard's plugin sends them itself, from the agent's OpenCode, through
// a tunnel nobody opens, as a signed-out OpenCode would: no credential,
// real or placeholder. The provider's paid models keep the swap.
const (
	freeProvider = "opencode"
	freeHost     = "opencode.ai"
)

// optional: which of the provider's models are free is OpenCode's to say.
// (Go's, opencode-go/, need its plan.)
var optional = []string{freeProvider + "/"}

// TokenFile is the projected host login's token, under <home>/secrets:
// one per provider (account), <TokenFile>.<provider>.
const TokenFile = "opencode-access-token"

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".opencode-api-key"

// tokenEnv carries a reused login's placeholder (smolvm's binding in a VM,
// the swap proxy's env file elsewhere): OpenCode itself reads it from the
// login agentyard's plugin gives it (LoginRel), never from a variable.
const tokenEnv = "AGENTYARD_OPENCODE_TOKEN"

// routes are where a reused login's token goes: its sign-in's hosts and
// paths, or its provider's key hosts.
func (pl authPlan) routes() (hosts []string, paths map[string][]string, prefix string) {
	if pl.signIn != nil {
		return pl.signIn.Hosts, pl.signIn.Paths, pl.signIn.Prefix
	}
	return pl.prov.Hosts, nil, pl.prov.Prefix
}

// kindText names the reused login in sentences.
func (pl authPlan) kindText() string {
	if pl.signIn != nil {
		return pl.signIn.Label
	}
	return pl.prov.Label + " API key"
}

// credential is the agent's secret binding (none for login): smolvm's
// --credential in a VM, the daemon's swap proxy elsewhere (placeholders
// shaped like the provider's keys or tokens). With an api_key OpenCode
// reads it from the provider's own variable; with reuse, from the login
// agentyard's plugin gives it.
func credential(in harness.Input, pl authPlan) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	swapper := "the daemon's swap proxy"
	if vm {
		swapper = "smolvm"
	}
	var c harness.Credential
	switch pl.mode {
	case harness.AuthAPIKey:
		p := pl.prov
		c = harness.Credential{
			Env: p.Env, Binding: "opencode-" + p.ID, Hosts: p.Hosts, Prefix: p.Prefix,
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder in " + p.Env + "; " + swapper + " swaps in the key on requests to " + strings.Join(p.Hosts, ", "),
		}
	case harness.AuthReuse:
		hosts, paths, prefix := pl.routes()
		where := strings.Join(hosts, ", ")
		for _, h := range hosts {
			if ps := paths[h]; len(ps) > 0 {
				where = strings.ReplaceAll(where, h, h+" ("+strings.Join(ps, ", ")+" only)")
			}
		}
		what := "the access token only, never the refresh token"
		if pl.signIn == nil {
			what = "the key"
		}
		c = harness.Credential{
			Env: tokenEnv, Binding: "opencode", Hosts: hosts, Paths: paths, Prefix: prefix, HostLogin: true, Account: pl.prov.ID,
			Source: "the host OpenCode's " + pl.kindText() + " (its own login store: " + what + "); rewritten when it changes there",
			File:   filepath.Join(in.Home, "secrets", TokenFile+"."+pl.prov.ID),
			InVM:   "a placeholder in the agent's own OpenCode login (no refresh token, never expiring); " + swapper + " swaps in the host's current one on requests to " + where,
		}
	default:
		return nil
	}
	if vm {
		c.Prefix = ""
	} else {
		c.InEnvFile = true
	}
	return []harness.Credential{c}
}

// egress is the harness's own hosts in a sandbox: a reused login's or an
// API key's hosts only (never a token endpoint); in login mode, what the
// provider's sign-in inside the agent needs.
func egress(pl authPlan) []string {
	var out []string
	for _, h := range append(providerEgress(pl), CatalogHosts...) {
		if !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	return out
}

// providerEgress is what the agent's provider needs.
func providerEgress(pl authPlan) []string {
	switch pl.mode {
	case harness.AuthReuse:
		hosts, _, _ := pl.routes()
		return hosts
	case harness.AuthAPIKey:
		return pl.prov.Hosts
	}
	if hs := LoginHosts[pl.prov.ID]; len(hs) > 0 {
		return hs
	}
	return pl.prov.Hosts
}

// LoginHosts are what a provider's sign-in inside the agent (login mode)
// needs.
var LoginHosts = map[string][]string{
	"github-copilot": {"github.com", "api.github.com", "api.githubcopilot.com", "api.individual.githubcopilot.com", "api.business.githubcopilot.com"},
	"google":         {"accounts.google.com", "oauth2.googleapis.com", "generativelanguage.googleapis.com"},
	"opencode":       {"opencode.ai"},
	"openrouter":     {"openrouter.ai"},
	"openai":         {"auth.openai.com", "api.openai.com", "chatgpt.com"},
	"xai":            {"auth.x.ai", "api.x.ai"},
}

// ownDirs refuses an unisolated agent whose OpenCode would use the user's
// own data dir (their sessions and logins): its XDG dirs must be under
// the agent's state dir.
func ownDirs(in harness.Input, home string) error {
	for _, rel := range []string{"data", "state", "cache", "config"} {
		d := filepath.Clean(filepath.Join(home, rel))
		if in.UserHome == "" {
			continue
		}
		for _, user := range []string{".local/share", ".local/state", ".cache", ".config"} {
			if d == filepath.Clean(filepath.Join(in.UserHome, filepath.FromSlash(user))) {
				return fmt.Errorf("opencode: the agent's OpenCode %s dir would be the user's own (%s): its state dir must be its own", rel, d)
			}
		}
	}
	return nil
}

// PromptFlag, right before the envelope, is the flag the first prompt
// takes: it opens the TUI and submits it.
const PromptFlag = "--prompt"

// Continue resumes the agent's newest conversation (or starts one, with
// the id OpenCode gives it).
var Continue = []string{"--continue"}

// KeepVars are what a login shell may not change for an unisolated
// OpenCode: its homes, its pin, and the provider keys agentyard set.
func KeepVars() []string {
	out := []string{ConfigDirEnv, "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "OPENCODE_DISABLE_AUTOUPDATE",
		"OPENCODE_DISABLE_CLAUDE_CODE", tokenEnv}
	for _, p := range Providers {
		if p.Env != "" && !slices.Contains(out, p.Env) {
			out = append(out, p.Env)
		}
	}
	return out
}

// launch is OpenCode's command line: --standalone (its own server, never
// the user's shared one), --auto with permissions skipped, its
// last conversation (a resume), and the envelope with --prompt, so it's the first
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
		if in.Apart {
			l.Keep = append(l.Keep, "XDG_CONFIG_HOME")
		}
	}
	return l
}

// render is the files the adapter renders into the OpenCode home (host
// is its path on the host).
func render(in harness.Input, host string, pl authPlan) ([]harness.File, error) {
	cfg, err := marshal(config(in))
	if err != nil {
		return nil, err
	}
	home := GuestHome
	if in.Isolation == harness.IsolationNone {
		home = host
	}
	plugin, err := Plugin(in.HookExe, joinHome(in, home, LoginRel), joinHome(in, home, "data/opencode/opencode.db"), ModelID(in.Model), in.UnopenedProxy)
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
	purpose = "nothing to sign in with: agentyard's plugin removes its placeholder login (a login made in OpenCode's window stays)"
	if pl.mode == harness.AuthReuse {
		purpose = "the " + pl.kindText() + " OpenCode signs in with, through agentyard's plugin: the placeholder, no refresh token, never expiring (re-rendered at every start)"
	}
	out = append(out, harness.File{Rel: LoginRel, Purpose: purpose, Merge: harness.MergeLogin})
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

// HasConversation reports whether the agent's OpenCode database holds a
// session. The database may be a sandbox's, written through a
// shared folder whose locks the host doesn't see, so it's read as it is on
// disk; one that can't be read but is there counts.
func (Adapter) HasConversation(stateDir, _ string) bool {
	db := DB(stateDir)
	if fi, err := os.Stat(db); err != nil || fi.Size() == 0 {
		return false
	}
	rows, err := sqlitedb.Query(db, sqlitedb.Options{Immutable: true}, "SELECT 1 FROM session_v2 LIMIT 1")
	return err != nil || len(rows) > 0
}
