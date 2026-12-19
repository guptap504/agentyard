package spec

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/wire"
)

// The agy (Google Antigravity CLI) adapter's plan (P9, spikes/09-agy).

// AgyVersion is the pinned agy: the Homebrew cask's "<version>,<build>"
// pair with the comma as a dash, as in its download URL.
const AgyVersion = "1.5.32-6473668667244544"

// AgyTarballs pins the linux-arm64 tarball of each agy version agentyard
// knows, by the SHA-256 the cask lists for arm64_linux.
var AgyTarballs = map[string]string{
	AgyVersion: "81645d3773b58e47a172b714110cc86ac98ff3533d60bd6169b736234817fa32",
}

// AgyTarballURL is where the build VM downloads agy (build egress:
// storage.googleapis.com only).
func AgyTarballURL(version string) string {
	return "https://storage.googleapis.com/antigravity-public/antigravity-cli/" + version + "/linux-arm/" + AgyTarballName
}

// AgyTarballName is the tarball's file name.
const AgyTarballName = "cli_linux_arm64.tar.gz"

// AgyTarMount is where a build may find the tarball already downloaded (a
// read-only mount of a host dir holding AgyTarballName); without it the
// build VM downloads it from AgyTarballURL.
const AgyTarMount = "/agentyard-agy"

// AgyHome is agy's config dir in the guest. agy has no variable for it
// (always $HOME/.gemini), so the template makes it a symlink to
// AgyStateDir, which is in the mounted agent state and survives instance
// recreation, like CLAUDE_CONFIG_DIR.
const (
	AgyHome     = "/home/agent/.gemini"
	AgyStateDir = "/state/gemini"
)

// AgyConfigDir is the agent's agy home on the host: <state>/gemini.
func AgyConfigDir(stateDir string) string { return filepath.Join(stateDir, "gemini") }

// Rendered files, relative to the agy home.
const (
	AgySettings   = "antigravity-cli/settings.json"
	AgyOnboarding = "antigravity-cli/cache/onboarding.json"
	AgyHooks      = "config/hooks.json"
	AgyMCP        = "config/mcp_config.json"
	AgyToken      = "antigravity-cli/antigravity-oauth-token"
)

// Hosts (P9 "Runtime egress").
const (
	AgyAPIKeyHost = "generativelanguage.googleapis.com" // api_key inference
	agyOAuthAPI   = "daily-cloudcode-pa.googleapis.com" // OAuth inference and config
	agyOAuthCfg   = "aicode.googleapis.com"
	agyTokenHost  = "oauth2.googleapis.com" // refresh: only ever allowed in login mode
	agyLoginPage  = "accounts.google.com"
)

// AgyReuseHosts get the reused host login's token, swapped in on egress.
// oauth2.googleapis.com is never among them, so a VM can't refresh.
var AgyReuseHosts = []string{agyOAuthAPI, agyOAuthCfg}

// agyLoginHosts: login mode is the VM's own grant, which logs in and
// refreshes itself.
var agyLoginHosts = []string{agyOAuthAPI, agyOAuthCfg, agyLoginPage, agyTokenHost}

// agyEnv: the template's wrapper sets it too; set again so an agy started
// some other way never updates itself away from its pin.
var agyEnv = []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}

// AgyHookEvents are agy 1.5.32's hook events (P9 Results 5). There are no
// prompt-submit, permission or end hooks: blocked comes from OSC 7501.
var AgyHookEvents = []string{"SessionStart", "PreInvocation", "PostInvocation", "PreToolUse", "PostToolUse", "Stop"}

// agyMatcherEvents take [{matcher, hooks}] lists; the rest flat lists.
var agyMatcherEvents = map[string]bool{"PreToolUse": true, "PostToolUse": true}

// AgyWaitCap is how long a2a_send_task(wait=true) holds an agy caller's
// call: agy cancels every MCP call at 3 minutes, progress or not, and has
// no background hand-off, so the call returns before that and the reply is
// typed in (§4.2).
const AgyWaitCapSeconds = 120

// agyMCPTimeout is the agentyard server's timeoutSeconds: the wait cap plus
// a minute, so a capped wait always returns before agy gives up on it.
const agyMCPTimeout = AgyWaitCapSeconds + 60

// AgyTools are the a2a tools, declared eager so the model sees each one
// (mcp_agentyard_<tool>) instead of a generic call_mcp_tool.
var AgyTools = []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask}

// AgyToolName is the name agy gives an eager MCP tool.
func AgyToolName(tool string) string { return "mcp_agentyard_" + tool }

// SetHostLogin sets the check of whether the host has a fresh login of a
// harness that reuse can project: agy's default auth is reuse when it
// does, else login. The daemon sets it (creds reads the Keychain at most
// once a minute); unset, there's no host login.
func SetHostLogin(f func(harness string) bool) { hostLogin.Store(&f) }

var hostLogin atomic.Pointer[func(string) bool]

// HostLogin runs the check SetHostLogin set (false if none).
func HostLogin(harness string) bool {
	f := hostLogin.Load()
	return f != nil && *f != nil && (*f)(harness)
}

// AgyAuth is agy's effective auth mode, with a note when it was picked by
// default. A default is sticky: a state dir holding a login made in the
// pane keeps login, and one holding agentyard's placeholder keeps reuse, so
// the choice (and the instance) doesn't flip as the host token comes and
// goes. Only a first start asks the host: fresh, or HostLogin if nil.
func AgyAuth(s *Spec, stateDir string, fresh func(harness string) bool) (mode, note string) {
	if !s.Auth.Default {
		return s.Auth.Mode, ""
	}
	switch agyTokenState(stateDir) {
	case agyTokenVM:
		return AuthLogin, "default: the agent's own login (made in its pane) is kept"
	case agyTokenOurs:
		return AuthReuse, "default: reusing the host's agy login, as at the first start (run agy on the host to keep it fresh)"
	}
	if fresh == nil {
		fresh = HostLogin
	}
	if fresh("agy") {
		return AuthReuse, "default: the host's agy login is fresh, so it's reused (it lasts an hour; run agy on the host to renew it)"
	}
	return AuthLogin, "default: no fresh host agy login, so log in once in the agent's pane; for always-on agents set auth: { agy: { api_key: keychain:<service> } }"
}

type agyTokenKind int

const (
	agyTokenNone agyTokenKind = iota
	agyTokenOurs              // agentyard's placeholder (reuse)
	agyTokenVM                // a login made in the VM (login)
)

// agyTokenState looks at the agent's agy token file without decoding it:
// agentyard's has a smolvm placeholder for its access token.
func agyTokenState(stateDir string) agyTokenKind {
	f := filepath.Join(AgyConfigDir(stateDir), AgyToken)
	fi, err := os.Lstat(f)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 1<<20 {
		return agyTokenNone
	}
	b, err := os.ReadFile(f)
	if err != nil {
		return agyTokenNone
	}
	defer clear(b)
	if len(bytes.TrimSpace(b)) == 0 {
		return agyTokenNone
	}
	if bytes.Contains(b, []byte(`"SMOL_PLACEHOLDER_`)) {
		return agyTokenOurs
	}
	return agyTokenVM
}

// HasAgyConversation reports whether the agy home holds a conversation
// (each one keeps a dir under antigravity-cli/brain), so --continue has
// something to continue.
func HasAgyConversation(stateDir string) bool {
	m, _ := filepath.Glob(filepath.Join(AgyConfigDir(stateDir), "antigravity-cli", "brain", "*"))
	return len(m) > 0
}

// agyCredential is the secret binding for mode (none for login).
func agyCredential(s *Spec, env Env, mode string) []Credential {
	switch mode {
	case AuthAPIKey:
		return []Credential{{
			Env: "GEMINI_API_KEY", Hosts: []string{AgyAPIKeyHost},
			Source: s.Auth.APIKey.String() + " (from mesh.yaml auth)",
			File:   filepath.Join(env.Dir, "secrets", s.Name+".gemini-api-key"),
			InVM:   "a placeholder; smolvm swaps in the key (x-goog-api-key) on requests to " + AgyAPIKeyHost,
		}}
	case AuthReuse:
		return []Credential{{
			Env: "AGENTYARD_AGY_TOKEN", Hosts: AgyReuseHosts,
			Source: "the host's agy login (macOS Keychain): access token only, never the refresh token; rewritten when the host agy refreshes it",
			File:   filepath.Join(env.Dir, "secrets", "agy-access-token"),
			InVM:   "a placeholder (also the access_token in " + AgyToken + "); smolvm swaps in the token on requests to " + strings.Join(AgyReuseHosts, ", "),
		}}
	}
	return nil
}

// agyCredName is the --credential binding's name.
func agyCredName(env string) string {
	if env == "GEMINI_API_KEY" {
		return "gemini"
	}
	return "agy"
}

// agyEgress is the harness's own hosts for mode.
func agyEgress(mode string) []string {
	switch mode {
	case AuthAPIKey:
		return []string{AgyAPIKeyHost}
	case AuthReuse:
		return AgyReuseHosts
	}
	return agyLoginHosts
}

// agyRender is the files the agy adapter renders into <state>/gemini.
func agyRender(s *Spec, cfg, mode string) ([]RenderedFile, error) {
	settings := map[string]any{"trustedWorkspaces": []string{s.Workdir()}}
	purpose := "merged: " + s.Workdir() + " trusted"
	if mode == AuthAPIKey {
		settings["modelProvider"] = "gemini"
		purpose += ", modelProvider gemini (the API key)"
	} else {
		purpose += ", no modelProvider (the Google login)"
	}
	if s.Permissions.Mode == config.PermAllow {
		settings["permissions"] = map[string]any{"allow": s.Permissions.Allow}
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
	hooks, err := agyHooksJSON()
	if err != nil {
		return nil, err
	}
	mcp, err := agyMCPJSON(s)
	if err != nil {
		return nil, err
	}
	out := []RenderedFile{
		{Path: filepath.Join(cfg, AgySettings), Purpose: purpose, Content: st},
		{Path: filepath.Join(cfg, AgyOnboarding), Purpose: "first-run screens done (colour scheme, terms)", Content: onb},
		{Path: filepath.Join(cfg, AgyHooks), Purpose: fmt.Sprintf("the named hook \"agentyard\" (%d events); other named hooks are kept", len(AgyHookEvents)), Content: hooks},
		{Path: filepath.Join(cfg, AgyMCP), Purpose: fmt.Sprintf("MCP servers: agentyard (a2a tools eager, timeoutSeconds %d) and the spec's", agyMCPTimeout), Content: mcp},
	}
	if mode == AuthReuse {
		out = append(out, RenderedFile{Path: filepath.Join(cfg, AgyToken), Purpose: "the login agy sees: the placeholder as access_token, no refresh_token (re-rendered at every start)"})
	}
	return out, nil
}

// AgyHookCommand is the guest relay for one agy hook event.
func AgyHookCommand(event string) string { return guestBinary + " guest hook --harness agy " + event }

func agyHooksJSON() (string, error) {
	ours := map[string]any{}
	for _, ev := range AgyHookEvents {
		h := map[string]any{"type": "command", "command": AgyHookCommand(ev), "timeout": 10}
		if agyMatcherEvents[ev] {
			ours[ev] = []any{map[string]any{"matcher": "*", "hooks": []any{h}}}
		} else {
			ours[ev] = []any{h}
		}
	}
	return marshal(map[string]any{"agentyard": ours})
}

func agyMCPJSON(s *Spec) (string, error) {
	tools := map[string]any{}
	for _, t := range AgyTools {
		tools[t] = map[string]any{"eager": true}
	}
	servers := map[string]any{
		"agentyard": map[string]any{
			"command": guestBinary, "args": []string{"guest", "mcp"},
			"env":            map[string]string{"AGENTYARD_HARNESS": "agy"},
			"disabled":       false,
			"timeoutSeconds": agyMCPTimeout,
			"tools":          tools,
		},
	}
	for _, m := range s.MCP {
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

// agyLaunch is agy's command line. The envelope goes in with -i, so it is
// the first turn of an interactive session (never -p).
func agyLaunch(s *Spec, cont bool) []string {
	argv := []string{"agy"}
	if s.Model != "" {
		argv = append(argv, "--model", s.Model)
	}
	if s.Permissions.Mode == config.PermSkip {
		argv = append(argv, "--dangerously-skip-permissions")
	}
	if cont {
		argv = append(argv, "--continue")
	}
	return append(argv, PromptFlag, EnvelopeArg)
}

// PromptFlag, right before EnvelopeArg, is the flag the first prompt takes
// (agy's -i). It goes with the envelope: no envelope, no flag.
const PromptFlag = "-i"

// AgyLayerScript is the init.sh part that installs agy: the pinned
// tarball, sha-checked, unpacked to /opt/agy, a wrapper with auto-update
// off, and ~/.gemini as a symlink into the agent state. It runs as root.
func AgyLayerScript(version string) (string, error) {
	sha, ok := AgyTarballs[version]
	if !ok {
		return "", fmt.Errorf("agy: agentyard has no pinned linux-arm64 tarball for agy %s (it knows %s)", version, AgyVersion)
	}
	plain, _, _ := strings.Cut(version, "-")
	var b strings.Builder
	b.WriteString("# agy (Antigravity CLI) " + version + " for linux-arm64: the cask's tarball, sha-pinned.\n")
	fmt.Fprintf(&b, "tar=%s/%s\n", AgyTarMount, AgyTarballName)
	fmt.Fprintf(&b, "if [ ! -f \"$tar\" ]; then tar=/tmp/%s; curl -fsSL -o \"$tar\" %s; fi\n", AgyTarballName, shellQuote(AgyTarballURL(version)))
	fmt.Fprintf(&b, "echo \"%s  $tar\" | sha256sum -c -\n", sha)
	b.WriteString("mkdir -p /opt/agy\ntar -xzf \"$tar\" -C /opt/agy\nrm -f /tmp/" + AgyTarballName + "\nchmod 755 /opt/agy/antigravity\n")
	b.WriteString("cat > /usr/local/bin/agy <<'AGENTYARD_EOF'\n#!/bin/sh\n# agentyard: the version is pinned by the template hash, so never update.\nAGY_CLI_DISABLE_AUTO_UPDATE=true exec /opt/agy/antigravity \"$@\"\nAGENTYARD_EOF\n")
	b.WriteString("chmod 755 /usr/local/bin/agy\n")
	fmt.Fprintf(&b, "su - agent -c 'agy --version' | grep -F %s\n", shellQuote(plain))
	// agy keeps everything in $HOME/.gemini: point it at the agent state.
	fmt.Fprintf(&b, "rm -rf %s /root/.gemini\nln -s %s %s\n", AgyHome, AgyStateDir, AgyHome)
	return b.String(), nil
}
