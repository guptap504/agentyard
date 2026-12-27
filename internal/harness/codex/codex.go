// Package codex is the OpenAI Codex CLI harness adapter (PLAN.md §2.2),
// for every isolation: a microVM, gVisor, a dev container, and none (on
// macOS, Linux and Windows).
//
// Codex keeps everything in CODEX_HOME, which agentyard points at
// <state>/codex: the agent's state, so it survives instance recreation,
// and on the host never the user's own ~/.codex. Before Codex starts,
// agentyard renders into it from the host (render.go):
//
//   - config.toml: agentyard's keys merged in (Codex writes its own back
//     into this file: trust answers, dismissed notices, hook trust), the
//     rest kept. Update checks, analytics, feedback, OpenTelemetry, the
//     app-server daemon, plugins and ChatGPT apps are off; the workdir is
//     trusted; agentyard's MCP server (and the spec's) with a tool timeout
//     past the longest wait and no approval prompt; agentyard's hooks
//     trusted by their hashes, so Codex runs them without asking.
//   - hooks.json: agentyard's hooks, each running `agentyard guest hook
//     --harness codex <event>`.
//   - AGENTS.md: the spec's instructions (the repo's own AGENTS.md is
//     still read).
//   - auth.json: the login Codex sees. Reusing the host's ChatGPT login,
//     it holds the credential placeholder as its access token, no refresh
//     token, and an unsigned id_token with the login's non-secret claims;
//     with an API key, the placeholder as the key. The real token is
//     swapped in on egress (smolvm in a VM, the daemon's swap proxy
//     elsewhere), so a sandbox never holds it.
//
// The brief goes in through the SessionStart hook's additionalContext
// (the broker answers the hook), which Codex runs at the first prompt.
// Codex fires no hook at launch, so its window title stands for its
// status: a spinner while it works, "[ ! ] Action Required" when it asks.
package codex

import (
	"context"
	"path"
	"path/filepath"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

func init() { harness.Register(Adapter{}) }

// Adapter is Codex's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: codex.
const Name = "codex"

// Version is the pinned Codex CLI (its release tag is rust-v<Version>).
const Version = "0.180.0"

// MinVersion is the oldest Codex agentyard runs: its config keys, hook
// trust hashes and title are as checked for this version.
const MinVersion = "0.179.0"

// releases is where Codex's builds are, by "rust-v<version>/".
const releases = "https://github.com/openai/codex/releases/download/rust-v"

// triples are each platform's Rust target in the package names.
var triples = map[string]string{
	"linux/amd64":   "x86_64-unknown-linux-musl",
	"linux/arm64":   "aarch64-unknown-linux-musl",
	"darwin/arm64":  "aarch64-apple-darwin",
	"darwin/amd64":  "x86_64-apple-darwin",
	"windows/amd64": "x86_64-pc-windows-msvc",
	"windows/arm64": "aarch64-pc-windows-msvc",
}

// Pins are the SHA-256 of each Codex package agentyard knows, by version,
// then "os/arch": the release's codex-package_SHA256SUMS (the same as
// GitHub's asset digests). The package is what Codex's own installers
// install: bin/codex and its helpers.
var Pins = map[string]map[string]string{
	"0.180.0": {
		"linux/amd64":   "2cb8bcc392ab7d5a18e767bbd7350fbd88d499ada25d6ba7baaf33dc10b70cb2",
		"linux/arm64":   "bb96fb69894e0047233cb116a231cb14048c48245dd3a78cc4133925e5c580d8",
		"darwin/arm64":  "5f97f7d00c22de7823bfd2da5561a0f76c444749b7b0917fd6ffaa33831934b1",
		"darwin/amd64":  "e3f772f590c2faf3bfee44c96b3c24f6491cc5b142356a32a567110afede27de",
		"windows/amd64": "d2a45511115ca306fe7827d55e202af3ac25a200962a6ac4cdbb35a621dcfa8b",
		"windows/arm64": "9cffd269f31e71f7910ce3f1517a272a931cd9a57fedc087a6e31dbae67130bd",
	},
	"0.179.0": {
		"linux/amd64":   "415bdd1152999b6d54c36986fb8f0b6fcf0ed6dfd1fdeab6f3137273cf1eb3cf",
		"linux/arm64":   "2e03124a73bd05e332fca1d82beccdcdc05890ec3629fba919aa4044bec7d179",
		"darwin/arm64":  "f5ddaf7d46079c0129c96a7f338aaa45720dc01ff0c27354c211e7beeecc9333",
		"darwin/amd64":  "5010d99ff76640592280ef1a9af4b784ea7dd035baddca03894bc32892c03f61",
		"windows/amd64": "8de841b1c6a3615a95f573ea20825d8b1f7f3c545a8dc6ebc5c1e0fcb0c1cf16",
		"windows/arm64": "0e5247554fdec87255c6c3d660e9f73ed5ed2d5728480d93fc808a7c3778ce6c",
	},
}

// Package is Codex's pinned package of version for platform ("os/arch").
func Package(version, platform string) (harness.Artifact, bool) {
	sum := harness.SumOf(Name, Pins, version, platform)
	if sum == "" || triples[platform] == "" {
		return harness.Artifact{}, false
	}
	name := "codex-package-" + triples[platform] + ".tar.gz"
	return harness.Artifact{URL: releases + version + "/" + name, Name: name, Sum: sum}, true
}

// newest is the newest Codex out.
func newest(ctx context.Context, get harness.Fetch) (harness.Release, error) {
	files := map[string]string{}
	for p, t := range triples {
		files[p] = "codex-package-" + t + ".tar.gz"
	}
	return harness.GitHubRelease(ctx, get, "openai/codex", "rust-v", files)
}

// HomeEnv points Codex at its config home.
const HomeEnv = "CODEX_HOME"

// ConfigDir is the agent's Codex home on the host: <state>/codex.
func ConfigDir(stateDir string) string { return filepath.Join(stateDir, "codex") }

// Rendered files, relative to the Codex home.
const (
	ConfigFile       = "config.toml"
	HooksFile        = "hooks.json"
	InstructionsFile = "AGENTS.md"
	AuthFile         = "auth.json"
)

// Hosts.
const (
	ChatGPTHost = "chatgpt.com"     // ChatGPT-login inference (backend-api/codex) and account calls
	APIHost     = "api.openai.com"  // API-key inference
	AuthHost    = "auth.openai.com" // login and refresh: only ever allowed in login mode
)

// ChatGPTPaths are where on ChatGPTHost a reused ChatGPT login goes
// (Codex 0.179's chatgpt_base_url is chatgpt.com/backend-api): its
// inference (codex/responses, codex/models) and its account calls
// (wham/accounts/check, usage, settings…). Nothing else there gets the
// token, so an agent can't use it for the rest of ChatGPT (conversations,
// files, connectors); plugins and apps, under ps/, are off.
var ChatGPTPaths = []string{"/backend-api/codex", "/backend-api/wham"}

// loginPaths limits a reused login to ChatGPTPaths.
func loginPaths() map[string][]string { return map[string][]string{ChatGPTHost: ChatGPTPaths} }

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is Codex.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// guestVars are the variables agentyard's MCP server needs from the
// agent's environment: Codex starts MCP servers with only a few of its
// own, plus those it's told to pass (env_vars).
var guestVars = []string{"AGENTYARD_SOCK", "AGENTYARD_STATE", "AGENTYARD_AGENT"}

// mcpTimeout is the agentyard server's tool_timeout_sec: past the longest
// a2a_send_task wait (60 minutes). Codex's own default is 300 s, and
// progress doesn't extend it.
const mcpTimeout = 3720

// ModelHint is a model id the CLI gives as an example.
const ModelHint = "gpt-5.5-codex"

func (Adapter) Info() harness.Info {
	return harness.Info{
		Name: Name, Label: "Codex CLI", Short: "Codex", Binary: "codex",
		Detail: "OpenAI's coding agent", Vendor: "OpenAI",
		Rank: 20, Version: Version, MinVersion: MinVersion, Artifacts: harness.ArtifactsOf(Pins, Package), ModelHint: ModelHint,
		Models:     []harness.Model{{ID: "", Label: "Default", Detail: "the Codex CLI's own default for your plan"}},
		ListModels: listModels, Newest: newest,
		Check:      harness.Check{Key: "sk-proj-made-up-for-the-check-0000000000000000000000", Model: "gpt-5.5"},
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "approval on-request in Codex's own workspace-write sandbox: commands and edits inside the workspace run without asking, and it asks before going outside it (another folder, the network)",
			Allow:   "as default: Codex has no allow list agentyard can render, so the list isn't applied (the plan warns)",
			Skip:    "--dangerously-bypass-approvals-and-sandbox: it asks for nothing, and no sandbox of its own",
		},
		HomeVars: []string{HomeEnv},
		Tokens: []string{Name, HomeEnv, ".codex", ChatGPTHost, APIHost, AuthHost, tokenEnv, keyEnv, EnvLoginFile, TokenFile, KeyFile,
			"codex-package"},
	}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	return harness.Install{
		Layer: harness.Linux{Title: "Codex CLI", Binary: "codex", Artifact: Package, Program: "bin/codex", Exclude: "codex-resources/voice"}.Layer(),
		Host:  hostInstall(cmp(in.Version, Version)),
	}, nil
}

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	cfg := ConfigDir(in.StateDir)
	none := in.Isolation == harness.IsolationNone
	home := in.GuestState + "/codex" // where Codex sees it: /state/codex
	if none {
		home = cfg
	}
	c := harness.Config{Home: harness.Home{Host: cfg, Guest: home}, Env: []string{HarnessEnv}}
	if none {
		c.Env = append(c.Env, HomeEnv+"="+home)
		hostAuth(in, &c)
	} else {
		c.Home.Env = HomeEnv + "=" + home
		c.AuthMode, c.AuthNote = AuthMode(in.Auth, in.StateDir)
		c.Credentials = credential(in, c.AuthMode)
		c.Egress = egress(c.AuthMode)
		if c.AuthMode == harness.AuthReuse && in.Auth.HostKey() {
			c.Egress = egress(harness.AuthAPIKey)
		}
	}
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	if in.Permissions.Mode == harness.PermAllow && len(in.Permissions.Allow) > 0 {
		c.Warnings = append(c.Warnings, "permissions: allow: Codex has no allow list agentyard can render, so "+strings.Join(in.Permissions.Allow, ", ")+
			" isn't applied and it asks as under default (on-request, in its own workspace-write sandbox)")
	}
	files, err := render(in, cfg, home, c.AuthMode)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && a.HasConversation(in.StateDir, in.Workdir) && (in.HasConversation || none)
	c.Launch = launch(in, c.Continues)
	return c, nil
}

// HasConversation reports whether the Codex home holds a session
// (sessions/YYYY/MM/DD/rollout-*.jsonl), so resume --last has something
// to continue. (With none in the folder it starts a new one anyway.)
func (Adapter) HasConversation(stateDir, _ string) bool {
	m, _ := filepath.Glob(filepath.Join(ConfigDir(stateDir), "sessions", "*", "*", "*", "rollout-*.jsonl"))
	return len(m) > 0
}

// Credential variables and files.
const (
	tokenEnv = "AGENTYARD_CODEX_TOKEN" // the reused ChatGPT login's placeholder
	keyEnv   = "AGENTYARD_CODEX_KEY"   // the API key's placeholder
	// TokenFile is the projected host login's access token, under
	// <home>/secrets.
	TokenFile = "codex-access-token"
	// KeyFile is the suffix of an agent's API key file in the secrets
	// folder.
	KeyFile = ".openai-api-key"
)

// keyPrefix starts an API key placeholder from the swap proxy, so it
// looks like an OpenAI key.
const keyPrefix = "sk-"

// credential is the secret binding for mode in a sandbox (none for
// login): smolvm's --credential in a VM, the daemon's swap proxy in a dev
// container or gVisor. Either way the placeholder is rendered into
// auth.json, never put in the environment Codex's tools see.
func credential(in harness.Input, mode string) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	swap := "smolvm swaps"
	if !vm {
		swap = "the daemon's swap proxy swaps"
	}
	switch mode {
	case harness.AuthAPIKey:
		c := harness.Credential{
			Env: keyEnv, Binding: "openai", Hosts: []string{APIHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder (the OPENAI_API_KEY in " + AuthFile + "); " + swap + " in the key on requests to " + APIHost,
		}
		if !vm {
			c.Prefix = keyPrefix
		}
		return []harness.Credential{c}
	case harness.AuthReuse:
		if in.Auth.HostKey() {
			c := reusedKey(in)
			c.InVM = "a placeholder (the OPENAI_API_KEY in " + AuthFile + "); " + swap + " in the host Codex's key on requests to " + APIHost
			if !vm {
				c.Prefix = keyPrefix
			}
			return []harness.Credential{c}
		}
		where := ChatGPTHost + strings.Join(ChatGPTPaths, ", ") + " (other paths there are refused)"
		if vm {
			where = ChatGPTHost + " (smolvm can't keep it to " + strings.Join(ChatGPTPaths, ", ") + ")"
		}
		return []harness.Credential{{
			Env: tokenEnv, Binding: "codex", Hosts: []string{ChatGPTHost}, HostLogin: true, Paths: loginPaths(),
			Source: "the host's Codex login (~/.codex/auth.json): access token only, never the refresh token; rewritten when the host Codex refreshes it",
			File:   filepath.Join(in.Home, "secrets", TokenFile),
			InVM:   "a placeholder (the access_token in " + AuthFile + ", with no refresh token); " + swap + " in the token on requests to " + where,
		}}
	}
	return nil
}

// hostAuth is how an unisolated Codex logs in. Its home is the agent's
// state dir, never ~/.codex, so it can't use the account's login in place
// (two Codexes refreshing one login with different locks would log the
// user out: its refresh tokens are single-use). With an API key, or the
// account's own Codex login reused, Codex holds a placeholder the
// daemon's swap proxy replaces: the same files and refresh as a sandboxed
// agent's. With neither, Codex shows its sign-in screen, and that login
// is kept in the agent's state dir.
func hostAuth(in harness.Input, c *harness.Config) {
	file := func(name string) string { return filepath.Join(in.Home, "secrets", name) }
	switch {
	case in.Auth.Mode == harness.AuthAPIKey && in.Auth.APIKey != "":
		c.AuthMode, c.AuthNote = harness.AuthAPIKey, "the API key mesh.yaml names, swapped in by the daemon's proxy; Codex holds a placeholder"
		c.Credentials = []harness.Credential{{Env: keyEnv, Binding: "openai", Prefix: keyPrefix, Hosts: []string{APIHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)", File: file(in.Name + KeyFile),
			InVM: "nothing secret: the key in " + AuthFile + " is a placeholder the daemon's swap proxy replaces on requests to " + APIHost}}
	case in.Auth.Mode == harness.AuthLogin:
		c.AuthMode, c.AuthNote = harness.AuthLogin, "Codex's own login: sign in once in the agent's window (kept in its state dir)"
	case in.Auth.HostKey():
		c.AuthMode = harness.AuthReuse
		c.AuthNote = "this account's own Codex API key, swapped in by the daemon's proxy; Codex holds a placeholder"
		cr := reusedKey(in)
		cr.Prefix = keyPrefix
		cr.InVM = "nothing secret: the key in " + AuthFile + " is a placeholder the daemon's swap proxy replaces on requests to " + APIHost
		c.Credentials = []harness.Credential{cr}
	default:
		c.AuthMode = harness.AuthReuse
		c.AuthNote = "this account's own Codex login (~/.codex/auth.json), its access token swapped in by the daemon's proxy; Codex holds a placeholder and never refreshes it"
		c.Credentials = []harness.Credential{{Env: tokenEnv, Binding: "codex", Hosts: []string{ChatGPTHost}, HostLogin: true, Paths: loginPaths(),
			Source: "this account's Codex login: access token only, never the refresh token; rewritten when your own Codex refreshes it",
			File:   file(TokenFile),
			InVM: "nothing secret: the access_token in " + AuthFile + " is a placeholder the daemon's swap proxy replaces on requests to " +
				ChatGPTHost + strings.Join(ChatGPTPaths, ", ") + " (other paths there are refused)"}}
	}
}

// reusedKey is the binding of the host Codex's own API key.
func reusedKey(in harness.Input) harness.Credential {
	return harness.Credential{
		Env: keyEnv, Binding: "codex", Hosts: []string{APIHost}, HostLogin: true,
		Source: "the host Codex's API key (its auth.json or OS store), re-read from the host at every start",
		File:   filepath.Join(in.Home, "secrets", TokenFile),
	}
}

// egress is the harness's own hosts for mode. auth.openai.com is only
// ever reachable in login mode, so a sandbox can never refresh a reused
// login.
func egress(mode string) []string {
	switch mode {
	case harness.AuthAPIKey:
		return []string{APIHost}
	case harness.AuthReuse:
		return []string{ChatGPTHost}
	}
	return []string{ChatGPTHost, AuthHost, APIHost}
}

// Continue continues the folder's last session (with none, Codex starts
// a new one).
var Continue = []string{"resume", "--last"}

// skipFlag runs Codex with no approvals and no sandbox of its own (the
// agent's sandbox, or the user's choice unisolated, is the boundary).
const skipFlag = "--dangerously-bypass-approvals-and-sandbox"

// AuthVars are what a login shell may not change for an unisolated
// Codex: its home stays the agent's.
var AuthVars = []string{HomeEnv, "OPENAI_API_KEY", "OPENAI_BASE_URL"}

// launch is Codex's command line: the first prompt is its last argument
// (an interactive session, never codex exec), and resume --last
// continues the folder's last session.
func launch(in harness.Input, cont bool) harness.Launch {
	exe := "codex"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := []string{exe}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, skipFlag)
	}
	if cont {
		argv = append(argv, Continue...)
	}
	l := harness.Launch{Argv: append(argv, harness.Envelope), Continue: Continue}
	if in.Isolation == harness.IsolationNone {
		l.Keep = AuthVars
	}
	return l
}

// homeFile is the path of a file in the Codex home as Codex sees it
// (slash-separated in a sandbox, the host's own unisolated).
func homeFile(in harness.Input, home, rel string) string {
	if in.Isolation == harness.IsolationNone {
		return filepath.Join(home, filepath.FromSlash(rel))
	}
	return path.Join(home, rel)
}
