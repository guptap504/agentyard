// Package agy is the Google Antigravity CLI (agy) harness adapter (spike
// P9, PLAN.md §2.2), for every isolation: a microVM, gVisor, a dev
// container, and none (on macOS, Linux and Windows).
//
// agy keeps everything in its gemini dir, which agentyard points at
// <state>/gemini with agy's --gemini_dir flag: the agent's state, so it
// survives instance recreation, and on the host never the user's own
// ~/.gemini. (A sandbox's ~/.gemini is a symlink to it too, for a shell
// that runs agy by hand.) Before agy starts, agentyard renders into it
// from the host (render.go):
//
//   - antigravity-cli/settings.json: the workdir trusted, modelProvider
//     gemini with an API key (removed otherwise), permissions.allow from
//     the spec. Every other key is kept: agy writes its own "always allow"
//     rules here.
//   - agentyard-settings.json: agentyard's keys again, passed with
//     --settings, which agy applies for the session and never saves.
//   - antigravity-cli/cache/onboarding.json: the first-run screens done.
//   - config/hooks.json: the named hook "agentyard"; others are kept.
//   - config/mcp_config.json: the spec owns mcpServers (agentyard with the
//     a2a tools eager and a2a_send_task in the background, plus the spec's
//     servers). It's validated first: agy silently skips a server it
//     can't read.
//   - antigravity-cli/antigravity-oauth-token (auth reuse in a sandbox):
//     the login agy sees, with the sandbox's credential placeholder as its
//     access token and no refresh token. Unisolated, agy reads the user's
//     own login from the OS keyring in place, and nothing is copied.
//
// The brief and the spec's instructions go in through the SessionStart
// hook's injectSteps (the broker answers the hook), not a file.
package agy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

func init() { harness.Register(Adapter{}) }

// Adapter is agy's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: agy.
const Name = "agy"

// Version is the pinned agy: the Homebrew cask's "<version>,<build>"
// pair with the comma as a dash, as in its download URL.
const Version = "1.6.1-5833254750781440"

// MinVersion is the oldest agy agentyard runs: before 1.5.30 a PreToolUse
// hook printing {} (as agentyard's does) denied the tool.
const MinVersion = "1.5.30"

// bucket is where agy's builds are, by "<version>-<build>/".
const bucket = "https://storage.googleapis.com/antigravity-public/antigravity-cli/"

// builds are each platform's build under <version>-<build>/ in bucket
// (the same for every version so far).
var builds = map[string]string{
	"linux/amd64":   "linux-x64/cli_linux_x64.tar.gz",
	"linux/arm64":   "linux-arm/cli_linux_arm64.tar.gz",
	"darwin/arm64":  "darwin-arm/cli_mac_arm64.tar.gz",
	"darwin/amd64":  "darwin-x64/cli_mac_x64.tar.gz",
	"windows/amd64": "windows-x64/cli_windows_x64.exe",
	"windows/arm64": "windows-arm/cli_windows_arm64.exe",
}

// Pins are the SHA-256 of each agy build agentyard knows, by version, then
// "os/arch": the Homebrew cask's per-arch list for Linux and macOS; the
// cask has no Windows entry, so those were computed from the download and
// checked against the auto-updater manifest's SHA-512 (Windows builds are
// also Authenticode-signed by Google LLC, which the host install checks).
var Pins = map[string]map[string]string{
	"1.6.1-5833254750781440": {
		"linux/amd64":   "773d7e6bdcd48d5d522e09ffa100b56d3247a95d570f41ad72fe4ce4dd2f963b",
		"linux/arm64":   "ca5075ade756035c111c4e7a94387e28aa51d07e2eba7f3cdebd44a01ae895aa",
		"darwin/arm64":  "9308bbf606a651a87bce3aa554c29aad4f4e3f7cec3af0c1b1099a7446dfccaf",
		"darwin/amd64":  "09c458affd73bce52fb1336bd94795401dfafa2c8dbadb176ce48df89072b5a2",
		"windows/amd64": "d198efc2f2b164e5f8662646967354df2ff73f7d36180ff4d5d9833a2190060b",
		"windows/arm64": "06f312f650e2154b92ab075b318b427d5cbab3b48785658cc3680a3c9ab04c8a",
	},
	"1.5.32-6473668667244544": {
		"linux/amd64":   "e27ebe5049e0dd31d5d7340ac02375e15cacc892e879050343ad2446ffb35a5b",
		"linux/arm64":   "81645d3773b58e47a172b714110cc86ac98ff3533d60bd6169b736234817fa32",
		"darwin/arm64":  "635d63a0ef40890a9f5ed2079278925e3de568ae543e777309ead23b33699c82",
		"darwin/amd64":  "788ffe1d0044d2b927a3764d51abbc60d2a03cb45882489d4f149dfd473db992",
		"windows/amd64": "bf14c83056131bbb96e0c33ce2596483664cfe94cd3702744f1644f41280902a",
	},
}

// Build is agy's pinned download of version for platform ("os/arch").
func Build(version, platform string) (harness.Artifact, bool) {
	sha, ok := Pins[version][platform]
	if !ok || builds[platform] == "" {
		return harness.Artifact{}, false
	}
	return harness.Artifact{URL: bucket + version + "/" + builds[platform], Name: path.Base(builds[platform]), SHA256: sha}, true
}

// TarballURL is where a Linux sandbox's build downloads agy for arch (its
// GOARCH; build egress: storage.googleapis.com only).
func TarballURL(version, arch string) string { return bucket + version + "/" + builds["linux/"+arch] }

// TarballName is the Linux tarball's file name for arch.
func TarballName(arch string) string { return path.Base(builds["linux/"+arch]) }

// Tarball is the pinned SHA-256 of the Linux tarball of version for arch
// ("" when there's none).
func Tarball(version, arch string) string { return Pins[version]["linux/"+arch] }

// TarMount is where a build may find the tarball already downloaded (a
// read-only mount of a host dir holding TarballName); without it the
// build downloads it from TarballURL.
const TarMount = "/agentyard-agy"

// GuestHome is agy's config dir in a sandbox: GuestStateDir, in the
// mounted agent state, where --gemini_dir points it (and the template
// links ~/.gemini to it, for a shell that runs agy by hand).
const (
	GuestHome     = "/home/agent/.gemini"
	GuestStateDir = "/state/gemini"
)

// ConfigDir is the agent's agy home on the host: <state>/gemini.
func ConfigDir(stateDir string) string { return filepath.Join(stateDir, "gemini") }

// Rendered files, relative to the agy home.
const (
	Settings        = "antigravity-cli/settings.json"
	SessionSettings = "agentyard-settings.json"
	Onboarding      = "antigravity-cli/cache/onboarding.json"
	HooksFile       = "config/hooks.json"
	MCPFile         = "config/mcp_config.json"
	Token           = "antigravity-cli/antigravity-oauth-token"
)

// Hosts (P9 "Runtime egress").
const (
	APIKeyHost = "generativelanguage.googleapis.com" // api_key inference
	oauthAPI   = "daily-cloudcode-pa.googleapis.com" // OAuth inference and config
	oauthCfg   = "aicode.googleapis.com"
	userInfo   = "www.googleapis.com"    // the account's userinfo, at every start with a login
	tokenHost  = "oauth2.googleapis.com" // refresh: only ever allowed in login mode
	loginPage  = "accounts.google.com"
)

// ReuseHosts get the reused host login's token, swapped in on egress.
// oauth2.googleapis.com is never among them, so a sandbox can't refresh.
var ReuseHosts = []string{oauthAPI, oauthCfg, userInfo}

// loginHosts: login mode is the sandbox's own grant, which logs in and
// refreshes itself.
var loginHosts = []string{oauthAPI, oauthCfg, userInfo, loginPage, tokenHost}

// Env: the template's wrapper sets the first too; set again so an agy
// started some other way never updates itself away from its pin. OSC 7501
// is agy's own status record, which agentyard reads.
var Env = []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true", "AGY_CLI_OSC7501=on"}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is agy.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// HookEvents are agy's hook events (P9 Results 5; the same in 1.6.1).
// There are no prompt-submit, permission or end hooks: blocked comes from
// OSC 7501.
var HookEvents = []string{"SessionStart", "PreInvocation", "PostInvocation", "PreToolUse", "PostToolUse", "Stop"}

// matcherEvents take [{matcher, hooks}] lists; the rest flat lists.
var matcherEvents = map[string]bool{"PreToolUse": true, "PostToolUse": true}

// Tools are the a2a tools, declared eager so the model sees each one
// (mcp_agentyard_<tool>) instead of a generic call_mcp_tool.
var Tools = []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask}

// Background are the tools agy runs as background tasks (since 1.6): the
// call returns at once, the turn ends with agy's prompt free, and when the
// call finishes agy starts a turn with its result. With timeoutSeconds -1
// (no limit) a wait=true a2a_send_task can wait as long as its peer takes.
var Background = []string{wire.MethodSendTask}

// mcpTimeout is the agentyard server's timeoutSeconds: none (agy's own
// 3 minutes would end a background call that waits for a long reply).
const mcpTimeout = -1

// ToolName is the name agy gives an eager MCP tool.
func ToolName(tool string) string { return "mcp_agentyard_" + tool }

func (Adapter) Info() harness.Info {
	arts := map[string]map[string]harness.Artifact{}
	for v, byPlatform := range Pins {
		arts[v] = map[string]harness.Artifact{}
		for pl := range byPlatform {
			arts[v][pl], _ = Build(v, pl)
		}
	}
	return harness.Info{
		Name: Name, Label: "Antigravity CLI", Short: "agy", Binary: "agy",
		Detail: "Google's coding agent", Vendor: "Google",
		Rank: 10, Version: Version, MinVersion: MinVersion, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: "gemini-3.6-flash-low",
		Models:     []harness.Model{{ID: "", Label: "Default", Detail: "the agy CLI's own default"}},
		ListModels: listModels,
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "agy's Request Review: commands run in its own terminal sandbox (the workspace, no network) without asking, and it asks to run one outside it (every command asks where there's no sandbox); file access is the workspace; web and MCP tools ask, agentyard's excepted",
			Allow:   "Request Review, with the allow list as permissions.allow (agy's ask and deny rules still come first)",
			Skip:    "--dangerously-skip-permissions: it asks for nothing",
		},
		Tokens: []string{Name, "antigravity", "antigravity-cli", ".gemini", "gemini", "GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "AGENTYARD_AGY_TOKEN",
			"AGY_CLI_DISABLE_AUTO_UPDATE", "AGY_CLI_OSC7501", "AGENTYARD_AGY_LOGIN_FILE", APIKeyHost, oauthAPI, oauthCfg, tokenHost, TarMount, "agy-access-token", KeyFile,
			"antigravity.google/conversation_id", "mcp_agentyard_"},
	}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	out := harness.Install{Env: Env, Reserved: []string{TarMount}, Host: hostInstall()}
	script, err := LayerScript(in.Version)
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// LayerScript is the init.sh part that installs agy: the pinned Linux
// tarball for the build's architecture, sha-checked, unpacked to /opt/agy,
// a wrapper with auto-update off, a check that it takes --gemini_dir, and
// ~/.gemini as a symlink into the agent state. It runs as root.
func LayerScript(version string) (string, error) {
	var arches []string
	for _, arch := range []string{"amd64", "arm64"} {
		if Tarball(version, arch) != "" {
			arches = append(arches, arch)
		}
	}
	if len(arches) == 0 {
		return "", fmt.Errorf("agy: agentyard has no pinned Linux build of agy %s (it knows %s)", version, strings.Join(knownVersions(), ", "))
	}
	plain, _, _ := strings.Cut(version, "-")
	var b strings.Builder
	b.WriteString("# agy (Antigravity CLI) " + version + " for Linux: the pinned tarball for this machine's architecture, sha-checked.\n")
	b.WriteString("case \"$(uname -m)\" in\n")
	for _, arch := range arches {
		m := map[string]string{"amd64": "x86_64|amd64", "arm64": "aarch64|arm64"}[arch]
		fmt.Fprintf(&b, "%s) f=%s u=%s sha=%s ;;\n", m, TarballName(arch), shellQuote(TarballURL(version, arch)), Tarball(version, arch))
	}
	b.WriteString("*) echo \"agentyard has no pinned agy " + version + " for $(uname -m)\" >&2; exit 1 ;;\nesac\n")
	fmt.Fprintf(&b, "tar=%s/$f\n", TarMount)
	b.WriteString("if [ ! -f \"$tar\" ]; then tar=/tmp/$f; curl -fsSL -o \"$tar\" \"$u\"; fi\n")
	b.WriteString("echo \"$sha  $tar\" | sha256sum -c -\n")
	b.WriteString("mkdir -p /opt/agy\ntar -xzf \"$tar\" -C /opt/agy\nrm -f \"/tmp/$f\"\nchmod 755 /opt/agy/antigravity\n")
	b.WriteString("cat > /usr/local/bin/agy <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash, so never update.\nAGY_CLI_DISABLE_AUTO_UPDATE=true exec /opt/agy/antigravity \"$@\"\nAGENTYARD_EOF\n")
	b.WriteString("chmod 755 /usr/local/bin/agy\n")
	fmt.Fprintf(&b, "su - agent -c 'agy --version' | grep -F %s\n", shellQuote(plain))
	// agentyard points agy at its home with this hidden flag: a build
	// whose agy lacks it fails here, saying so, not at the first start.
	b.WriteString("su - agent -c 'agy --gemini_dir=/tmp/agentyard-agy-probe --version' >/dev/null 2>&1 || { echo \"agy " + version + " doesn't take --gemini_dir, which agentyard needs\" >&2; exit 1; }\n")
	// A shell that runs agy by hand sees the agent's agy home too.
	fmt.Fprintf(&b, "rm -rf %s /root/.gemini\nln -s %s %s\nln -s %s /root/.gemini\n", GuestHome, GuestStateDir, GuestHome, GuestStateDir)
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
	home := in.GuestState + "/gemini" // where agy sees it: /state/gemini, or <state>/gemini unisolated
	if in.Isolation == harness.IsolationNone {
		home = cfg
	}
	c := harness.Config{
		Home: harness.Home{Host: cfg, Guest: home},
		Env:  append([]string{HarnessEnv}, Env...),
	}
	switch in.Isolation {
	case harness.IsolationNone:
		if in.Apart {
			apartAuth(in, &c)
		} else {
			hostAuth(in, &c)
		}
	default:
		c.AuthMode, c.AuthNote = AuthMode(in.Auth, in.StateDir)
		c.Credentials = credential(in, c.AuthMode)
		c.Egress = egress(c.AuthMode)
		if c.AuthMode == harness.AuthReuse && hostKey(in.Auth) {
			c.Credentials = []harness.Credential{reusedKey(in, in.Isolation == harness.IsolationVM)}
			c.Egress = egress(harness.AuthAPIKey)
		}
	}
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	shape := c.AuthMode
	if len(c.Credentials) == 1 && c.Credentials[0].HostLogin && c.Credentials[0].Env == apiKeyVar {
		shape = harness.AuthAPIKey // the host agy's own key: rendered as an API key login
	}
	files, err := render(in, cfg, home, shape)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && a.HasConversation(in.StateDir, in.Workdir) && (in.HasConversation || in.Isolation == harness.IsolationNone)
	c.Launch = launch(in, home, c.Continues)
	return c, nil
}

// AuthMode is agy's effective auth mode in a sandbox, with a note when it
// was picked by default. A default is sticky: a state dir holding a login
// made in the pane keeps login, and one holding agentyard's placeholder
// keeps reuse, so the choice (and the instance) doesn't flip as the host
// token comes and goes. Only a first start asks the host (in.HostLogin).
func AuthMode(in harness.AuthInput, stateDir string) (mode, note string) {
	if !in.Default {
		return in.Mode, ""
	}
	switch tokenState(stateDir) {
	case tokenVM:
		return harness.AuthLogin, "default: the agent's own login (made in its window) is kept"
	case tokenOurs:
		return harness.AuthReuse, "default: reusing the host's agy login, as at the first start (run agy on the host to keep it fresh)"
	}
	if in.HostLogin != nil && in.HostLogin() {
		return harness.AuthReuse, "default: the host's agy login is fresh, so it's reused (it lasts an hour; run agy on the host to renew it)"
	}
	return harness.AuthLogin, "default: no fresh host agy login: a start asks whether to sign in on its machine or for this agent only; for always-on agents set auth: { agy: { api_key: keychain:<service> } }"
}

type tokenKind int

const (
	tokenNone tokenKind = iota
	tokenOurs           // agentyard's placeholder (reuse)
	tokenVM             // a login made in the sandbox (login)
)

// tokenPrefix starts the placeholder a dev container's or gVisor
// sandbox's token gets from the swap proxy (which adds "smph"), so it
// looks like a Google access token.
const tokenPrefix = "ya29."

// isOurs reports whether a token file holds agentyard's placeholder: a
// smolvm one, or the swap proxy's.
func isOurs(b []byte) bool {
	return bytes.Contains(b, []byte(`"SMOL_PLACEHOLDER_`)) || bytes.Contains(b, []byte(`"`+tokenPrefix+"smph"))
}

// tokenState looks at the agent's agy token file without decoding it.
func tokenState(stateDir string) tokenKind {
	f := filepath.Join(ConfigDir(stateDir), Token)
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return tokenNone
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return tokenNone
	}
	defer clear(b)
	if len(bytes.TrimSpace(b)) == 0 {
		return tokenNone
	}
	if isOurs(b) {
		return tokenOurs
	}
	return tokenVM
}

// HasConversation reports whether the agy home holds a conversation
// (each one keeps a dir under antigravity-cli/brain), so --continue has
// something to continue.
func (Adapter) HasConversation(stateDir, _ string) bool {
	m, _ := filepath.Glob(filepath.Join(ConfigDir(stateDir), "antigravity-cli", "brain", "*"))
	return len(m) > 0
}

// credential is the secret binding for mode in a sandbox (none for
// login): smolvm's --credential in a VM, the daemon's swap proxy in a dev
// container or gVisor (placeholders shaped like the real thing).
func credential(in harness.Input, mode string) []harness.Credential {
	vm := in.Isolation == harness.IsolationVM
	var c harness.Credential
	switch mode {
	case harness.AuthAPIKey:
		c = harness.Credential{
			Env: "GEMINI_API_KEY", Binding: "gemini", Hosts: []string{APIKeyHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder; smolvm swaps in the key (x-goog-api-key) on requests to " + APIKeyHost,
		}
		if !vm {
			c.Prefix, c.InEnvFile = "AIza", true
			c.InVM = "a placeholder; the daemon's swap proxy swaps in the key (x-goog-api-key) on requests to " + APIKeyHost
		}
	case harness.AuthReuse:
		c = harness.Credential{
			Env: "AGENTYARD_AGY_TOKEN", Binding: "agy", Hosts: ReuseHosts, HostLogin: true,
			Source: "the host's agy login (macOS Keychain): access token only, never the refresh token; rewritten when the host agy refreshes it",
			File:   filepath.Join(in.Home, "secrets", TokenFile),
			InVM:   "a placeholder (also the access_token in " + Token + "); smolvm swaps in the token on requests to " + strings.Join(ReuseHosts, ", "),
		}
		if !vm {
			c.Prefix = tokenPrefix
			c.InVM = "a placeholder (the access_token in " + Token + "); the daemon's swap proxy swaps in the token on requests to " + strings.Join(ReuseHosts, ", ")
		}
	default:
		return nil
	}
	return []harness.Credential{c}
}

// hostAuth is how an unisolated agy logs in. With an API key in mesh.yaml,
// agy holds a placeholder the daemon's swap proxy replaces; otherwise it
// is this account's own agy login, which agy keeps in the OS keyring
// (macOS Keychain, Windows Credential Manager, Linux Secret Service) and
// reads there in place whatever its --gemini_dir: nothing is copied. With
// none, agy shows its sign-in screen in the pane, and that login is kept
// in the agent's state dir (the file store, where there's no keyring).
func hostAuth(in harness.Input, c *harness.Config) {
	if in.Auth.Mode == harness.AuthAPIKey && in.Auth.APIKey != "" {
		c.AuthMode, c.AuthNote = harness.AuthAPIKey, "the API key mesh.yaml names, swapped in by the daemon's proxy; agy holds a placeholder"
		c.Credentials = []harness.Credential{{Env: "GEMINI_API_KEY", Binding: "gemini", Prefix: "AIza", Hosts: []string{APIKeyHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "nothing secret: GEMINI_API_KEY is a placeholder the daemon's swap proxy replaces on requests to " + APIKeyHost}}
		return
	}
	if in.Auth.Mode == harness.AuthReuse && !in.Auth.OwnLogin && hostKey(in.Auth) {
		// The host agy uses the Gemini API with a key the user's login
		// shell exports, which never reaches the agent as it is.
		c.AuthMode, c.AuthNote = harness.AuthReuse, "the Gemini API key the host agy uses, swapped in by the daemon's proxy; agy holds a placeholder"
		cr := reusedKey(in, false)
		cr.InVM = "nothing secret: GEMINI_API_KEY is a placeholder the daemon's swap proxy replaces on requests to " + APIKeyHost
		c.Credentials = []harness.Credential{cr}
		return
	}
	if via := forwarded(in.Auth); via != "" {
		// agy reads it from its file store, as in a sandbox: the OS keyring
		// is this account's.
		c.AuthMode, c.AuthNote = harness.AuthReuse, via+"'s agy login (this account has none), swapped in by the daemon's proxy; agy holds a placeholder"
		c.Credentials = credential(in, harness.AuthReuse)
		c.Env = append(c.Env, fileStore)
		return
	}
	c.AuthMode = harness.AuthHost
	c.AuthNote = "this account's own agy login, read from the OS keyring in place (nothing copied); with none, agy asks you to sign in once in its window"
	if in.Auth.Mode == harness.AuthLogin {
		c.AuthMode, c.AuthNote = harness.AuthLogin, "agy's own login: sign in once in the agent's window"
		// In its state dir, not the OS keyring, which every agy of this
		// account's reads.
		c.Env = append(c.Env, fileStore)
	}
}

// apartAuth is how an unisolated agy logs in on an account that isn't the
// user's own (harness.Input.Apart): as in a sandbox, from a login file in
// its own folder. Never the OS keyring, where that account's login is, and
// where a sign-in in the window would stay behind.
func apartAuth(in harness.Input, c *harness.Config) {
	if in.Auth.Mode == harness.AuthAPIKey && in.Auth.APIKey != "" || in.Auth.Mode == harness.AuthReuse && hostKey(in.Auth) {
		hostAuth(in, c)
	} else if c.AuthMode, c.AuthNote = AuthMode(in.Auth, in.StateDir); c.AuthMode == harness.AuthReuse {
		c.Credentials = credential(in, harness.AuthReuse)
	}
	c.Env = append(c.Env, fileStore)
}

const apiKeyVar = "GEMINI_API_KEY"

// fileStore has agy keep its login in its own dir, not in the OS keyring.
const fileStore = "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1"

// forwarded is the machine a reused sign-in is from, when this account has
// none of its own ("").
func forwarded(a harness.AuthInput) string {
	if a.Mode != harness.AuthReuse || a.HostMeta == nil {
		return ""
	}
	m, ok := a.HostMeta()
	if !ok || m.Kind != harness.KindOAuth {
		return ""
	}
	return m.Via
}

// hostKey reports whether the host agy uses an API key (what the daemon
// last found).
func hostKey(a harness.AuthInput) bool {
	if a.HostMeta == nil {
		return false
	}
	m, ok := a.HostMeta()
	return ok && m.Kind == harness.KindAPIKey
}

// reusedKey is the binding of the host agy's own Gemini API key.
func reusedKey(in harness.Input, vm bool) harness.Credential {
	c := harness.Credential{Env: apiKeyVar, Binding: "agy", Hosts: []string{APIKeyHost}, HostLogin: true,
		Source: "the Gemini API key the host agy uses (GEMINI_API_KEY with modelProvider gemini), re-read from the host at every start",
		File:   filepath.Join(in.Home, "secrets", TokenFile),
		InVM:   "a placeholder; smolvm swaps in the key (x-goog-api-key) on requests to " + APIKeyHost}
	if !vm {
		c.Prefix, c.InEnvFile = "AIza", true
		c.InVM = "a placeholder; the daemon's swap proxy swaps in the key (x-goog-api-key) on requests to " + APIKeyHost
	}
	return c
}

// TokenFile is the projected host login's access token, under
// <home>/secrets.
const TokenFile = "agy-access-token"

// egress is the harness's own hosts for mode.
func egress(mode string) []string {
	switch mode {
	case harness.AuthAPIKey:
		return []string{APIKeyHost}
	case harness.AuthReuse:
		return ReuseHosts
	}
	return loginHosts
}

// sessionSettings are agentyard's settings for the session (--settings):
// the workdir trusted, the API key's model provider, and agentyard's own
// MCP tools allowed, with the spec's allow list.
func sessionSettings(in harness.Input, mode string) map[string]any {
	st := map[string]any{"trustedWorkspaces": []string{in.Workdir}}
	if mode == harness.AuthAPIKey {
		st["modelProvider"] = "gemini"
	}
	allow := []string{"mcp(" + in.Agentyard.Name + "/*)"}
	if in.Permissions.Mode == harness.PermAllow {
		allow = append(allow, in.Permissions.Allow...)
	}
	st["permissions"] = map[string]any{"allow": allow}
	return st
}

// render is the files the agy adapter renders into <state>/gemini (home
// is where agy sees it).
func render(in harness.Input, cfg, home, mode string) ([]harness.File, error) {
	settings := map[string]any{"trustedWorkspaces": []string{in.Workdir}}
	purpose := "merged: " + in.Workdir + " trusted"
	if mode == harness.AuthAPIKey {
		settings["modelProvider"] = "gemini"
		purpose += ", modelProvider gemini (the API key)"
	} else {
		purpose += ", no modelProvider (the Google login)"
	}
	if in.Permissions.Mode == harness.PermAllow {
		settings["permissions"] = map[string]any{"allow": in.Permissions.Allow}
		purpose += ", permissions.allow from the spec"
	}
	st, err := marshal(settings)
	if err != nil {
		return nil, err
	}
	sess, err := marshal(sessionSettings(in, mode))
	if err != nil {
		return nil, err
	}
	onb, err := marshal(map[string]any{"consumerOnboardingComplete": true, "enterpriseOnboardingComplete": false, "onboardingComplete": true})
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
		{Rel: Settings, Purpose: purpose, Content: st, Merge: harness.MergeKeys},
		{Rel: SessionSettings, Purpose: "agentyard's settings for the session (--settings, never saved): " + in.Workdir + " trusted, agentyard's MCP tools allowed", Content: sess, Merge: harness.MergeReplace},
		{Rel: Onboarding, Purpose: "first-run screens done (colour scheme, terms)", Content: onb, Merge: harness.MergeReplace},
		{Rel: HooksFile, Purpose: fmt.Sprintf("the named hook \"agentyard\" (%d events); other named hooks are kept", len(HookEvents)), Content: hooks, Merge: harness.MergeKeys},
		{Rel: MCPFile, Purpose: "MCP servers: agentyard (a2a tools eager, " + strings.Join(Background, ", ") + " in the background, no timeout) and the spec's", Content: mcp, Merge: harness.MergeKeys},
	}
	if mode == harness.AuthReuse {
		out = append(out, harness.File{Rel: Token, Purpose: "the login agy sees: the placeholder as access_token, no refresh_token (re-rendered at every start)", Merge: harness.MergeLogin})
	}
	for i := range out {
		out[i].Path = filepath.Join(cfg, filepath.FromSlash(out[i].Rel))
	}
	return out, nil
}

// HookCommand is the guest relay for one agy hook event (exe names
// agentyard, as a shell word).
func HookCommand(exe, event string) string { return exe + " guest hook --harness agy " + event }

func hooksJSON(exe string) (string, error) {
	ours := map[string]any{}
	for _, ev := range HookEvents {
		h := map[string]any{"type": "command", "command": HookCommand(exe, ev), "timeout": 10}
		if matcherEvents[ev] {
			ours[ev] = []any{map[string]any{"matcher": "*", "hooks": []any{h}}}
		} else {
			ours[ev] = []any{h}
		}
	}
	return marshal(map[string]any{"agentyard": ours})
}

func mcpJSON(in harness.Input) (string, error) {
	tools := map[string]any{}
	for _, t := range Tools {
		tools[t] = map[string]any{"eager": true}
		if slices.Contains(Background, t) {
			tools[t] = map[string]any{"eager": true, "background": "always"}
		}
	}
	ay := in.Agentyard
	k, v, _ := strings.Cut(HarnessEnv, "=")
	servers := map[string]any{
		ay.Name: map[string]any{
			"command": ay.Command[0], "args": ay.Command[1:],
			"env":            map[string]string{k: v},
			"disabled":       false,
			"timeoutSeconds": mcpTimeout,
			"tools":          tools,
		},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			servers[m.Name] = map[string]any{"serverUrl": m.URL, "disabled": false}
		default:
			srv := map[string]any{"command": m.Command[0], "args": m.Command[1:], "disabled": false}
			if len(m.Env) > 0 {
				srv["env"] = m.Env
			}
			servers[m.Name] = srv
		}
	}
	return marshal(map[string]any{"mcpServers": servers})
}

// PromptFlag, right before the envelope, is the flag the first prompt
// takes. It goes with the envelope: no envelope, no flag.
const PromptFlag = "-i"

// Continue continues the most recent conversation.
var Continue = []string{"--continue"}

// AuthVars are what a login shell may not change for an unisolated agy:
// its key stays the one agentyard chose, and it never updates itself.
var AuthVars = []string{"GEMINI_API_KEY", "GOOGLE_GEMINI_BASE_URL", "AGY_CLI_DISABLE_AUTO_UPDATE", "AGY_CLI_OSC7501"}

// launch is agy's command line: its home by --gemini_dir (never HOME,
// which every command the agent runs would inherit), agentyard's session
// settings, its own embedded server (a user's shared agy server never
// takes an agent in), and the envelope with -i, so it is the first turn
// of an interactive session (never -p).
func launch(in harness.Input, home string, cont bool) harness.Launch {
	exe := "agy"
	if in.Isolation == harness.IsolationNone && in.HostBinary != "" {
		exe = in.HostBinary
	}
	settings := home + "/" + SessionSettings
	if in.Isolation == harness.IsolationNone {
		settings = filepath.Join(home, SessionSettings) // the host's own paths
	}
	argv := []string{exe, "--gemini_dir=" + home, "--no-server", "--settings=" + settings}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, "--dangerously-skip-permissions")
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

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".gemini-api-key"
