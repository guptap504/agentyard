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
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"slices"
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
const Version = "0.179.0"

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
	sha, ok := Pins[version][platform]
	if !ok || triples[platform] == "" {
		return harness.Artifact{}, false
	}
	name := "codex-package-" + triples[platform] + ".tar.gz"
	return harness.Artifact{URL: releases + version + "/" + name, Name: name, SHA256: sha}, true
}

// downloadHosts are where a build downloads the package from: GitHub and
// its release-asset CDN.
var downloadHosts = []string{"github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}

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
	arts := map[string]map[string]harness.Artifact{}
	for v, byPlatform := range Pins {
		arts[v] = map[string]harness.Artifact{}
		for pl := range byPlatform {
			arts[v][pl], _ = Package(v, pl)
		}
	}
	return harness.Info{
		Name: Name, Label: "Codex CLI", Short: "Codex", Binary: "codex",
		Detail: "OpenAI's coding agent", Vendor: "OpenAI",
		Rank: 20, Version: Version, MinVersion: MinVersion, Artifacts: arts, ModelHint: ModelHint,
		Models:     []harness.Model{{ID: "", Label: "Default", Detail: "the Codex CLI's own default for your plan"}},
		ListModels: listModels,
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
	out := harness.Install{
		Layer: &harness.Layer{
			Title: "Codex CLI", Version: versionRE(), Bin: []string{"bin"}, Hosts: downloadHosts,
			Fill: func(v, arch string) string { return layerFill(v, arch) },
		},
		Host: hostInstall(),
	}
	script, err := TemplateScript(in.Version)
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// versionRE matches the versions agentyard has pins for: only those can
// be tool layers.
func versionRE() string {
	var vs []string
	for v := range Pins {
		vs = append(vs, strings.ReplaceAll(v, ".", `\.`))
	}
	slices.Sort(vs)
	return "^(" + strings.Join(vs, "|") + ")$"
}

// linuxCase is the sh case statement picking the Linux package for this
// machine's architecture (from $arch, uname -m or a GOARCH), setting u
// (its URL), f (its name) and sha.
func linuxCase(version, on string) (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "case %s in\n", on)
	n := 0
	for _, arch := range []string{"amd64", "arm64"} {
		art, ok := Package(version, "linux/"+arch)
		if !ok {
			continue
		}
		n++
		m := map[string]string{"amd64": "x86_64|amd64", "arm64": "aarch64|arm64"}[arch]
		fmt.Fprintf(&b, "%s) u=%s f=%s sha=%s ;;\n", m, art.URL, art.Name, art.SHA256)
	}
	if n == 0 {
		return "", fmt.Errorf("codex: agentyard has no pinned Linux build of Codex %s (it knows %s)", version, strings.Join(knownVersions(), ", "))
	}
	b.WriteString("*) echo \"agentyard has no pinned Codex " + version + " for this architecture\" >&2; exit 1 ;;\nesac\n")
	return b.String(), nil
}

// TemplateScript is the init.sh part that installs Codex when it isn't a
// tool layer: the pinned package for the build's architecture,
// sha-checked, unpacked to /opt/codex, and codex on the PATH. It runs as
// root.
func TemplateScript(version string) (string, error) {
	if version == "" {
		version = Version
	}
	sel, err := linuxCase(version, `"$(uname -m)"`)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString("# Codex CLI " + version + " for Linux: the pinned package for this machine's architecture, sha-checked.\n")
	b.WriteString(sel)
	b.WriteString(`curl -fsSL -o "/tmp/$f" "$u"
echo "$sha  /tmp/$f" | sha256sum -c -
mkdir -p /opt/codex
tar -xzf "/tmp/$f" -C /opt/codex --exclude=codex-resources/voice
rm -f "/tmp/$f"
ln -sf /opt/codex/bin/codex /usr/local/bin/codex
`)
	fmt.Fprintf(&b, "su - agent -c 'codex --version' | grep -F %s\n", shellQuote(version))
	// What a run leaves in a home (its own clean-up, so other harnesses'
	// templates don't change).
	b.WriteString("rm -rf /home/agent/.codex /root/.codex\n")
	return b.String(), nil
}

// layerFill fills Codex's tool layer: the pinned package for arch,
// sha-checked and unpacked into $L (bin/codex and its helpers).
func layerFill(version, arch string) string {
	sel, err := linuxCase(version, `"$ARCH"`)
	if err != nil {
		return "echo " + shellQuote(err.Error()) + " >&2; exit 1"
	}
	_ = arch // the case reads $ARCH
	return sel + `curl -fsSL -o "/tmp/$f" "$u"
echo "$sha  /tmp/$f" | sha256sum -c -
tar -xzf "/tmp/$f" -C "$L" --exclude=codex-resources/voice
rm -f "/tmp/$f"
"$L/bin/codex" --version | grep -F ` + shellQuote(version)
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
		if c.AuthMode == harness.AuthReuse && hostKey(in.Auth) {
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
		if hostKey(in.Auth) {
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
	case hostKey(in.Auth):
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

// hostKey reports whether the host Codex's login is an API key (what
// the daemon last found), so reuse sends a key to the API host rather
// than a ChatGPT token.
func hostKey(a harness.AuthInput) bool {
	if a.HostMeta == nil {
		return false
	}
	m, ok := a.HostMeta()
	return ok && m.Kind == harness.KindAPIKey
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

// homeFile is the path of a file in the Codex home as Codex sees it
// (slash-separated in a sandbox, the host's own unisolated).
func homeFile(in harness.Input, home, rel string) string {
	if in.Isolation == harness.IsolationNone {
		return filepath.Join(home, filepath.FromSlash(rel))
	}
	return path.Join(home, rel)
}
