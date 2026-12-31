// Package opencode is the OpenCode harness adapter (PLAN.md §2.2), for
// every isolation: a microVM, gVisor, a dev container, and none (on macOS,
// Linux and Windows). It pins OpenCode 2.7.0, of the v2 rewrite: native v2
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
// conversation in the agent's own database, if it has one. agentyard never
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
	"cmp"
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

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
const Version = "2.7.0"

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
	"2.7.0": {
		"linux/amd64":   "da3079ad0a80fa2c4c751ac5a14e1d6f7877f2529cbc417a039fe563e7171c60",
		"linux/arm64":   "15ed34ebf68256a86b808ccbd99d32e9ab654186487c06d8199acb662edb498a",
		"darwin/arm64":  "241b846a3008c6b5ca091f50d9cedcfcebd21b298d51e9b83c451bb2821a055c",
		"darwin/amd64":  "9bcce90660ab5f1e95e255d6f4fb7c4eaabfbd521fedd701e72d24b6bfa5c2bd",
		"windows/amd64": "1f908035437f885563af1c1613b9f23d6bb88b10ce758acf3b1bc6666700b469",
		"windows/arm64": "72c504b5b96a5bb300c0603dd97d223ebd289a9f48e38c0cd08755eca74b1b71",
	},
	"2.6.7": {
		"linux/amd64":   "528ca8f31e1260ac12e3a1898227637fec5254fd0286f0b56dbe740b8ba87217",
		"linux/arm64":   "0dfa90d9c80b232d017b6d14432306e47ed491eb9e99efdf2a8c2b4e261ee184",
		"darwin/arm64":  "d9e33dc8611784f98bfdf290a43fa3cd08c6c3da81e241bea583fe09c728ce51",
		"darwin/amd64":  "f903b6fc3554c1531b8425da925681b14f29a489ca35858851731ed85d7754f1",
		"windows/amd64": "3c983d26dba540fd984ba5c49af219ac5dc59067ee45ed3b293e500b6dbd3ea6",
		"windows/arm64": "bef0125416678332c391f9ef3f806b4b83961350572017f8639c6ded2660c385",
	},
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
	sum := harness.SumOf(Name, Pins, version, platform)
	if sum == "" || assets[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: release + version + "/" + assets[platform], Name: assets[platform], Sum: sum}, true
}

// newest is the newest OpenCode out.
func newest(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	return harness.GitHubRelease(ctx, get, "anomalyco/opencode", "v", assets)
}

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
	// LoginsRel are the logins agentyard's plugin signs OpenCode in with
	// (reuse), one of each provider: the reused logins' placeholders, never
	// a secret. The plugin looks at it as long as OpenCode runs.
	LoginsRel = "config/agentyard-logins.json"
	// oldLoginRel held the one login an agent had up to 0.9.7: the plugin
	// from before reads it still, until the agent's next start.
	oldLoginRel = "config/agentyard-login.json"
	// modelRel is the model the agent was last started with (plugin.js).
	modelRel = "config/agentyard-login.json.model"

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
	toks := []string{Name, "OpenCode", ".opencode", "opencode.json", "opencode.db", ConfigDirEnv, "OPENCODE_DB", "OPENCODE_CONFIG",
		"OPENCODE_CONFIG_CONTENT", "OPENCODE_DISABLE_AUTOUPDATE", "OPENCODE_DISABLE_MODELS_FETCH", "OPENCODE_DISABLE_CLAUDE_CODE",
		"OPENCODE_DISABLE_FREE_MODELS", "AGENTYARD_OPENCODE_LOGIN_FILE", "ai.opencode/sessionID", "opencode.ai", "models.opencode.ai",
		"anomalyco", TokenFile, KeyFile}
	toks = append(toks, tokenEnv)
	for _, p := range Providers {
		if p.Env != "" && !slices.Contains(toks, p.Env) {
			toks = append(toks, p.Env)
		}
	}
	return harness.Info{
		Name: Name, Label: "OpenCode", Short: "OpenCode", Binary: "opencode",
		Detail: "the open-source coding agent, with the model provider you sign in to", Vendor: "Anomaly",
		Rank: 20, Version: Version, MinVersion: MinVersion, Artifacts: harness.ArtifactsOf(Pins, Build), PromptFlag: PromptFlag, ModelHint: "anthropic/claude-sonnet-5-5",
		Models:     Models,
		ListModels: listModels, Newest: newest,
		Check:      harness.Check{Key: "sk-ant-api03-made-up-for-the-check-0000000000000000000000000000AA", Model: "anthropic/claude-sonnet-5-5"},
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
	return harness.Install{
		Layer: harness.Linux{Title: "OpenCode", Binary: "opencode", Artifact: Build, Program: "opencode",
			Env: []string{"OPENCODE_DISABLE_AUTOUPDATE=1"}, Before: ownData}.Layer(),
		Host: hostInstall(cmp.Or(in.Version, Version)),
	}, nil
}

// ownData has a shell that runs opencode by hand use the agent's data too.
// Where there is no agent (its layer being filled) it leaves the home as it
// is: opencode can't start with a link that leads nowhere.
var ownData = func() string {
	var b strings.Builder
	for _, d := range []struct{ local, state string }{{"share", "data"}, {"state", "state"}} {
		fmt.Fprintf(&b, "[ ! -d %[2]s ] || [ -e \"$HOME/.local/%[1]s/opencode\" ] || { mkdir -p \"$HOME/.local/%[1]s\" %[2]s/%[3]s/opencode && ln -s %[2]s/%[3]s/opencode \"$HOME/.local/%[1]s/opencode\"; } 2>/dev/null\n", d.local, GuestHome, d.state)
	}
	return b.String()
}()

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	hostHome := HomeDir(in.StateDir)
	home := guestHome(in) // where OpenCode sees it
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
	if in.Isolation != harness.IsolationNone && home != GuestHome { // a sandbox's shells use the main agent's
		c.Env = append(c.Env, "XDG_DATA_HOME="+joinHome(in, home, "data"), "XDG_STATE_HOME="+joinHome(in, home, "state"))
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
	c.Credentials = credentials(in, pl)
	if in.Isolation != harness.IsolationNone {
		c.Egress = egress(pl)
	}
	files, err := render(in, hostHome, pl)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && a.HasConversation(in.StateDir, in.Workdir)
	c.Launch = launch(in, c.Continues)
	return c, nil
}

// guestHome is the agent's OpenCode home in a sandbox: GuestHome, or a
// subagent's.
func guestHome(in harness.Input) string { return path.Join(in.GuestState, "opencode") }

// joinHome is a path under the OpenCode home as OpenCode sees it (the
// host's own separators unisolated).
func joinHome(in harness.Input, home, rel string) string {
	if in.Isolation == harness.IsolationNone {
		return filepath.Join(home, rel)
	}
	return path.Join(home, rel)
}

// authPlan is the auth an OpenCode agent gets: its mode (and why, when it
// isn't the spec's), its model's provider, and with reuse the host logins it
// reuses.
type authPlan struct {
	mode, note string
	warn       string // reuse: why the host's login can't be used, when the host's list says
	prov       Provider
	known      bool
	logins     []reused
}

// reused is one host login an agent reuses.
type reused struct {
	prov   Provider
	meta   harness.LoginMeta // the host's (AuthMethod "" when it isn't known here)
	signIn *SignIn           // the sign-in it is (nil: an API key)
	extra  bool              // not the one the agent's model needs
}

func reusedOf(p Provider, m harness.LoginMeta, extra bool) reused {
	r := reused{prov: p, meta: m, extra: extra}
	if m.TokenType == "oauth" {
		method, _ := m.Fields["method"].(string)
		if s, ok := p.signIn(method); ok {
			r.signIn = &s
		}
	}
	return r
}

// planAuth picks the agent's auth. With reuse it gets every login the host's
// OpenCode has that agentyard can swap, one of each provider: the agent's
// model may change while it runs, as in the user's own OpenCode. The one
// that has to be there is its model's provider's; with no model set, the
// first there is. A provider agentyard doesn't know logs in inside the
// agent.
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
			pl.note = fmt.Sprintf("agentyard hands an API key to OpenCode only for a provider it knows the variable of: OpenCode's %s provider logs in inside the agent (/connect in its window), kept in its state dir", pl.prov.Label)
		}
		return pl
	}
	logins, listed, lerr := hostLogins(in) // unknown or unreadable here: the start reads it and says
	have := reusable(logins)
	if in.Model == "" {
		if m, ok := first(have, time.Now()); ok {
			pl.prov, pl.known = providerByID(m.AuthMethod)
		} else {
			pl.prov, pl.known = Providers[0], true
			if none(logins, listed, lerr) {
				pl.prov, _ = providerByID(freeProvider)
			}
		}
	}
	// extras are the others, in Providers' order whatever the model is: a
	// sandbox is made for them all.
	plan := func(need *reused) []reused {
		var out []reused
		for _, p := range Providers {
			m, ok := loginOf(have, p.ID)
			switch {
			case need != nil && p.ID == need.prov.ID:
				out = append(out, *need)
			case ok:
				out = append(out, reusedOf(p, m, true))
			}
		}
		return out
	}
	if !pl.known {
		pl.mode = harness.AuthLogin
		pl.note = fmt.Sprintf("agentyard doesn't know where OpenCode's %s provider sends its key or token: it logs in inside the agent (/connect in its window), kept in its state dir", pl.prov.Label)
		pl.logins = plan(nil)
		return pl
	}
	m, ok := loginOf(logins, pl.prov.ID)
	if (!ok || m.Unusable() != "") && pl.prov.ID == freeProvider && harness.OptionalFor(optional, in.Model) && listed && (lerr == nil || harness.IsMissing(lerr)) {
		pl.mode = harness.AuthLogin
		pl.note = "this machine's OpenCode has no " + pl.prov.Label + " login an agent can reuse: OpenCode's free models work without one; for the others sign in with opencode auth login on this machine, or inside the agent (/connect in its window)"
		pl.logins = plan(nil)
		return pl
	}
	if listed && lerr == nil {
		if !ok {
			pl.warn = fmt.Sprintf("the host's OpenCode has no %s login to reuse (%s): sign in with opencode auth login on this machine, or set an api_key (or mode: login)", pl.prov.Label, haveMeta(logins))
		} else if why := m.Unusable(); why != "" {
			pl.warn = fmt.Sprintf("the host's OpenCode %s login can't be reused: %s; set an api_key (or mode: login)", pl.prov.Label, why)
		}
	}
	need := reusedOf(pl.prov, m, false)
	if !ok && !pl.prov.keyReused() && len(pl.prov.SignIns) > 0 {
		// Not listed here (or none of that provider's): plan its API key, or
		// its one sign-in; the start says what the host has.
		need.signIn = &pl.prov.SignIns[0]
	}
	pl.note = notReused(logins)
	pl.logins = plan(&need)
	return pl
}

// none reports whether the host's OpenCode has no login an agent can use.
func none(logins []harness.LoginMeta, listed bool, err error) bool {
	return listed && len(reusable(logins)) == 0 && (err == nil || harness.IsMissing(err))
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
// the swap proxy's env file elsewhere), and binding names smolvm's: the
// first login's, each further one's with its provider at the end. OpenCode
// itself reads them from the logins agentyard's plugin gives it (LoginsRel),
// never from a variable.
const (
	tokenEnv = "AGENTYARD_OPENCODE_TOKEN"
	binding  = "opencode"
)

func envOf(provider string) string {
	return tokenEnv + "_" + strings.ToUpper(strings.ReplaceAll(provider, "-", "_"))
}

// routes are where a reused login's token goes: its sign-in's hosts and
// paths, or its provider's key hosts.
func (r reused) routes() (hosts []string, paths map[string][]string, prefix string) {
	if r.signIn != nil {
		return r.signIn.Hosts, r.signIn.Paths, r.signIn.Prefix
	}
	return r.prov.Hosts, nil, r.prov.Prefix
}

// kindText names the reused login in sentences.
func (r reused) kindText() string {
	if r.signIn != nil {
		return r.signIn.Label
	}
	return r.prov.Label + " API key"
}

// credentials are the agent's secret bindings: smolvm's --credential in a
// VM, the daemon's swap proxy elsewhere (placeholders shaped like the
// provider's keys or tokens). With an api_key OpenCode reads it from the
// provider's own variable; reused logins, from what agentyard's plugin gives
// it.
func credentials(in harness.Input, pl authPlan) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	swapper := "the daemon's swap proxy"
	if vm {
		swapper = "smolvm"
	}
	out := []harness.Credential{}
	if pl.mode == harness.AuthAPIKey {
		p := pl.prov
		out = append(out, harness.Credential{
			Env: p.Env, Binding: binding + "-" + p.ID, Hosts: p.Hosts, Prefix: p.Prefix,
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder in " + p.Env + "; " + swapper + " swaps in the key on requests to " + strings.Join(p.Hosts, ", "),
		})
	}
	for i, r := range pl.logins {
		hosts, paths, prefix := r.routes()
		where := strings.Join(hosts, ", ")
		for _, h := range hosts {
			if ps := paths[h]; len(ps) > 0 {
				where = strings.ReplaceAll(where, h, h+" ("+strings.Join(ps, ", ")+" only)")
			}
		}
		what := "the access token only, never the refresh token"
		if r.signIn == nil {
			what = "the key"
		}
		c := harness.Credential{
			Env: tokenEnv, Binding: binding, Hosts: hosts, Paths: paths, Prefix: prefix, HostLogin: true, Account: r.prov.ID,
			Extra: r.extra, Login: r.kindText(), Rev: revOf(r.meta),
			Source: "the host OpenCode's " + r.kindText() + " (its own login store: " + what + "); rewritten when it changes there",
			File:   filepath.Join(in.Home, "secrets", TokenFile+"."+r.prov.ID),
			InVM:   "a placeholder in the agent's own OpenCode login (no refresh token, never expiring); " + swapper + " swaps in the host's current one on requests to " + where,
		}
		if i > 0 {
			c.Env, c.Binding = envOf(r.prov.ID), binding+"-"+r.prov.ID
		}
		out = append(out, c)
	}
	for i := range out {
		if vm {
			out[i].Prefix = ""
		} else {
			out[i].InEnvFile = true
		}
	}
	return out
}

// egress is the harness's own hosts in a sandbox: the reused logins' or an
// API key's hosts only (never a token endpoint); in login mode, what the
// provider's sign-in inside the agent needs.
func egress(pl authPlan) []string {
	var out []string
	add := func(hosts []string) {
		for _, h := range hosts {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	switch {
	case pl.mode == harness.AuthAPIKey:
		add(pl.prov.Hosts)
	case pl.mode == harness.AuthLogin && len(LoginHosts[pl.prov.ID]) > 0:
		add(LoginHosts[pl.prov.ID])
	case pl.mode == harness.AuthLogin:
		add(pl.prov.Hosts)
	}
	for _, r := range pl.logins {
		hosts, _, _ := r.routes()
		add(hosts)
	}
	add(CatalogHosts)
	return out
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

// Continue resumes the agent's newest conversation. With none to resume,
// OpenCode opens its first page and leaves the prompt it was given (2.7.0).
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
		if p.keyReused() || len(p.SignIns) > 0 {
			out = append(out, envOf(p.ID))
		}
	}
	return out
}

// launch is OpenCode's command line: --standalone (its own server, never
// the user's shared one), --auto with permissions skipped, its
// last conversation (resume), and the envelope with --prompt, so it's the first
// turn of the interactive session (never `opencode run`).
func launch(in harness.Input, resume bool) harness.Launch {
	exe := "opencode"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := []string{exe, "--standalone"}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, "--auto")
	}
	if resume {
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
	cfg, err := harness.IndentJSON(config(in))
	if err != nil {
		return nil, err
	}
	home := guestHome(in)
	if in.Isolation == harness.IsolationNone {
		home = host
	}
	plugin, err := Plugin(PluginInput{Exe: in.HookExe, Logins: joinHome(in, home, LoginsRel), ModelFile: joinHome(in, home, modelRel),
		DB: joinHome(in, home, "data/opencode/opencode.db"), Model: ModelID(in.Model), Unopened: in.UnopenedProxy})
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
	purpose = "nothing to sign in with: agentyard's plugin removes its placeholder logins (a login made in OpenCode's window stays)"
	if len(pl.logins) > 0 {
		var kinds []string
		for _, r := range pl.logins {
			kinds = append(kinds, r.kindText())
		}
		purpose = "what OpenCode signs in with, through agentyard's plugin: " + strings.Join(kinds, ", ") + " (placeholders, no refresh token, never expiring; rewritten at every start, and when the host's logins change)"
	}
	out = append(out, harness.File{Rel: LoginsRel, Purpose: purpose, Merge: harness.MergeLogin})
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

// exists reports whether there's a file at p with something in it.
func exists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}

// HasConversation reports whether the agent's OpenCode database holds a
// session. The database may be a sandbox's, written through a
// shared folder whose locks the host doesn't see, so it's read as it is on
// disk; one that can't be read but is there counts.
func (Adapter) HasConversation(stateDir, _ string) bool {
	db := DB(stateDir)
	if !exists(db) {
		return false
	}
	const query = "SELECT 1 FROM session_v2 LIMIT 1"
	rows, err := sqliteQuery(db, sqliteOptions{Immutable: true}, query)
	if len(rows) > 0 {
		return true
	}
	if !exists(db + "-wal") {
		return err != nil
	}
	// It ended before its log was written into the database: what the log has
	// is read in a copy, for the agent's own may be a sandbox's.
	dir, mkErr := os.MkdirTemp("", "agentyard-opencode-")
	if mkErr != nil {
		return true
	}
	defer os.RemoveAll(dir)
	at := filepath.Join(dir, "opencode.db")
	for _, end := range []string{"", "-wal"} {
		b, err := os.ReadFile(db + end)
		if err == nil {
			err = os.WriteFile(at+end, b, 0o600)
		}
		if err != nil {
			return true
		}
	}
	rows, err = sqliteQuery(at, sqliteOptions{}, query)
	return len(rows) > 0 || err != nil && !strings.Contains(err.Error(), "no such table")
}
