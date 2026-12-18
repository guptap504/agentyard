package spec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/smolmesh/smolmesh/internal/config"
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

// ErrNeedsSandbox: what the spec asks for only works in a VM.
var ErrNeedsSandbox = errors.New("needs a sandbox, and this machine has none")

// HostSocketEnv and HostStateEnv point an unisolated agent's hooks and
// MCP server (smolmesh guest, on the host) at its socket and state dir:
// the paths a VM mounts at /run/smolmesh.sock and /state.
const (
	HostSocketEnv = "SMOLMESH_SOCK"
	HostStateEnv  = "SMOLMESH_STATE"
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
// smolmesh adds only its hooks, its MCP server and the spec's instructions
// (--settings, --mcp-config and --append-system-prompt-file, which add to
// the user's). Nothing is built or created, and nothing is contained: the
// agent can read and change everything the account can.
func PlanHost(s *Spec, env Env) (*Plan, error) {
	switch {
	case s.Harness != "claude":
		return nil, fmt.Errorf("%w: %s runs only in a VM so far", ErrNeedsSandbox, s.Harness)
	case s.Worker():
		return nil, fmt.Errorf("%w: an ephemeral project's worker gets its own clone in a VM", ErrNeedsSandbox)
	case s.Kind == KindOrchestrator:
		return nil, fmt.Errorf("%w: an orchestrator's projects are mounted into its VM", ErrNeedsSandbox)
	case s.RexInVM():
		return nil, fmt.Errorf("%w: rex: vm puts the session on a Rex server in the VM; use rex: host", ErrNeedsSandbox)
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

	settings, err := claudeSettingsWith(s, shellQuote(env.HostExe), nil)
	if err != nil {
		return nil, err
	}
	mcp, err := marshal(map[string]any{"mcpServers": claudeServers(s, env.HostExe)})
	if err != nil {
		return nil, err
	}
	p := &Plan{
		Address:   s.Address(),
		Isolation: IsolationNone,
		AuthMode:  "host",
		AuthNote:  hostAuthNote(s),
		Instance:  InstancePlan{Name: HostMachine},
		Render: []RenderedFile{
			{Path: settingsFile, Purpose: "smolmesh hooks (" + fmt.Sprint(len(claudeHooks)) + " events) and permission mode " + permissionMode(s) + ", added to your own settings with --settings", Content: settings},
			{Path: mcpFile, Purpose: "smolmesh's MCP server and the spec's, added to your own with --mcp-config", Content: mcp},
		},
	}
	// setup links the account's Claude into runtime/bin, so a Rex server
	// started without ~/.local/bin on its PATH still finds it.
	exe := "claude"
	if linked := filepath.Join(env.Dir, "runtime", "bin", "claude"); fileExists(linked) {
		exe = linked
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

	launch := append([]string{"env",
		HostSocketEnv + "=" + filepath.Join(env.Dir, "agents", s.Name+".sock"),
		HostStateEnv + "=" + state,
		"SMOLMESH_AGENT=" + s.Address(),
		"COLORTERM=truecolor",
		"TZ=" + env.TZ,
	}, HostExec(s.Path, claude)...)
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
	if len(argv) == 0 {
		return []string{"sh", "-c", `cd "$1" && exec "${SHELL:-/bin/sh}" -l`, "smolmesh-shell", dir}
	}
	return append([]string{"sh", "-c", `cd "$1" && shift && exec "$@"`, "smolmesh-agent", dir}, argv...)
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
	if env.Isolation == IsolationNone {
		machine = IsolationNone
	}
	switch s.Isolation {
	case "":
		return machine, nil
	case IsolationNone:
		return IsolationNone, nil
	case IsolationGVisor:
		return "", fmt.Errorf("%w: isolation: gvisor isn't built yet (P16); use vm, or none to run without isolation", ErrNeedsSandbox)
	case IsolationVM:
		if machine == IsolationNone {
			return "", fmt.Errorf("%w: isolation: vm needs a smolvm microVM, and this machine can't run one (smolmesh setup --check says why); use none to run without isolation", ErrNeedsSandbox)
		}
		return IsolationVM, nil
	}
	return "", fmt.Errorf("isolation: %q is none of vm, gvisor and none", s.Isolation)
}

// hostAuthNote says which login an unisolated agent's Claude uses.
func hostAuthNote(s *Spec) string {
	if s.Auth.Forward {
		return "this account's own Claude login: a forwarded token isn't used without isolation yet, so log in once in the agent's window"
	}
	return "this account's own Claude login (claude logs in or refreshes it itself)"
}
