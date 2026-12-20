package spec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
)

// IsolationNone is an agent with no sandbox: it runs on the host itself,
// as the user (isolation: none, or setup's SandboxNone).
const (
	IsolationNone   = config.IsolationNone
	IsolationVM     = config.IsolationVM
	IsolationGVisor = config.IsolationGVisor
)

// HostMachine is the instance name of every unisolated agent: the host.
const HostMachine = "host"

// HostLauncher is agentyard's own binary (the daemon sets it). Windows has
// no env or sh, so there an unisolated agent's windows start through
// `agentyard guest launch`, which sets their environment and folder.
var HostLauncher = "agentyard"

// hostOS is the OS unisolated agents run on (tests change it).
var hostOS = runtime.GOOS

// ErrNeedsSandbox: what the spec asks for only works in a VM.
var ErrNeedsSandbox = errors.New("needs a sandbox")

// HostSocketEnv and HostStateEnv point an unisolated agent's hooks and
// MCP server (agentyard guest, on the host) at its socket and state dir:
// the paths a VM mounts at /run/agentyard.sock and /state.
const (
	HostSocketEnv = "AGENTYARD_SOCK"
	HostStateEnv  = "AGENTYARD_STATE"
)

// HostPermissions is an unisolated agent's permission mode when the spec
// doesn't choose one: the harness asks before each tool use. Skipping
// prompts is the VM default because the VM contains the agent; here
// nothing does, so it takes an explicit permissions: { mode: skip }.
func HostPermissions(s *Spec) string {
	if s.Sources["permissions"] == FromBuiltin {
		return config.PermDefault
	}
	return s.Permissions.Mode
}

// PlanHost is PlanSpawn for a machine with no sandbox. The agent is this
// account's own Claude, in the project folder, in the project's Rex
// session on this host: it uses the account's own login and settings, and
// agentyard adds only its hooks, its MCP server and the spec's instructions
// (--settings, --mcp-config and --append-system-prompt-file, which add to
// the user's). Nothing is built or created, and nothing is contained: the
// agent can read and change everything the account can.
func PlanHost(s *Spec, env Env) (*Plan, error) {
	// Why it would run unisolated: its own setting, or a machine with none.
	why := "and this machine has none"
	if s.Isolation == IsolationNone {
		why = "but it's set to isolation: none (remove that, or pick vm, gvisor or devcontainer)"
	}
	switch {
	case s.Harness != "claude":
		return nil, fmt.Errorf("%w, %s: %s runs only in a VM so far", ErrNeedsSandbox, why, s.Harness)
	case s.Worker():
		return nil, fmt.Errorf("%w, %s: an ephemeral project's worker gets its own clone in a VM", ErrNeedsSandbox, why)
	case s.Kind == KindOrchestrator:
		return nil, fmt.Errorf("%w, %s: an orchestrator's projects are mounted into its sandbox, and it manages agentyard for you, so it never runs unisolated", ErrNeedsSandbox, why)
	case s.RexInVM():
		return nil, fmt.Errorf("%w, %s: rex: vm puts the session on a Rex server in the VM; use rex: host", ErrNeedsSandbox, why)
	case env.HostExe == "":
		return nil, errors.New("PlanHost: no HostExe")
	}
	if s.Permissions.Mode != HostPermissions(s) {
		hs := *s
		hs.Permissions.Mode = HostPermissions(s)
		s = &hs
	}
	state := s.StateDir(env.Dir)
	dir := filepath.Join(state, "host")
	settingsFile := filepath.Join(dir, "settings.json")
	mcpFile := filepath.Join(dir, "mcp.json")

	settings, err := claudeSettingsWith(s, hookExe(env.HostExe), nil)
	if err != nil {
		return nil, err
	}
	mcp, err := marshal(map[string]any{"mcpServers": claudeServers(s, env.HostExe)})
	if err != nil {
		return nil, err
	}
	p := &Plan{
		Address:     s.Address(),
		Isolation:   IsolationNone,
		AuthMode:    "host",
		AuthNote:    hostAuthNote(s),
		Credentials: []Credential{},
		Instance:    InstancePlan{Name: HostMachine},
		Render: []RenderedFile{
			{Path: settingsFile, Purpose: "agentyard hooks (" + fmt.Sprint(len(claudeHooks)) + " events) and permission mode " + permissionMode(s) + ", added to your own settings with --settings", Content: settings},
			{Path: mcpFile, Purpose: "agentyard's MCP server and the spec's, added to your own with --mcp-config", Content: mcp},
		},
	}
	// setup links the account's Claude into runtime/bin, so a Rex server
	// started without ~/.local/bin on its PATH still finds it.
	exe := "claude"
	if linked := filepath.Join(env.Dir, "runtime", "bin", "claude"); fileExists(linked) {
		exe = linked
	} else if b, err := os.ReadFile(linked + ".path"); err == nil && fileExists(strings.TrimSpace(string(b))) {
		exe = strings.TrimSpace(string(b)) // Windows: setup records where it is
	}
	claude := []string{exe, "--settings", settingsFile, "--mcp-config", mcpFile}
	if s.Instructions != "" {
		f := filepath.Join(dir, "instructions.md")
		p.Render = append(p.Render, RenderedFile{Path: f, Purpose: "the spec's instructions, appended to the system prompt (the repo's own CLAUDE.md is still read)", Content: s.Instructions})
		claude = append(claude, "--append-system-prompt-file", f)
	}
	if s.Model != "" {
		claude = append(claude, "--model", s.Model)
	}
	claude = append(claude, "--permission-mode", permissionMode(s))
	// Claude keeps this account's conversations in ~/.claude, by folder.
	cont := s.Session == "resume" && env.UserHome != "" && hasClaudeConversation(filepath.Join(env.UserHome, ".claude"), s.Path)
	if cont {
		claude = append(claude, "--continue")
	}
	claude = append(claude, EnvelopeArg)

	hostCredentials(s, env, p, state)

	vars := []string{
		HostSocketEnv + "=" + filepath.Join(env.Dir, "agents", s.Name+".sock"),
		HostStateEnv + "=" + state,
		"AGENTYARD_AGENT=" + s.Address(),
		"COLORTERM=truecolor",
		"TZ=" + env.TZ,
	}
	var launch []string
	if hostOS == "windows" {
		launch = launchArgs(vars, p.HostEnv, s.Path, claude)
	} else {
		launch = append(append([]string{"env"}, vars...), hostExecEnv(p.HostEnv, s.Path, claude)...)
	}
	session, window := s.RexSession(), "agent"
	p.Rex = RexPlan{
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append([]string{"rex", "new", session, "--window", window, "--json", "--"}, launch...)},
		NewWindow:  Cmd{Argv: append([]string{"rex", "window", "new", "-s", session, window, "--json", "--"}, launch...)},
	}
	if s.Session == "resume" && !cont {
		p.Rex.Note = "no --continue yet: you have no conversation in " + s.Path + "; it's added once one exists"
	}
	return p, nil
}

// HostExec runs argv in dir on the host (no argv: a login shell there),
// for an unisolated agent's window and shells.
func HostExec(dir string, argv []string) []string {
	if hostOS == "windows" {
		return launchArgs(nil, "", dir, argv) // no argv: PowerShell there
	}
	if len(argv) == 0 {
		return []string{"sh", "-c", hostPrelude + `cd "$1" && exec "${SHELL:-/bin/sh}" -l`, "agentyard-shell", dir}
	}
	return append([]string{"sh", "-c", hostPrelude + `cd "$1" && shift && exec "$@"`, "agentyard-agent", dir}, argv...)
}

// ShellExec is how a window runs argv for this agent: in its VM, or on the
// host in its folder when the machine has no sandbox.
func ShellExec(s *Spec, isolation, vm, tz, workdir string, argv []string) []string {
	if isolation == IsolationNone {
		return HostExec(s.Path, argv)
	}
	return VMExec(vm, tz, workdir, argv)
}

// HostNote is the one line that says what an unisolated agent is.
func HostNote(user string) string {
	return "no sandbox on this machine: the agent runs as " + user + ", and can read and change everything this account can"
}

// hasClaudeConversation reports whether Claude (config dir cfg) has a
// conversation for workdir. Claude names a folder's directory after its
// path with every character but letters and digits as "-"; the older
// spelling, only "/" replaced, is checked too.
func hasClaudeConversation(cfg, workdir string) bool {
	for _, name := range []string{nonAlnum.ReplaceAllString(workdir, "-"), strings.ReplaceAll(workdir, "/", "-")} {
		if m, _ := filepath.Glob(filepath.Join(cfg, "projects", name, "*.jsonl")); len(m) > 0 {
			return true
		}
	}
	return false
}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9]`)

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// IsolationOn is the isolation the agent gets on a machine whose best is
// env.Isolation: the spec's own isolation:, else that best. Asking for a
// sandbox the machine lacks is an error that says so.
func (s *Spec) IsolationOn(env Env) (string, error) {
	machine := IsolationVM
	switch env.Isolation {
	case IsolationNone, IsolationGVisor:
		machine = env.Isolation
	}
	switch s.Isolation {
	case "":
		return machine, nil
	case IsolationNone:
		return IsolationNone, nil
	case IsolationGVisor:
		switch g := env.GVisor; {
		case g == nil || g.Runsc == "":
			return "", fmt.Errorf("%w: gVisor runs on Linux, and setup didn't install it here (agentyard setup --check says why)", ErrNoGVisor)
		case g.Why != "":
			return "", fmt.Errorf("%w: %s", ErrNoGVisor, g.Why)
		}
		return IsolationGVisor, nil
	case IsolationContainer:
		switch c := env.Container; {
		case c == nil || c.Engine == "":
			return "", fmt.Errorf("%w: it needs Docker or Podman here (agentyard setup --check says what it found)", ErrNoContainers)
		case c.Why != "":
			return "", fmt.Errorf("%w: %s", ErrNoContainers, c.Why)
		}
		return IsolationContainer, nil
	case IsolationVM:
		if machine != IsolationVM {
			return "", fmt.Errorf("%w: isolation: vm needs a smolvm microVM, and this machine can't run one (agentyard setup --check says why); use none to run without isolation", ErrNeedsSandbox)
		}
		return IsolationVM, nil
	}
	return "", fmt.Errorf("isolation: %q is none of vm, gvisor, devcontainer and none", s.Isolation)
}

// hostCredentials decides how an unisolated Claude logs in. With a login
// of its own the account's Claude uses it. Otherwise (or when the spec says
// forward, or names an API key) Claude holds a placeholder, and the swap
// proxy puts the daemon's credential in on its way to Anthropic: the same
// files and refresh as a VM agent's, so the token can rotate under a
// running Claude. auth: login leaves Claude to log in in its window.
func hostCredentials(s *Spec, env Env, p *Plan, state string) {
	var c Credential
	switch {
	case s.Auth.Mode == AuthAPIKey && s.Auth.APIKey != nil:
		c = Credential{Env: "ANTHROPIC_API_KEY", Prefix: "sk-ant-api03-", Hosts: []string{claudeAPIHost},
			Source: s.Auth.APIKey.String() + " (from mesh.yaml auth)",
			File:   filepath.Join(env.Dir, "secrets", s.Name+".anthropic-api-key")}
		p.AuthMode, p.AuthNote = AuthAPIKey, "the API key mesh.yaml names, swapped in by the daemon's proxy; Claude holds a placeholder"
		p.HostUnset = []string{"ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"}
	case s.Auth.Mode == AuthReuse && (s.Auth.Forward || !env.OwnClaudeLogin):
		c = Credential{Env: "CLAUDE_CODE_OAUTH_TOKEN", Prefix: "sk-ant-oat01-", Hosts: []string{claudeAPIHost},
			Source: "this machine's reused Claude login, or one forwarded by the machine you work on: access token only, never the refresh token; rewritten before it expires",
			File:   filepath.Join(env.Dir, "secrets", "claude-access-token")}
		p.AuthMode = AuthReuse
		p.AuthNote = "no Claude login of this account's own: the daemon's (forwarded, when the machine you work on allows it), swapped in by its proxy; Claude holds a placeholder"
		if s.Auth.Forward {
			p.AuthNote = "a login forwarded by the machine you work on (or this machine's own), swapped in by the daemon's proxy; Claude holds a placeholder"
		}
		p.HostUnset = []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN"}
	case s.Auth.Mode == AuthLogin:
		p.AuthMode, p.AuthNote = AuthLogin, "Claude's own login: log in once in the agent's window"
		return
	default:
		return
	}
	c.InVM = "nothing secret: " + c.Env + " is a placeholder the daemon's swap proxy replaces on requests to " + strings.Join(c.Hosts, ", ")
	p.Credentials = []Credential{c}
	p.HostEnv = filepath.Join(state, "host", "env")
}

// hostExecEnv is HostExec, sourcing envFile first when there is one: the
// placeholders go in a 0600 file rather than on the command line, where
// another account could read them in ps.
func hostExecEnv(envFile, dir string, argv []string) []string {
	if envFile == "" {
		return HostExec(dir, argv)
	}
	return append([]string{"sh", "-c", hostPrelude + `set -a && . "$1" && set +a && cd "$2" && shift 2 && exec "$@"`, "agentyard-agent", envFile, dir}, argv...)
}

// launchArgs is `agentyard guest launch`: argv run in dir, with vars set and
// envFile's lines applied first (no argv: a shell).
func launchArgs(vars []string, envFile, dir string, argv []string) []string {
	out := []string{HostLauncher, "guest", "launch", "--cd", dir}
	if envFile != "" {
		out = append(out, "--env-file", envFile)
	}
	for _, v := range vars {
		out = append(out, "--env", v)
	}
	return append(append(out, "--"), argv...)
}

// hookExe is how a hook command names agentyard. On Windows, Claude Code
// runs hooks in Git Bash if it's installed and in PowerShell if not; a
// bare path with forward slashes and no spaces works in both (the short
// 8.3 name drops the spaces).
func hookExe(exe string) string {
	if hostOS != "windows" {
		return shellQuote(exe)
	}
	p := strings.ReplaceAll(shortPath(exe), `\`, "/")
	if strings.ContainsAny(p, " '\"&;|()$`") {
		return shellQuote(p) // Git Bash's way; PowerShell would need & first
	}
	return p
}

// hostAuthNote says which login an unisolated agent's Claude uses.
func hostAuthNote(s *Spec) string {
	return "this account's own Claude login (claude logs in or refreshes it itself)"
}
