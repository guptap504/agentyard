// Package claude is the Claude Code harness adapter (PLAN.md §2.1, §2.2).
//
// In a sandbox Claude's config home is <state>/claude, which the sandbox
// sees at /state/claude through CLAUDE_CONFIG_DIR, so it survives the
// instance being recreated. Before each start agentyard renders into it
// (render.go):
//
//   - settings.json: agentyard's hooks, permission mode, disableAutoMode
//     when permissions are skipped, and env. Other keys are kept.
//   - .claude.json: merged into what's there (session history, tips, …):
//     onboarding done, the workdir trusted, the MCP servers.
//   - CLAUDE.md: the spec's instructions.
//   - .credentials.json (auth reuse): the credential placeholder as the
//     accessToken, the login's non-secret fields, no refresh token.
//
// With no isolation it's this account's own Claude: agentyard only adds
// its hooks, its MCP server and the instructions with --settings,
// --mcp-config and --append-system-prompt-file.
package claude

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/wire"
)

func init() { harness.Register(Adapter{}) }

// Adapter is Claude Code's.
type Adapter struct{}

var _ harness.Adapter = Adapter{}

// Name is the spec's harness: claude.
const Name = "claude"

// Version is the pinned Claude Code (tested in Phase 0/1).
const Version = "2.1.358"

// APIHost is where Claude sends inference (and its credentials).
const APIHost = "api.anthropic.com"

// Hooks is every Claude Code 2.1.351 hook event that says something
// about state (P3 part 2). All of them call the guest relay.
var Hooks = []string{
	"SessionStart", "UserPromptSubmit", "UserPromptExpansion", "PreToolUse", "PermissionRequest",
	"PermissionDenied", "PostToolUse", "PostToolUseFailure", "PostToolBatch", "Notification",
	"SubagentStart", "SubagentStop", "Stop", "StopFailure", "Interrupt", "PreCompact", "PostCompact",
	"Elicitation", "ElicitationResult", "TeammateIdle", "SessionEnd",
}

// Env keeps Claude to api.anthropic.com and off the host's personal
// connectors (P6).
var Env = []string{
	"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1",
	"DISABLE_AUTOUPDATER=1",
	"CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL=1",
	"ENABLE_CLAUDEAI_MCP_SERVERS=false",
}

// ConfigEnv points Claude at its config home.
const ConfigEnv = "CLAUDE_CONFIG_DIR"

// AuthVars are what a login shell may not change for Claude: its login
// stays the one agentyard chose (auth in mesh.yaml), not a key some
// startup file exports.
var AuthVars = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN", ConfigEnv, helperEnv}

// Credential variables.
const (
	apiKeyEnv = "ANTHROPIC_API_KEY"
	tokenEnv  = "AGENTYARD_CLAUDE_TOKEN"
	oauthEnv  = "CLAUDE_CODE_OAUTH_TOKEN"
	authTok   = "ANTHROPIC_AUTH_TOKEN"
)

// TokenFile is the projected host login's access token, under
// <home>/secrets.
const TokenFile = "claude-access-token"

// Rendered file names in $CLAUDE_CONFIG_DIR.
const (
	SettingsFile     = "settings.json"
	ClaudeJSON       = ".claude.json"
	InstructionsFile = "CLAUDE.md"
	CredentialsFile  = ".credentials.json"
)

// ModelHint is a model id the CLI gives as an example.
const ModelHint = "sonnet"

// Models are the model choices the setup forms offer for Claude Code: its
// aliases, then pinned model IDs. Any other ID can be typed.
var Models = []harness.Model{
	{ID: "", Label: "Default", Detail: "Claude Code's own default for your plan"},
	{ID: "opus", Label: "Opus", Detail: "the most capable Opus model"},
	{ID: "sonnet", Label: "Sonnet", Detail: "fast and capable, for everyday work"},
	{ID: "haiku", Label: "Haiku", Detail: "the fastest, for small tasks"},
	{ID: "claude-fable-5-2", Label: "Fable 5.2", Detail: "pinned model ID"},
	{ID: "claude-opus-5-5", Label: "Opus 5.5", Detail: "pinned model ID"},
	{ID: "claude-sonnet-5-5", Label: "Sonnet 5.5", Detail: "pinned model ID"},
	{ID: "claude-haiku-5-5", Label: "Haiku 5.5", Detail: "pinned model ID"},
}

func (Adapter) Info() harness.Info {
	return harness.Info{
		Name: Name, Label: "Claude Code", Short: "Claude", Binary: "claude",
		Detail: "Anthropic's coding agent", Vendor: "Anthropic",
		Rank: 0, Version: Version, Artifacts: harness.ArtifactsOf(Pins, Build), Models: Models, ModelHint: ModelHint, Newest: newest,
		Check: harness.Check{Key: "sk-ant-api03-made-up-for-the-check-0000000000000000000000000000AA", Model: "claude-sonnet-5-5",
			Seed: checkSeed},
		Isolations: []string{harness.IsolationVM, harness.IsolationGVisor, harness.IsolationContainer, harness.IsolationNone},
		HostOS:     []string{"darwin", "linux", "windows"},
		Permissions: harness.PermissionText{
			Default: "Claude Code's default mode: it asks before a shell command or a file edit; reads, agentyard's messages to other agents, results and the canvas don't ask",
			Allow:   "the default mode, with the allow list as permissions.allow: those run without asking",
			Skip:    "bypassPermissions: it asks for nothing",
		},
		HomeVars: []string{ConfigEnv, "CLAUDE_CODE_FORCE_WINDOWS_CREDMAN"},
		Tokens: []string{Name, "claude-code", "claudecode/toolUseId", ConfigEnv, apiKeyEnv, tokenEnv, oauthEnv, authTok, "ANTHROPIC_BASE_URL",
			APIHost, "claude.ai", "downloads.claude.ai", "Claude Code-credentials", "AGENTYARD_CLAUDE_TOKEN_FILE",
			".claude", ".claude.json", "sk-ant-api03-", "sk-ant-oat01-", KeyFile, TokenFile},
	}
}

// checkSeed is the ~/.claude.json of somebody who has used it before and
// trusts project (which it names with / on Windows too).
func checkSeed(project string) map[string]string {
	trusted := map[string]any{"hasTrustDialogAccepted": true}
	b, _ := json.Marshal(map[string]any{"hasCompletedOnboarding": true, "theme": "dark", "numStartups": 3, "autoUpdates": false,
		"projects": map[string]any{project: trusted, filepath.ToSlash(project): trusted}})
	return map[string]string{ClaudeJSON: string(b)}
}

// --- Install ---

func (Adapter) Install(in harness.InstallInput) (harness.Install, error) {
	host := cmp.Or(in.Version, Version)
	return harness.Install{
		Layer: &harness.Layer{
			Title: "Claude Code", Version: `^\d+\.\d+\.\d+$`, Bin: []string{"bin"},
			// The official installer, as the agent user would run it, into a
			// throwaway home; the layer keeps the one binary it installs.
			Fill: func(v, arch string) string {
				return fmt.Sprintf(`export HOME=/tmp/claude-home DISABLE_AUTOUPDATER=1
mkdir -p "$HOME" "$L/bin"
curl -fsSL https://claude.ai/install.sh | bash -s -- %s
cp -L "$HOME/.local/bin/claude" "$L/bin/claude"
"$L/bin/claude" --version | grep -F %s`, v, v)
			},
			Hosts: []string{"claude.ai", "downloads.claude.ai"},
		},
		Host: &harness.HostInstall{
			Version:   host,
			Script:    hostScript(host),
			WinScript: winScript(host),
			Via:       "Anthropic's build (checked against its published checksum)",
			WinVia:    "Anthropic's build (checked against its published checksum)",
			Own:       filepath.Join(".local", "bin"),
			Local:     harness.InstallDir(Name, host),
			Download:  filepath.Join(harness.InstallDir(Name, host), "*download*"),
			Package:   harness.PackageURL(Build, host),
			Link:      "claude",
			Shares:    "its login and settings",
			SignIn:    "agents use this account's own Claude login: log in once in an agent's window (claude asks), or forward one from the machine you work on",
		},
	}, nil
}

// --- Configure ---

func (a Adapter) Configure(in harness.Input) (harness.Config, error) {
	if in.Isolation == harness.IsolationNone && in.Apart {
		return a.apart(in)
	}
	if in.Isolation == harness.IsolationNone {
		return a.host(in)
	}
	cfgHost := filepath.Join(in.StateDir, "claude")
	guest := in.GuestState + "/claude"
	c := harness.Config{
		Home:   harness.Home{Host: cfgHost, Guest: guest, Env: ConfigEnv + "=" + guest},
		Env:    Env,
		Egress: []string{APIHost},
	}
	sandboxAuth(in, &c)
	// env repeats the create flags, so a harness started some other way
	// (a shell in the VM) still stays on api.anthropic.com.
	env := map[string]string{}
	for _, e := range Env {
		k, v, _ := strings.Cut(e, "=")
		env[k] = v
	}
	settings, err := settingsWith(in, in.HookExe, env)
	if err != nil {
		return c, err
	}
	seed, err := claudeSeed(in)
	if err != nil {
		return c, err
	}
	c.Files = []harness.File{
		{Rel: SettingsFile, Purpose: "agentyard hooks (" + fmt.Sprint(len(Hooks)) + " events), permission mode " + permissionMode(in.Permissions), Content: settings, Merge: harness.MergeKeys},
		{Rel: ClaudeJSON, Purpose: "merged into the existing file: onboarding done, " + in.Workdir + " trusted, MCP servers", Content: seed, Merge: harness.MergeKeys},
	}
	if in.Auth.Mode == harness.AuthReuse || in.Auth.Mode == harness.AuthLogin {
		c.Files = append(c.Files, harness.File{Rel: CredentialsFile, Purpose: "subscription login with the placeholder as accessToken and no refresh token (re-rendered at every create)", Merge: harness.MergeLogin})
	}
	if in.Instructions != "" {
		c.Files = append(c.Files, harness.File{Rel: InstructionsFile, Purpose: "the spec's instructions (the repo's own CLAUDE.md is still read)", Content: in.Instructions, Merge: harness.MergeOwned})
	}
	for i := range c.Files {
		c.Files[i].Path = filepath.Join(cfgHost, c.Files[i].Rel)
	}
	c.Continues = in.Session == "resume" && in.HasConversation
	c.Launch = launch(in, "claude", c.Continues)
	c.Launch.Reopen = reopen("claude", cfgHost)
	return c, nil
}

// sandboxAuth is the credentials of Claude in a sandbox: in a VM smolvm
// swaps them in; in a dev container or gVisor the daemon's swap proxy does
// (placeholders shaped like the real thing).
func sandboxAuth(in harness.Input, c *harness.Config) {
	vm := in.Isolation == harness.IsolationVM
	keyFile := filepath.Join(in.Home, "secrets", in.Name+KeyFile)
	tokFile := filepath.Join(in.Home, "secrets", TokenFile)
	c.AuthMode = in.Auth.Mode
	var cred harness.Credential
	if vm {
		if in.Auth.Mode == harness.AuthLogin {
			// Claude's own login in a VM isn't built: the host login is reused.
			c.AuthMode = harness.AuthReuse
			c.AuthNote = "auth: login is only for agents without isolation so far, so in a VM the host login is reused (or set an api_key)"
		}
		if in.Auth.Mode == harness.AuthAPIKey {
			cred = harness.Credential{
				Env: apiKeyEnv, Binding: "anthropic", Hosts: []string{APIHost},
				Source: in.Auth.APIKey + " (from mesh.yaml auth)",
				File:   keyFile,
				InVM:   "a placeholder; smolvm swaps in the key on requests to " + APIHost,
			}
		} else {
			cred = harness.Credential{
				Env: tokenEnv, Binding: "claude", Hosts: []string{APIHost}, HostLogin: true,
				Source: "the login the host's Claude Code uses (its sign-in's access token, never the refresh token, or its API key or token): re-read from the host before it expires",
				File:   tokFile,
				InVM:   "a placeholder (also the accessToken in .credentials.json); smolvm swaps in the token on requests to " + APIHost,
			}
		}
	} else {
		switch in.Auth.Mode {
		case harness.AuthAPIKey:
			cred = harness.Credential{Env: apiKeyEnv, Binding: "anthropic", Prefix: "sk-ant-api03-", Hosts: []string{APIHost}, InEnvFile: true,
				Source: in.Auth.APIKey + " (from mesh.yaml auth)",
				File:   keyFile}
		default:
			if in.Auth.Mode == harness.AuthLogin {
				c.AuthNote = "auth: login is only for agents without isolation so far, so in " + in.Sandbox + " the host login is reused (or set an api_key)"
			}
			c.AuthMode = harness.AuthReuse
			cred = harness.Credential{Env: tokenEnv, Binding: "claude", Prefix: prefixOf(hostKind(in.Auth)), Hosts: []string{APIHost}, HostLogin: true,
				Source: "the login the host's Claude Code uses (its sign-in's access token, never the refresh token, or its API key or token): re-read from the host before it expires",
				File:   tokFile}
		}
		cred.InVM = "a placeholder (the accessToken in .credentials.json, the apiKeyHelper's key or ANTHROPIC_AUTH_TOKEN in settings.json, or ANTHROPIC_API_KEY); the daemon's swap proxy swaps in the secret on requests to " + APIHost
	}
	if in.Auth.Forward {
		c.AuthNote = "this machine's own Claude login, or when it has none, the one of the machine you work on (forward_login there); never a refresh token"
	}
	c.Credentials = []harness.Credential{cred}
}

// host is the config of this account's own Claude, for an agent with no
// isolation: its login and settings, with agentyard's hooks, MCP server
// and instructions added by flag.
func (Adapter) host(in harness.Input) (harness.Config, error) {
	dir := filepath.Join(in.StateDir, "host")
	settingsFile := filepath.Join(dir, "settings.json")
	mcpFile := filepath.Join(dir, "mcp.json")
	settings, err := settingsWith(in, in.HookExe, nil, noLinks)
	if err != nil {
		return harness.Config{}, err
	}
	mcp, err := harness.IndentJSON(map[string]any{"mcpServers": servers(in)})
	if err != nil {
		return harness.Config{}, err
	}
	c := harness.Config{
		Home:        harness.Home{Host: dir, Guest: dir},
		AuthMode:    harness.AuthHost,
		AuthNote:    "this account's own Claude login (claude logs in or refreshes it itself)",
		Credentials: []harness.Credential{},
		Files: []harness.File{
			{Path: settingsFile, Rel: "settings.json", Purpose: "agentyard hooks (" + fmt.Sprint(len(Hooks)) + " events) and permission mode " + permissionMode(in.Permissions) + ", added to your own settings with --settings", Content: settings, Merge: harness.MergeReplace},
			{Path: mcpFile, Rel: "mcp.json", Purpose: "agentyard's MCP server and the spec's, added to your own with --mcp-config", Content: mcp, Merge: harness.MergeReplace},
		},
	}
	exe := "claude"
	if in.HostBinary != "" {
		exe = in.HostBinary
	}
	argv := []string{exe, "--settings", settingsFile, "--mcp-config", mcpFile}
	if in.Instructions != "" {
		f := filepath.Join(dir, "instructions.md")
		c.Files = append(c.Files, harness.File{Path: f, Rel: "instructions.md", Purpose: "the spec's instructions, appended to the system prompt (the repo's own CLAUDE.md is still read)", Content: in.Instructions, Merge: harness.MergeReplace})
		argv = append(argv, "--append-system-prompt-file", f)
	}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	argv = append(argv, "--permission-mode", permissionMode(in.Permissions))
	// Claude keeps this account's conversations in ~/.claude, by folder.
	c.Continues = in.Session == "resume" && in.UserHome != "" && hasConversation(filepath.Join(in.UserHome, ".claude"), in.Project)
	if c.Continues {
		argv = append(argv, "--continue")
	}
	c.Launch = harness.Launch{Argv: append(argv, harness.Envelope), Continue: []string{"--continue"}, Keep: AuthVars, Reopen: reopen(exe, filepath.Join(in.UserHome, ".claude")), Shared: true}
	hostAuth(in, &c)
	return c, withKeyHelper(in, &c)
}

// apart is the config of an unisolated Claude on an account that isn't the
// user's own: a config dir of the agent's, as in a sandbox. So the
// account's login, settings, hooks, MCP servers, instructions and history
// in ~/.claude and ~/.claude.json aren't read, and nothing is left there.
func (a Adapter) apart(in harness.Input) (harness.Config, error) {
	dir := filepath.Join(in.StateDir, "claude")
	in.Workdir = in.Project
	settings, err := settingsWith(in, in.HookExe, nil, map[string]any{
		"claudeMdExcludes": ownersMemory(in),
	}, noLinks)
	if err != nil {
		return harness.Config{}, err
	}
	seed, err := claudeSeed(in)
	if err != nil {
		return harness.Config{}, err
	}
	c := harness.Config{
		Home:        harness.Home{Host: dir, Guest: dir},
		Env:         append(slices.Clone(Env), ConfigEnv+"="+dir),
		AuthMode:    in.Auth.Mode,
		Credentials: []harness.Credential{},
		Files: []harness.File{
			{Rel: SettingsFile, Purpose: "agentyard hooks (" + fmt.Sprint(len(Hooks)) + " events) and permission mode " + permissionMode(in.Permissions) + ", in the agent's own config folder: this account's ~/.claude isn't used", Content: settings, Merge: harness.MergeTop},
			{Rel: ClaudeJSON, Purpose: "merged into the existing file: onboarding done, " + in.Workdir + " trusted, MCP servers", Content: seed, Merge: harness.MergeDeep},
		},
	}
	if in.Instructions != "" {
		c.Files = append(c.Files, harness.File{Rel: InstructionsFile, Purpose: "the spec's instructions (the repo's own CLAUDE.md is still read)", Content: InstructionsHeader + in.Instructions, Merge: harness.MergeReplace})
	}
	for i := range c.Files {
		c.Files[i].Path = filepath.Join(dir, c.Files[i].Rel)
	}
	exe := Name
	if in.HostBinary != "" {
		exe = in.HostBinary
	}
	c.Continues = in.Session == "resume" && hasConversation(dir, in.Project)
	c.Launch = launch(in, exe, c.Continues)
	c.Launch.Keep, c.Launch.Reopen = AuthVars, reopen(exe, dir)
	hostAuth(in, &c)
	return c, withKeyHelper(in, &c)
}

// ownersMemory are the instructions of the account's owner. Claude reads those
// of every folder above the project as the project's, and for one below the
// home folder ~/.claude is such a one.
func ownersMemory(in harness.Input) []string {
	homes := []string{in.UserHome}
	if real, err := filepath.EvalSymlinks(in.UserHome); err == nil && real != in.UserHome {
		homes = append(homes, real)
	}
	out := []string{}
	for _, h := range homes {
		if h == "" {
			continue
		}
		h = filepath.ToSlash(h)
		out = append(out, h+"/.claude/CLAUDE.md", h+"/.claude/rules/**")
		if in.Project != in.UserHome {
			out = append(out, h+"/CLAUDE.md", h+"/CLAUDE.local.md")
		}
	}
	return out
}

// hostAuth decides how an unisolated Claude logs in. With a login of its
// own the account's Claude uses it. Otherwise (or when the spec says
// forward, or names an API key) Claude holds a placeholder, and the swap
// proxy puts the daemon's credential in on its way to Anthropic: the same
// files and refresh as a VM agent's, so the token can rotate under a
// running Claude. auth: login leaves Claude to log in in its window.
func hostAuth(in harness.Input, c *harness.Config) {
	var cred harness.Credential
	switch {
	case in.Auth.Mode == harness.AuthAPIKey && in.Auth.APIKey != "":
		cred = harness.Credential{Env: helperEnv, Binding: "anthropic", Prefix: "sk-ant-api03-", Hosts: []string{APIHost},
			Source: in.Auth.APIKey + " (from mesh.yaml auth)",
			File:   filepath.Join(in.Home, "secrets", in.Name+KeyFile)}
		c.AuthMode, c.AuthNote = harness.AuthAPIKey, "the API key mesh.yaml names, swapped in by the daemon's proxy; Claude holds a placeholder (from agentyard's apiKeyHelper, so it never asks to approve a key)"
		c.HostUnset = []string{apiKeyEnv, authTok, oauthEnv}
	case in.Auth.Mode == harness.AuthReuse && (in.Auth.Forward || !in.Auth.OwnLogin):
		kind := hostKind(in.Auth)
		cred = harness.Credential{Env: oauthEnv, Binding: "claude", Prefix: prefixOf(kind), Hosts: []string{APIHost}, HostLogin: true,
			Source: "this machine's reused Claude login (its sign-in's access token, never the refresh token, or its API key or token), or one forwarded by the machine you work on; rewritten before it expires",
			File:   filepath.Join(in.Home, "secrets", TokenFile)}
		c.AuthMode = harness.AuthReuse
		c.AuthNote = "no Claude login of this account's own: the daemon's (forwarded, when the machine you work on allows it), swapped in by its proxy; Claude holds a placeholder"
		if in.Auth.Forward {
			c.AuthNote = "a login forwarded by the machine you work on (or this machine's own), swapped in by the daemon's proxy; Claude holds a placeholder"
		}
		c.HostUnset = []string{apiKeyEnv, authTok}
		// The host's key or token goes in the variable Claude reads it
		// from (an API key: Claude asks once in its window to use it).
		switch kind {
		case harness.KindAPIKey:
			cred.Env, c.HostUnset = helperEnv, []string{apiKeyEnv, authTok, oauthEnv}
			c.AuthNote = "the API key the host's Claude Code uses, swapped in by the daemon's proxy; Claude holds a placeholder (from agentyard's apiKeyHelper, so it never asks to approve a key)"
		case harness.KindBearer:
			cred.Env, c.HostUnset = authTok, []string{apiKeyEnv, oauthEnv}
			c.AuthNote = "the bearer token the host's Claude Code uses, swapped in by the daemon's proxy; Claude holds a placeholder"
		}
	case in.Auth.Mode == harness.AuthLogin:
		c.AuthMode, c.AuthNote = harness.AuthLogin, "Claude's own login: log in once in the agent's window"
		return
	default:
		return
	}
	cred.InVM = "nothing secret: " + cred.Env + " is a placeholder the daemon's swap proxy replaces on requests to " + strings.Join(cred.Hosts, ", ")
	c.Credentials = []harness.Credential{cred}
}

// helperEnv carries an unisolated Claude's API key placeholder, which the
// apiKeyHelper in agentyard's --settings file prints. Claude asks in its
// window before it uses a key in ANTHROPIC_API_KEY (and keeps the answer
// in the account's own ~/.claude.json, which agentyard never writes); a
// helper's key it uses as it is, so an agent starts unattended.
const helperEnv = "AGENTYARD_CLAUDE_API_KEY"

// keyHelper is the apiKeyHelper that prints helperEnv, in the shell
// Claude runs it with on os.
func keyHelper(os string) string {
	if os == "windows" {
		return "echo %" + helperEnv + "%"
	}
	return `printf '%s' "$` + helperEnv + `"`
}

// withKeyHelper adds the key helper to the settings file when the
// credential is the helper's.
func withKeyHelper(in harness.Input, c *harness.Config) error {
	if len(c.Credentials) == 0 || c.Credentials[0].Env != helperEnv {
		return nil
	}
	for i := range c.Files {
		if c.Files[i].Rel != "settings.json" {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(c.Files[i].Content), &v); err != nil {
			return err
		}
		v["apiKeyHelper"] = keyHelper(in.OS)
		s, err := harness.IndentJSON(v)
		if err != nil {
			return err
		}
		c.Files[i].Content = s
		c.Files[i].Purpose += ", and an apiKeyHelper printing the key's placeholder"
	}
	return nil
}

// hostKind is the kind of the login the host's Claude uses, as the daemon
// last found it ("" when unknown: a sign-in).
func hostKind(a harness.AuthInput) string {
	if a.HostMeta == nil {
		return harness.KindOAuth
	}
	if m, ok := a.HostMeta(); ok {
		return m.Kind
	}
	return harness.KindOAuth
}

// prefixOf starts a placeholder for a login of kind, shaped like it.
func prefixOf(kind string) string {
	switch kind {
	case harness.KindAPIKey:
		return "sk-ant-api03-"
	case harness.KindBearer:
		return ""
	}
	return "sk-ant-oat01-"
}

// launch is Claude's command line; the envelope is its last argument.
func launch(in harness.Input, exe string, cont bool) harness.Launch {
	argv := []string{exe}
	if in.Model != "" {
		argv = append(argv, "--model", in.Model)
	}
	argv = append(argv, "--permission-mode", permissionMode(in.Permissions))
	if cont {
		argv = append(argv, "--continue")
	}
	return harness.Launch{Argv: append(argv, harness.Envelope), Continue: []string{"--continue"}}
}

func permissionMode(p harness.Permissions) string {
	if p.Mode == harness.PermSkip {
		return "bypassPermissions"
	}
	return "default"
}

// noLinks keeps a Claude on the account from making itself the program that
// opens claude-cli:// links (an app in ~/Applications, a .desktop file, a
// registry key on Windows): there's one per account, it names the program
// that made it, and it's for the Claude the user starts themselves.
var noLinks = map[string]any{"disableDeepLinkRegistration": "disable"}

// settingsWith renders the settings with hooks that run exe's guest hook,
// env (nil: none) and more settings.
func settingsWith(in harness.Input, exe string, env map[string]string, more ...map[string]any) (string, error) {
	hooks := map[string]any{}
	for _, ev := range Hooks {
		hooks[ev] = []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": hookCommand(exe, ev), "timeout": 5,
		}}}}
	}
	perms := map[string]any{"defaultMode": permissionMode(in.Permissions)}
	settings := map[string]any{"hooks": hooks, "permissions": perms}
	if env != nil {
		settings["env"] = env
	}
	for _, m := range more {
		maps.Copy(settings, m)
	}
	switch in.Permissions.Mode {
	case harness.PermSkip:
		// Otherwise a "Make auto mode your default?" dialog follows
		// SessionStart, and its default answer switches to auto (skeleton).
		perms["disableAutoMode"] = "disable"
		settings["disableAutoMode"] = "disable"
		// And without this the "Bypass Permissions mode" warning, whose
		// default answer is "No, exit", comes up before SessionStart.
		settings["skipDangerousModePermissionPrompt"] = true
	case harness.PermAllow:
		perms["allow"] = append(quietTools(in.Agentyard.Name), in.Permissions.Allow...)
	default:
		perms["allow"] = quietTools(in.Agentyard.Name)
	}
	return harness.IndentJSON(settings)
}

// quietTools are those of agentyard's tools that don't ask, in every mode, as
// Claude's permission rules name them: messages to other agents, and what only
// shows the user something, a result or the canvas, or is asked about by
// agentyard itself where the user wants that, connectors; and trying a plugin,
// which reaches nothing. With Claude's own default
// it asked before each one, so an agent given a task sat waiting for a click
// before it could even reply. agentyard's other tools still ask:
// agentyard_open_tab runs a command.
func quietTools(server string) []string {
	var out []string
	for _, t := range []string{wire.MethodListPeers, wire.MethodSendTask, wire.MethodGetTask, wire.MethodCheckInbox, wire.MethodReply, wire.MethodCancelTask,
		wire.MethodResultPublish, wire.MethodResultList, wire.MethodCanvasRead, wire.MethodCanvasWrite, wire.MethodConnectorList, wire.MethodConnectorUse,
		wire.ToolPluginCheck, wire.ToolPluginTry} {
		out = append(out, "mcp__"+server+"__"+t)
	}
	return out
}

func hookCommand(exe, event string) string { return exe + " guest hook " + event }

// claudeSeed renders the keys agentyard owns in $CLAUDE_CONFIG_DIR/.claude.json.
func claudeSeed(in harness.Input) (string, error) {
	seed := map[string]any{
		"hasCompletedOnboarding": true,
		"lastOnboardingVersion":  in.Version,
		"theme":                  "dark",
		"projects":               map[string]any{in.Workdir: map[string]any{"hasTrustDialogAccepted": true}},
		"mcpServers":             servers(in),
	}
	if in.Permissions.Mode == harness.PermSkip {
		seed["bypassPermissionsModeAccepted"] = true
	}
	if in.Auth.Mode == harness.AuthAPIKey {
		seed["customApiKeyResponses"] = map[string]any{"approved": []string{"<last 20 characters of the placeholder, filled in at create>"}}
	}
	return harness.IndentJSON(seed)
}

// servers is the agent's MCP servers: agentyard's own and the spec's.
func servers(in harness.Input) map[string]any {
	ay := in.Agentyard
	out := map[string]any{
		ay.Name: map[string]any{"type": "stdio", "command": ay.Command[0], "args": ay.Command[1:]},
	}
	for _, m := range in.MCP {
		switch {
		case m.URL != "":
			out[m.Name] = map[string]any{"type": "http", "url": m.URL}
		default:
			srv := map[string]any{"type": "stdio", "command": m.Command[0], "args": m.Command[1:]}
			if len(m.Env) > 0 {
				srv["env"] = m.Env
			}
			out[m.Name] = srv
		}
	}
	return out
}

// HasConversation reports whether the state dir holds a Claude transcript
// for workdir (CLAUDE_CONFIG_DIR/projects/<workdir with / as ->/*.jsonl).
func (Adapter) HasConversation(stateDir, workdir string) bool {
	dir := filepath.Join(stateDir, "claude", "projects", strings.ReplaceAll(workdir, "/", "-"))
	matches, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	return len(matches) > 0
}

// hasConversation reports whether Claude (config dir cfg) has a
// conversation for workdir. Claude names a folder's directory after its
// path with every character but letters and digits as "-"; the older
// spelling, only "/" replaced, is checked too.
func hasConversation(cfg, workdir string) bool {
	for _, name := range []string{NonAlnum.ReplaceAllString(workdir, "-"), strings.ReplaceAll(workdir, "/", "-")} {
		if m, _ := filepath.Glob(filepath.Join(cfg, "projects", name, "*.jsonl")); len(m) > 0 {
			return true
		}
	}
	return false
}

// NonAlnum is what Claude turns into "-" in a project dir name.
var NonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

// KeyFile is the suffix of an agent's API key file in the secrets folder.
const KeyFile = ".anthropic-api-key"
