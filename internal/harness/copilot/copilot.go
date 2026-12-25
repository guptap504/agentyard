// Package copilot is the GitHub Copilot CLI harness adapter (PLAN.md
// §2.2), for every isolation: a microVM, gVisor, a dev container, and none
// (on macOS, Linux and Windows).
//
// Copilot keeps everything but its package cache in COPILOT_HOME, which
// agentyard points at <state>/copilot: the agent's state, so it survives
// instance recreation, and on the host never the user's own ~/.copilot.
// Before Copilot starts, agentyard renders into it from the host
// (render.go):
//
//   - settings.json: self-update, the banner, session export to GitHub,
//     memory and Connectors (kept on GitHub, per account) and IDE
//     auto-connect off; the
//     token stored in plaintext (a VM has no keyring); the spec's model;
//     in a VM, the account's API endpoint (copilotUrl). Every other key
//     is kept: Copilot writes its own settings here.
//   - config.json: the workdir trusted (no folder-trust dialog); the rest
//     is Copilot's own state (its login in login mode among it).
//   - hooks/agentyard.json: agentyard's hooks; other hook files are kept.
//   - mcp-config.json: the spec owns mcpServers (agentyard's, with a long
//     timeout that its progress keeps open, and the spec's).
//   - copilot-instructions.md: the spec's instructions.
//
// The brief goes in through the sessionStart hook's additionalContext
// (the broker answers the hook), refreshed with a prompt's
// userPromptSubmitted when the mesh changed.
//
// Its credential is a GitHub token, which Copilot sends to the Copilot
// API (api.<plan>.githubcopilot.com) and to api.github.com's
// copilot_internal endpoints. It can do far more than Copilot with it, so
// the sandbox only ever holds a fake: the token is swapped in on the
// Copilot API hosts alone, and api.github.com never gets it from the
// agent. Where the daemon's swap proxy carries the agent's traffic (a dev
// container, gVisor, none) Copilot is pointed at a GitHub host of its own
// (COPILOT_GH_HOST, which only Copilot reads), whose Copilot paths
// (copilot_internal/…, copilot/…) the proxy passes through to GitHub
// from the host with the token (answers.go), and nothing else; so the
// proxy never intercepts api.github.com, and the agent's own tools (gh,
// Go programs that ignore SSL_CERT_FILE) reach it untouched. In a VM
// api.github.com is closed, and Copilot, which won't sign in without
// asking it about the account, asks the VM's own loopback instead
// (APIURLEnv): the daemon's relay brings that to GuestPaths, the few
// read-only paths Copilot needs, answered from the host with the token.
// Its API endpoint is looked up on the host (or auth.copilot.endpoint).
package copilot

import (
	"cmp"
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

func init() { harness.Register(Adapter{}) }

// Adapter is the Copilot CLI's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: copilot.
const Name = "copilot"

// Version is the pinned Copilot CLI (December 2026's stable release).
const Version = "1.0.129"

// MinVersion is the oldest Copilot agentyard runs: the hooks, settings
// and OSC status it relies on were checked on this one.
const MinVersion = "1.0.129"

// releases is where Copilot's builds are, by v<version>/.
const releases = "https://github.com/github/copilot-cli/releases/download/v"

// builds are each platform's archive (one file, copilot or copilot.exe).
var builds = map[string]string{
	"linux/amd64":   "copilot-linux-x64.tar.gz",
	"linux/arm64":   "copilot-linux-arm64.tar.gz",
	"darwin/arm64":  "copilot-darwin-arm64.tar.gz",
	"darwin/amd64":  "copilot-darwin-x64.tar.gz",
	"windows/amd64": "copilot-win32-x64.zip",
	"windows/arm64": "copilot-win32-arm64.zip",
}

// Pins are the SHA-256 of each Copilot archive agentyard knows, by
// version, then "os/arch": the release's SHA256SUMS.txt (there's no
// signature file; the Linux one was checked against it on download).
var Pins = map[string]map[string]string{
	"1.0.129": {
		"linux/amd64":   "b505a3226876543e5f24a20fe00916b80ece8d349a78e7ab6d37dcb368bddf87",
		"linux/arm64":   "cf54443fc1a324fa72eb1a5a94f22f622252b54bf43af7c9d8e892f155ea6701",
		"darwin/arm64":  "27bfe735803d9b3aabfe1d56a56467e25b651314219c57f7c4657742d6cf1397",
		"darwin/amd64":  "43244295147a8cd36826374d5869d2b81bbf54feab27632fc54ac0dc0c6dc4db",
		"windows/amd64": "28efe3638a107a8046ac2ca6ee93d05f1e9fa65051748d2fc0b2d62df94b3eae",
		"windows/arm64": "38eafa7874dab54bb5558056cce5fb1c1247f7197f7aeef54d9f633ce874c8a0",
	},
}

// Build is Copilot's pinned download of version for platform ("os/arch").
func Build(version, platform string) (harness.Artifact, bool) {
	sha, ok := Pins[version][platform]
	if !ok || builds[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: releases + version + "/" + builds[platform], Name: builds[platform], SHA256: sha}, true
}

// Config home and its files, relative to it.
const (
	ConfigEnv        = "COPILOT_HOME"
	GuestHome        = "/state/copilot"
	Settings         = "settings.json"
	ConfigJSON       = "config.json"
	HooksFile        = "hooks/agentyard.json"
	MCPFile          = "mcp-config.json"
	InstructionsFile = "copilot-instructions.md"
)

// ConfigDir is the agent's Copilot home on the host: <state>/copilot.
func ConfigDir(stateDir string) string { return filepath.Join(stateDir, "copilot") }

// CacheEnv and GuestCache: Copilot unpacks its 381 MB package into its
// cache at the first run of a version; a template does that once, here
// (outside the home folder a build clears).
const (
	CacheEnv   = "COPILOT_CACHE_HOME"
	GuestCache = "/opt/copilot/cache"
	guestBin   = "/opt/copilot/bin"
)

// Hosts.
const (
	// APIIndividual is the Copilot API of an individual plan, the default
	// endpoint; business and enterprise plans have their own.
	APIIndividual = "api.individual.githubcopilot.com"
	apiBusiness   = "api.business.githubcopilot.com"
	apiEnterprise = "api.enterprise.githubcopilot.com"
	apiGeneric    = "api.githubcopilot.com"
	// GitHubAPI has the copilot_internal endpoints (the account, its
	// plan's endpoints, managed settings), which get the GitHub token.
	GitHubAPI = "api.github.com"
	// GHHost is the GitHub host Copilot is told it signs in to
	// (GHHostEnv) where the daemon's swap proxy carries its traffic: a
	// name nothing else uses (.invalid never resolves), so the proxy
	// terminates TLS only for Copilot. Copilot then calls api.<GHHost>
	// where it would call api.github.com (AnswerHost).
	GHHost = "copilot.agentyard.invalid"
	// AnswerHost is where that Copilot calls GitHub's API; the proxy
	// passes its Copilot paths (Paths) through to api.github.com.
	AnswerHost = "api." + GHHost
	// GHHostEnv names Copilot's GitHub host (GitHub Enterprise's
	// setting; Copilot reads it ahead of GH_HOST, and gh never does).
	GHHostEnv = "COPILOT_GH_HOST"
	// loginHost runs the sign-in (the OAuth device flow).
	loginHost = "github.com"
	// APIURLEnv is the URL Copilot calls where it would call
	// https://api.github.com; plain http is taken. It isn't in Copilot's
	// documentation: the documented setting, GHHostEnv, takes a host name
	// and always speaks https to it, which a VM's loopback can't answer
	// without the VM trusting a CA of the daemon's. TestITCopilotSignIn
	// fails on a Copilot that no longer reads it.
	APIURLEnv = "COPILOT_DEBUG_GITHUB_API_URL"
)

// APIHosts get the GitHub token, swapped in on egress: the Copilot API
// of every GitHub.com plan, and nothing else.
var APIHosts = []string{APIIndividual, apiBusiness, apiEnterprise, apiGeneric}

// Env keeps Copilot on its pin and quiet: no self-update (which would
// also call api.github.com with the token at every start), no telemetry,
// the proxy from the environment only, and no terminal multiplexer
// integration.
var Env = []string{"COPILOT_AUTO_UPDATE=false", "COPILOT_TELEMETRY_DISABLED=true", "COPILOT_SYSTEM_PROXY=0", "COPILOT_MULTIPLEXER=none"}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is Copilot.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// Credential variables: Copilot reads its token from TokenEnv (ahead of
// every stored login). In a VM, smolvm's placeholder goes in vmTokenEnv
// (unused: smolvm sets the whole Authorization header), and Copilot holds
// VMToken, a fake shaped like a token, since it refuses one that isn't.
const (
	TokenEnv   = "COPILOT_GITHUB_TOKEN"
	vmTokenEnv = "AGENTYARD_COPILOT_TOKEN"
	// VMToken is what Copilot holds in a VM: never a credential.
	VMToken = "gho_smphagentyard0placeholder0swapped0on0egress"
	// tokenPrefix starts the swap proxy's placeholder (a GitHub OAuth
	// token's prefix: Copilot checks only that).
	tokenPrefix = "gho_"
	// keyPrefix starts an API key's: a fine-grained token's.
	keyPrefix = "github_pat_"
)

// TokenFile is the projected host login's token, under <home>/secrets.
const TokenFile = "copilot-token"

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".copilot-key"

// HookEvents are Copilot's hook events agentyard registers (its
// permissionRequest fires before every check, prompted or not, so it says
// nothing; notification is the dialog).
var HookEvents = []string{
	"sessionStart", "userPromptSubmitted", "preToolUse", "preMcpToolCall", "postToolUse", "postToolUseFailure",
	"notification", "subagentStart", "subagentStop", "agentStop", "preCompact", "errorOccurred", "sessionEnd",
}

// mcpTimeout is the agentyard server's per-request timeout (ms). Copilot
// resets it at every progress notification, which the broker sends while
// a2a_send_task waits, and cancels a call at ten times it regardless: so
// a wait=true call can wait out the broker's own cap (an hour).
const mcpTimeout = 30 * 60 * 1000

// PromptFlag, right before the envelope, starts the interactive session
// with that prompt. It goes with the envelope: no envelope, no flag.
const PromptFlag = "-i"

// Continue continues the most recent session.
var Continue = []string{"--continue"}

// quiet are the flags every launch has: no self-update (beside the env,
// which alone leaves a newer cached version running), no telemetry, and
// none of Copilot's built-in MCP servers (GitHub's, with the user's token,
// reading their private repositories).
var quiet = []string{"--no-auto-update", "--disable-client-telemetry", "--disable-builtin-mcps"}

// AuthVars are what a login shell may not change for an unisolated
// Copilot: its token stays the one agentyard chose, its home and its pin.
var AuthVars = []string{TokenEnv, "GH_TOKEN", "GITHUB_TOKEN", ConfigEnv, "COPILOT_AUTO_UPDATE", GHHostEnv}

// ModelHint is a model id the CLI gives as an example.
const ModelHint = "claude-sonnet-4.6"

func (Adapter) Info() harness.Info {
	arts := map[string]map[string]harness.Artifact{}
	for v, byPlatform := range Pins {
		arts[v] = map[string]harness.Artifact{}
		for pl := range byPlatform {
			arts[v][pl], _ = Build(v, pl)
		}
	}
	return harness.Info{
		Name: Name, Label: "GitHub Copilot CLI", Short: "Copilot", Binary: "copilot",
		Detail: "GitHub's coding agent, on your Copilot plan", Vendor: "GitHub",
		Rank: 30, Version: Version, MinVersion: MinVersion, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: ModelHint,
		Models:     []harness.Model{{ID: "", Label: "Default", Detail: "Copilot's own default for your plan"}},
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "Copilot CLI's own: it asks before a shell command or a file write, and agentyard's MCP tools are allowed (--allow-tool)",
			Allow:   "the default, with each allow-list entry as --allow-tool (Copilot's rule syntax, such as shell(git:*))",
			Skip:    "--yolo: it asks for nothing",
		},
		HomeVars: []string{ConfigEnv, CacheEnv},
		Tokens: []string{Name, ".copilot", "copilot-cli", ConfigEnv, CacheEnv, TokenEnv, vmTokenEnv, "COPILOT_AUTO_UPDATE", "COPILOT_TELEMETRY_DISABLED",
			"COPILOT_SYSTEM_PROXY", "COPILOT_MULTIPLEXER", "COPILOT_API_URL", "COPILOT_PROVIDER_BASE_URL", EnvLoginFile, APIIndividual, apiBusiness, apiEnterprise, apiGeneric,
			"githubcopilot.com", "copilot_internal", TokenFile, KeyFile, VMToken, GuestCache, "copilotUrl", GHHostEnv, GHHost, APIURLEnv},
	}
}

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	cfg := ConfigDir(in.StateDir)
	none := in.Isolation == harness.IsolationNone
	home := in.GuestState + "/copilot" // /state/copilot in a sandbox
	if none {
		home = cfg
	}
	c := harness.Config{Home: harness.Home{Host: cfg, Guest: home}, Env: append([]string{HarnessEnv}, Env...)}
	if none {
		c.Env = append(c.Env, ConfigEnv+"="+cfg)
		if home := cmp.Or(in.ToolsHome, in.UserHome); home != "" {
			// Where setup unpacked its package: the user's own cache stays theirs.
			c.Env = append(c.Env, CacheEnv+"="+filepath.Join(home, HostCache))
		}
	} else {
		c.Home.Env = ConfigEnv + "=" + home
		c.Env = append(c.Env, CacheEnv+"="+GuestCache)
	}
	c.AuthMode = in.Auth.Mode
	if c.AuthMode == "" {
		c.AuthMode = harness.AuthReuse
	}
	if c.AuthMode == harness.AuthAPIKey && in.Auth.APIKey == "" {
		c.AuthMode = harness.AuthReuse
	}
	switch in.Isolation {
	case harness.IsolationVM:
		vmAuth(in, &c)
	case harness.IsolationNone:
		hostAuth(in, &c)
	default:
		proxyAuth(in, &c)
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

// vmAuth: in a VM smolvm sets the whole Authorization header on requests
// to the Copilot API, from a file creds writes (Credential.Header), and
// Copilot holds a fake token. api.github.com stays closed; what
// Copilot reads there about the account the daemon answers
// (GuestAnswers), and it's told its API endpoint (render.go).
func vmAuth(in harness.Input, c *harness.Config) {
	var cr harness.Credential
	switch c.AuthMode {
	case harness.AuthAPIKey:
		cr = harness.Credential{Source: in.Auth.APIKey + " (from mesh.yaml auth: a GitHub token with the Copilot Requests permission)",
			File: filepath.Join(in.Home, "secrets", in.Name+KeyFile)}
	case harness.AuthReuse:
		cr = harness.Credential{HostLogin: true, File: filepath.Join(in.Home, "secrets", TokenFile),
			Source: "the host's Copilot login (its Keychain item, its config.json, or the GitHub CLI's token it falls back to): a GitHub token, which never enters the VM"}
	default: // login: the VM's own grant, kept in its state dir
		c.Egress = append(append([]string{}, APIHosts...), GitHubAPI, loginHost)
		return
	}
	cr.Env, cr.Binding, cr.Hosts = vmTokenEnv, "copilot", APIHosts
	cr.Header, cr.HeaderFormat = "Authorization", "Bearer %s"
	cr.InVM = "nothing secret: " + TokenEnv + " is a fake; smolvm sets the Authorization header with the token on requests to " + strings.Join(APIHosts, ", ") +
		"; api.github.com is closed, and the daemon answers what Copilot reads there about the account"
	cr.Answered = true
	c.Credentials = []harness.Credential{cr}
	c.Env = append(c.Env, TokenEnv+"="+VMToken, APIURLEnv+"="+harness.GuestAnswerURL)
	c.Egress = APIHosts
}

// proxyAuth: in a dev container or gVisor the daemon's swap proxy swaps
// the token in on the Copilot API hosts, and passes Copilot's paths of
// its own GitHub host through to GitHub (answers.go); Copilot holds a
// placeholder. Its own sign-in (login) is GitHub's, as it is.
func proxyAuth(in harness.Input, c *harness.Config) {
	cr, ok := proxyCredential(in, c.AuthMode)
	if !ok {
		c.Egress = append(append([]string{}, APIHosts...), GitHubAPI, loginHost)
		return
	}
	c.Egress = append(append([]string{}, APIHosts...), AnswerHost)
	c.Env = append(c.Env, GHHostEnv+"="+GHHost)
	cr.InEnvFile = true
	cr.InVM = "a placeholder (" + TokenEnv + "); the daemon's swap proxy swaps in the token on requests to " + strings.Join(APIHosts, ", ") +
		", and passes GitHub's Copilot paths through to api.github.com with it (Copilot asks " + AnswerHost + "; nothing else of GitHub's gets the token)"
	c.Credentials = []harness.Credential{cr}
}

// hostAuth: an unisolated Copilot holds a placeholder too, the daemon's
// projected login going in through its swap proxy (the same as a
// sandbox's), so it runs with no login of its own in its home. auth:
// login has it sign in in its window.
func hostAuth(in harness.Input, c *harness.Config) {
	cr, ok := proxyCredential(in, c.AuthMode)
	if !ok {
		c.AuthNote = "Copilot's own login: sign in once in the agent's window (/login); it's kept in its state dir"
		return
	}
	cr.InVM = "nothing secret: " + TokenEnv + " is a placeholder the daemon's swap proxy replaces on requests to " + strings.Join(APIHosts, ", ") +
		"; the proxy passes GitHub's Copilot paths through to api.github.com with the token (Copilot asks " + AnswerHost + ", so api.github.com is never intercepted, and nothing else of GitHub's gets the token)"
	c.Credentials = []harness.Credential{cr}
	c.Env = append(c.Env, GHHostEnv+"="+GHHost)
	c.HostUnset = []string{"GH_TOKEN", "GITHUB_TOKEN"}
	if c.AuthMode == harness.AuthAPIKey {
		c.AuthNote = "the API key mesh.yaml names, swapped in by the daemon's proxy; Copilot holds a placeholder"
	} else {
		c.AuthNote = "this machine's Copilot login, swapped in by the daemon's proxy; Copilot holds a placeholder"
	}
}

func proxyCredential(in harness.Input, mode string) (harness.Credential, bool) {
	switch mode {
	case harness.AuthAPIKey:
		return harness.Credential{Env: TokenEnv, Binding: "copilot", Hosts: APIHosts, Prefix: keyPrefix,
			Source: in.Auth.APIKey + " (from mesh.yaml auth: a GitHub token with the Copilot Requests permission)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile)}, true
	case harness.AuthReuse:
		return harness.Credential{Env: TokenEnv, Binding: "copilot", Hosts: APIHosts, Prefix: tokenPrefix, HostLogin: true,
			Source: "the host's Copilot login (its Keychain item, its config.json, or the GitHub CLI's token it falls back to): a GitHub token, never in the sandbox",
			File:   filepath.Join(in.Home, "secrets", TokenFile)}, true
	}
	return harness.Credential{}, false
}

// HasConversation reports whether the Copilot home holds a session to
// continue (each keeps an events log under session-state).
func (Adapter) HasConversation(stateDir, _ string) bool {
	m, _ := filepath.Glob(filepath.Join(ConfigDir(stateDir), "session-state", "*", "events.jsonl"))
	return len(m) > 0
}

// launch is Copilot's command line: quiet, the model, the permission mode
// (agentyard's own MCP tools are always allowed), and the envelope with
// -i, so it is the first turn of an interactive session.
func launch(in harness.Input, cont bool) harness.Launch {
	exe := "copilot"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := append([]string{exe}, quiet...)
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, "--yolo")
	} else {
		argv = append(argv, "--allow-tool", in.Agentyard.Name)
		if in.Permissions.Mode == harness.PermAllow {
			for _, r := range in.Permissions.Allow {
				argv = append(argv, "--allow-tool", r)
			}
		}
	}
	if cont {
		argv = append(argv, Continue...)
	}
	l := harness.Launch{Argv: append(argv, PromptFlag, harness.Envelope), Continue: Continue, PromptFlag: PromptFlag}
	if in.Isolation == harness.IsolationNone {
		l.Keep = AuthVars
	}
	return l
}

// render is the files the adapter renders into <state>/copilot.
// Unisolated, nothing merges them but the host's writer, which joins
// MergeTop files by their top-level keys.
func render(in harness.Input, cfg, mode string) ([]harness.File, error) {
	none := in.Isolation == harness.IsolationNone
	keys := harness.MergeKeys
	if none {
		keys = harness.MergeTop
	}
	// connectors are the account's own MCP servers, kept on GitHub: like
	// the built-in ones (quiet), not an agent's. With its GitHub host
	// agentyard's (GHHost) Copilot can't load them either, and says so in
	// every new window.
	st := map[string]any{
		"autoUpdate": false, "banner": "never", "remoteExport": false, "memory": false, "connectors": false,
		"storeTokenPlaintext": true, "ide": map[string]any{"autoConnect": false},
	}
	purpose := "merged: self-update, banner, session export, memory, the account's Connectors and IDE auto-connect off, the token in plaintext"
	if in.Model != "" {
		st["model"] = in.Model
		purpose += ", model " + in.Model
	}
	if in.Isolation == harness.IsolationVM && mode != harness.AuthLogin {
		// A VM's Copilot reaches the Copilot API itself, at the account's
		// own endpoint. mesh.yaml's auth.copilot.endpoint names it, or the
		// host's lookup of its login replaces the default at spawn (an
		// API key has none: the individual plan's, unless it's named).
		switch {
		case in.Auth.Endpoint != "":
			st["copilotUrl"] = strings.TrimSuffix(in.Auth.Endpoint, "/")
			purpose += ", copilotUrl " + st["copilotUrl"].(string) + " (from mesh.yaml auth)"
		case mode == harness.AuthReuse:
			st["copilotUrl"] = DefaultEndpoint
			purpose += ", copilotUrl (the account's API endpoint, looked up on the host)"
		default:
			st["copilotUrl"] = DefaultEndpoint
			purpose += ", copilotUrl " + DefaultEndpoint + " (an individual plan's; name a business or enterprise one with auth: { copilot: { endpoint: … } })"
		}
	}
	settings, err := marshal(st)
	if err != nil {
		return nil, err
	}
	config, err := marshal(map[string]any{"trustedFolders": []string{in.Workdir}})
	if err != nil {
		return nil, err
	}
	hooks, err := hooksJSON(in.HookExe)
	if err != nil {
		return nil, err
	}
	mcp, err := mcpJSON(in)
	if err != nil {
		return nil, err
	}
	out := []harness.File{
		{Rel: Settings, Purpose: purpose, Content: settings, Merge: keys},
		{Rel: ConfigJSON, Purpose: "merged: " + in.Workdir + " trusted (Copilot's own state is kept)", Content: config, Merge: keys},
		{Rel: HooksFile, Purpose: fmt.Sprintf("agentyard's hooks (%d events); other hook files are kept", len(HookEvents)), Content: hooks, Merge: harness.MergeReplace},
		{Rel: MCPFile, Purpose: "MCP servers: agentyard (a 30-minute timeout its progress keeps open) and the spec's", Content: mcp, Merge: keys},
	}
	switch {
	case in.Instructions != "":
		out = append(out, harness.File{Rel: InstructionsFile, Purpose: "the spec's instructions (the repo's own AGENTS.md and .github/copilot-instructions.md are still read)",
			Content: InstructionsHeader + in.Instructions, Merge: harness.MergeOwned})
	case none:
		// Written as planned, nothing removes an old one: an empty one.
		out = append(out, harness.File{Rel: InstructionsFile, Purpose: "no instructions in the spec", Merge: harness.MergeOwned})
	}
	for i := range out {
		out[i].Path = filepath.Join(cfg, filepath.FromSlash(out[i].Rel))
	}
	return out, nil
}

// InstructionsHeader marks a copilot-instructions.md agentyard wrote, so
// it's removed again when the spec drops its instructions.
const InstructionsHeader = "<!-- agentyard: rendered from the agent spec's instructions at every start; edits here are overwritten -->\n"

// HookCommand is the guest relay for one Copilot hook event (exe names
// agentyard, as a shell word).
func HookCommand(exe, event string) string { return exe + " guest hook --harness copilot " + event }

func hooksJSON(exe string) (string, error) {
	hooks := map[string]any{}
	for _, ev := range HookEvents {
		cmd := HookCommand(exe, ev)
		h := map[string]any{"type": "command", "bash": cmd, "powershell": powershell(cmd), "timeoutSec": 10}
		hooks[ev] = []any{h}
	}
	return marshal(map[string]any{"version": 1, "hooks": hooks})
}

// powershell is a command line for PowerShell, which runs a quoted
// program only after &.
func powershell(cmd string) string {
	if strings.HasPrefix(cmd, "'") || strings.HasPrefix(cmd, `"`) {
		return "& " + cmd
	}
	return cmd
}

func mcpJSON(in harness.Input) (string, error) {
	ay := in.Agentyard
	k, v, _ := strings.Cut(HarnessEnv, "=")
	servers := map[string]any{
		ay.Name: map[string]any{
			"type": "local", "command": ay.Command[0], "args": ay.Command[1:],
			"env": map[string]string{k: v}, "tools": []string{"*"}, "timeout": mcpTimeout,
		},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			servers[m.Name] = map[string]any{"type": "http", "url": m.URL, "tools": []string{"*"}}
		default:
			srv := map[string]any{"type": "local", "command": m.Command[0], "args": m.Command[1:], "tools": []string{"*"}}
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

func knownVersions() []string {
	var out []string
	for v := range Pins {
		out = append(out, v)
	}
	slices.Sort(out)
	return out
}

// tarball is the Linux archive's name for arch (its GOARCH).
func tarball(arch string) string { return path.Base(builds["linux/"+arch]) }
