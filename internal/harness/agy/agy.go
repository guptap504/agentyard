// Package agy is the Google Antigravity CLI (agy) harness adapter (spike
// P9, PLAN.md §2.2). agy runs in a microVM only so far.
//
// agy keeps everything in $HOME/.gemini, which the template makes a
// symlink to /state/gemini: the agent's state, so it survives instance
// recreation. Before agy starts, agentyard renders into it from the host
// (render.go):
//
//   - antigravity-cli/settings.json: /workspace trusted, modelProvider
//     gemini with an API key (removed otherwise), permissions.allow from
//     the spec. Every other key is kept: agy writes its own "always allow"
//     rules here.
//   - antigravity-cli/cache/onboarding.json: the first-run screens done.
//   - config/hooks.json: the named hook "agentyard"; others are kept.
//   - config/mcp_config.json: the spec owns mcpServers (agentyard with the
//     a2a tools eager, plus the spec's servers). It's validated first: agy
//     silently skips a server it can't read.
//   - antigravity-cli/antigravity-oauth-token (auth reuse): the login agy
//     sees, with the VM's credential placeholder as its access token and
//     no refresh token.
//
// The brief and the spec's instructions go in through the SessionStart
// hook's injectSteps (the broker answers the hook), not a file.
package agy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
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
const Version = "1.5.32-6473668667244544"

// Tarballs pins the linux-arm64 tarball of each agy version agentyard
// knows, by the SHA-256 the cask lists for arm64_linux.
var Tarballs = map[string]string{
	Version: "81645d3773b58e47a172b714110cc86ac98ff3533d60bd6169b736234817fa32",
}

// TarballURL is where the build VM downloads agy (build egress:
// storage.googleapis.com only).
func TarballURL(version string) string {
	return "https://storage.googleapis.com/antigravity-public/antigravity-cli/" + version + "/linux-arm/" + TarballName
}

// TarballName is the tarball's file name.
const TarballName = "cli_linux_arm64.tar.gz"

// TarMount is where a build may find the tarball already downloaded (a
// read-only mount of a host dir holding TarballName); without it the
// build VM downloads it from TarballURL.
const TarMount = "/agentyard-agy"

// GuestHome is agy's config dir in the guest. agy has no variable for it
// (always $HOME/.gemini), so the template makes it a symlink to
// GuestStateDir, which is in the mounted agent state and survives
// instance recreation, like CLAUDE_CONFIG_DIR.
const (
	GuestHome     = "/home/agent/.gemini"
	GuestStateDir = "/state/gemini"
)

// ConfigDir is the agent's agy home on the host: <state>/gemini.
func ConfigDir(stateDir string) string { return filepath.Join(stateDir, "gemini") }

// Rendered files, relative to the agy home.
const (
	Settings   = "antigravity-cli/settings.json"
	Onboarding = "antigravity-cli/cache/onboarding.json"
	HooksFile  = "config/hooks.json"
	MCPFile    = "config/mcp_config.json"
	Token      = "antigravity-cli/antigravity-oauth-token"
)

// Hosts (P9 "Runtime egress").
const (
	APIKeyHost  = "generativelanguage.googleapis.com" // api_key inference
	oauthAPI    = "daily-cloudcode-pa.googleapis.com" // OAuth inference and config
	oauthCfg    = "aicode.googleapis.com"
	tokenHost   = "oauth2.googleapis.com" // refresh: only ever allowed in login mode
	loginPage   = "accounts.google.com"
	downloadsAt = "storage.googleapis.com"
)

// ReuseHosts get the reused host login's token, swapped in on egress.
// oauth2.googleapis.com is never among them, so a VM can't refresh.
var ReuseHosts = []string{oauthAPI, oauthCfg}

// loginHosts: login mode is the VM's own grant, which logs in and
// refreshes itself.
var loginHosts = []string{oauthAPI, oauthCfg, loginPage, tokenHost}

// Env: the template's wrapper sets it too; set again so an agy started
// some other way never updates itself away from its pin.
var Env = []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}

// HarnessEnv tells agentyard's guest commands (its MCP server) the
// harness is agy.
const HarnessEnv = "AGENTYARD_HARNESS=" + Name

// HookEvents are agy 1.5.32's hook events (P9 Results 5). There are no
// prompt-submit, permission or end hooks: blocked comes from OSC 7501.
var HookEvents = []string{"SessionStart", "PreInvocation", "PostInvocation", "PreToolUse", "PostToolUse", "Stop"}

// matcherEvents take [{matcher, hooks}] lists; the rest flat lists.
var matcherEvents = map[string]bool{"PreToolUse": true, "PostToolUse": true}

// WaitCapSeconds is how long a2a_send_task(wait=true) holds an agy
// caller's call: agy cancels every MCP call at 3 minutes, progress or
// not, and has no background hand-off, so the call returns before that
// and the reply is typed in (§4.2).
const WaitCapSeconds = 120

// mcpTimeout is the agentyard server's timeoutSeconds: the wait cap plus
// a minute, so a capped wait always returns before agy gives up on it.
const mcpTimeout = WaitCapSeconds + 60

// Tools are the a2a tools, declared eager so the model sees each one
// (mcp_agentyard_<tool>) instead of a generic call_mcp_tool.
var Tools = []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask}

// ToolName is the name agy gives an eager MCP tool.
func ToolName(tool string) string { return "mcp_agentyard_" + tool }

func (Adapter) Info() harness.Info {
	arts := map[string]map[string]harness.Artifact{}
	for v, sha := range Tarballs {
		arts[v] = map[string]harness.Artifact{"linux/arm64": {URL: TarballURL(v), Name: TarballName, SHA256: sha}}
	}
	return harness.Info{
		Name: Name, Label: "Antigravity CLI", Short: "agy", Binary: "agy",
		Detail: "Google's coding agent", Vendor: "Google",
		Rank: 10, Version: Version, Artifacts: arts, PromptFlag: PromptFlag, ModelHint: "gemini-3.6-flash-low",
		Models:     []harness.Model{{ID: "", Label: "Default", Detail: "the agy CLI's own default"}},
		Isolations: []string{harness.IsolationVM},
		Tokens: []string{Name, "antigravity", "antigravity-cli", ".gemini", "gemini", "GEMINI_API_KEY", "AGENTYARD_AGY_TOKEN", "AGY_CLI_DISABLE_AUTO_UPDATE",
			"AGENTYARD_AGY_LOGIN_FILE", APIKeyHost, oauthAPI, oauthCfg, tokenHost, TarMount, "agy-access-token", KeyFile,
			"antigravity.google/conversation_id", "mcp_agentyard_"},
	}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	out := harness.Install{Env: Env, Reserved: []string{TarMount}}
	script, err := LayerScript(in.Version)
	if err != nil {
		return out, err
	}
	out.Template = script
	return out, nil
}

// LayerScript is the init.sh part that installs agy: the pinned tarball,
// sha-checked, unpacked to /opt/agy, a wrapper with auto-update off, and
// ~/.gemini as a symlink into the agent state. It runs as root.
func LayerScript(version string) (string, error) {
	sha, ok := Tarballs[version]
	if !ok {
		return "", fmt.Errorf("agy: agentyard has no pinned linux-arm64 tarball for agy %s (it knows %s)", version, Version)
	}
	plain, _, _ := strings.Cut(version, "-")
	var b strings.Builder
	b.WriteString("# agy (Antigravity CLI) " + version + " for linux-arm64: the cask's tarball, sha-pinned.\n")
	fmt.Fprintf(&b, "tar=%s/%s\n", TarMount, TarballName)
	fmt.Fprintf(&b, "if [ ! -f \"$tar\" ]; then tar=/tmp/%s; curl -fsSL -o \"$tar\" %s; fi\n", TarballName, shellQuote(TarballURL(version)))
	fmt.Fprintf(&b, "echo \"%s  $tar\" | sha256sum -c -\n", sha)
	b.WriteString("mkdir -p /opt/agy\ntar -xzf \"$tar\" -C /opt/agy\nrm -f /tmp/" + TarballName + "\nchmod 755 /opt/agy/antigravity\n")
	b.WriteString("cat > /usr/local/bin/agy <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash, so never update.\nAGY_CLI_DISABLE_AUTO_UPDATE=true exec /opt/agy/antigravity \"$@\"\nAGENTYARD_EOF\n")
	b.WriteString("chmod 755 /usr/local/bin/agy\n")
	fmt.Fprintf(&b, "su - agent -c 'agy --version' | grep -F %s\n", shellQuote(plain))
	// agy keeps everything in $HOME/.gemini: point it at the agent state.
	fmt.Fprintf(&b, "rm -rf %s /root/.gemini\nln -s %s %s\n", GuestHome, GuestStateDir, GuestHome)
	return b.String(), nil
}

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	cfg := ConfigDir(in.StateDir)
	c := harness.Config{
		Home: harness.Home{Host: cfg, Guest: GuestStateDir},
		Env:  append([]string{HarnessEnv}, Env...),
	}
	c.AuthMode, c.AuthNote = AuthMode(in.Auth, in.StateDir)
	c.Credentials = credential(in, c.AuthMode)
	if c.Credentials == nil {
		c.Credentials = []harness.Credential{}
	}
	c.Egress = egress(c.AuthMode)
	files, err := render(in, cfg, c.AuthMode)
	if err != nil {
		return c, err
	}
	c.Files = files
	c.Continues = in.Session == "resume" && in.HasConversation && a.HasConversation(in.StateDir, in.Workdir)
	c.Launch = launch(in, c.Continues)
	return c, nil
}

// AuthMode is agy's effective auth mode, with a note when it was picked by
// default. A default is sticky: a state dir holding a login made in the
// pane keeps login, and one holding agentyard's placeholder keeps reuse,
// so the choice (and the instance) doesn't flip as the host token comes
// and goes. Only a first start asks the host (in.HostLogin).
func AuthMode(in harness.AuthInput, stateDir string) (mode, note string) {
	if !in.Default {
		return in.Mode, ""
	}
	switch tokenState(stateDir) {
	case tokenVM:
		return harness.AuthLogin, "default: the agent's own login (made in its pane) is kept"
	case tokenOurs:
		return harness.AuthReuse, "default: reusing the host's agy login, as at the first start (run agy on the host to keep it fresh)"
	}
	if in.HostLogin != nil && in.HostLogin() {
		return harness.AuthReuse, "default: the host's agy login is fresh, so it's reused (it lasts an hour; run agy on the host to renew it)"
	}
	return harness.AuthLogin, "default: no fresh host agy login, so log in once in the agent's pane; for always-on agents set auth: { agy: { api_key: keychain:<service> } }"
}

type tokenKind int

const (
	tokenNone tokenKind = iota
	tokenOurs           // agentyard's placeholder (reuse)
	tokenVM             // a login made in the VM (login)
)

// tokenState looks at the agent's agy token file without decoding it:
// agentyard's has a smolvm placeholder for its access token.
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
	if bytes.Contains(b, []byte(`"SMOL_PLACEHOLDER_`)) {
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

// credential is the secret binding for mode (none for login).
func credential(in harness.Input, mode string) []harness.Credential {
	switch mode {
	case harness.AuthAPIKey:
		return []harness.Credential{{
			Env: "GEMINI_API_KEY", Binding: "gemini", Hosts: []string{APIKeyHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile),
			InVM:   "a placeholder; smolvm swaps in the key (x-goog-api-key) on requests to " + APIKeyHost,
		}}
	case harness.AuthReuse:
		return []harness.Credential{{
			Env: "AGENTYARD_AGY_TOKEN", Binding: "agy", Hosts: ReuseHosts, HostLogin: true,
			Source: "the host's agy login (macOS Keychain): access token only, never the refresh token; rewritten when the host agy refreshes it",
			File:   filepath.Join(in.Home, "secrets", TokenFile),
			InVM:   "a placeholder (also the access_token in " + Token + "); smolvm swaps in the token on requests to " + strings.Join(ReuseHosts, ", "),
		}}
	}
	return nil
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

// render is the files the agy adapter renders into <state>/gemini.
func render(in harness.Input, cfg, mode string) ([]harness.File, error) {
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
		{Rel: Onboarding, Purpose: "first-run screens done (colour scheme, terms)", Content: onb, Merge: harness.MergeReplace},
		{Rel: HooksFile, Purpose: fmt.Sprintf("the named hook \"agentyard\" (%d events); other named hooks are kept", len(HookEvents)), Content: hooks, Merge: harness.MergeKeys},
		{Rel: MCPFile, Purpose: fmt.Sprintf("MCP servers: agentyard (a2a tools eager, timeoutSeconds %d) and the spec's", mcpTimeout), Content: mcp, Merge: harness.MergeKeys},
	}
	if mode == harness.AuthReuse {
		out = append(out, harness.File{Rel: Token, Purpose: "the login agy sees: the placeholder as access_token, no refresh_token (re-rendered at every start)", Merge: harness.MergeLogin})
	}
	for i := range out {
		out[i].Path = filepath.Join(cfg, out[i].Rel)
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

// launch is agy's command line. The envelope goes in with -i, so it is
// the first turn of an interactive session (never -p).
func launch(in harness.Input, cont bool) harness.Launch {
	argv := []string{"agy"}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	if in.Permissions.Mode == harness.PermSkip {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	if cont {
		argv = append(argv, "--continue")
	}
	return harness.Launch{Argv: append(argv, PromptFlag, harness.Envelope), Continue: []string{"--continue"}, PromptFlag: PromptFlag}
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
