package spec

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/harness"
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
// doesn't choose one: auto, where the harness works without asking and
// stops at what looks risky. Skipping every prompt is the VM default because
// the VM contains the agent; here nothing does, so that takes an explicit
// permissions: skip.
func HostPermissions(s *Spec) string {
	if s.Sources["permissions"] == FromBuiltin {
		return config.PermAuto
	}
	return s.Permissions.Mode
}

// PlanHost is PlanSpawn for a machine with no sandbox. The agent is this
// account's own harness, in the project folder, in the project's Rex
// session on this host: it uses the account's own login and settings, and
// agentyard adds only its hooks, its MCP server and the spec's
// instructions (the adapter says how). Nothing is built or created, and
// nothing is contained: the agent can read and change everything the
// account can.
func PlanHost(s *Spec, env Env) (*Plan, error) {
	a, err := s.Adapter()
	if err != nil {
		return nil, err
	}
	// Why it would run unisolated: its own setting, or a machine with none.
	why := "and this machine has none"
	if s.Isolation == IsolationNone {
		why = "but it's set to isolation: none (remove that, or pick vm, gvisor or devcontainer)"
	}
	switch {
	case !harness.Runs(a, IsolationNone):
		return nil, fmt.Errorf("%w, %s: %s runs only in a sandbox so far", ErrNeedsSandbox, why, s.Harness)
	case s.Worker():
		return nil, fmt.Errorf("%w, %s: an ephemeral project's worker gets its own clone in a VM", ErrNeedsSandbox, why)
	case s.Kind == KindOrchestrator:
		return nil, fmt.Errorf("%w, %s: an orchestrator's projects are mounted into its sandbox, and it manages agentyard for you, so it never runs unisolated", ErrNeedsSandbox, why)
	case s.Kind == KindScratch:
		return nil, fmt.Errorf("%w, %s: a scratch agent has no folder to work in, so it never runs unisolated", ErrNeedsSandbox, why)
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
	in := s.harnessInput(env, IsolationNone, "")
	in.HostBinary = hostBinary(env.Dir, a.Info().Binary)
	hc, err := a.Configure(in)
	if err != nil {
		return nil, err
	}
	p := &Plan{
		Address:   s.Address(),
		Isolation: IsolationNone,
		Instance:  InstancePlan{Name: HostMachine},
	}
	p.applyConfig(s, env.Dir, hc)
	if len(p.Credentials) > 0 {
		p.HostEnv = filepath.Join(state, "host", "env")
	}
	cont := hc.Continues

	vars := []string{
		HostSocketEnv + "=" + s.hostSocket(env),
		HostStateEnv + "=" + state,
		"AGENTYARD_AGENT=" + s.Address(),
		"COLORTERM=truecolor",
		"TZ=" + env.TZ,
	}
	vars = append(vars, hc.Env...) // the harness's own: self-update off, …
	// Elsewhere the harness gets what the account's login shell sets up in
	// the folder (its startup files and prompt hooks), as a terminal there
	// would; Windows gives every program the account's environment.
	login := ""
	if hostOS != "windows" {
		login = filepath.Join(state, LoginEnvReport)
	}
	keep := hc.Launch.Keep
	if in.Apart {
		// What the account's shell sets up for its own harness: a login, a
		// backend, a config home.
		keep = slices.Clone(keep)
		for _, v := range AccountVars(a) {
			if !slices.Contains(keep, v) {
				keep = append(keep, v)
			}
		}
	}
	launch := launchArgs(vars, p.HostEnv, s.Path, login, keep, hc.Launch.Argv)
	if login != "" {
		launch = s.startLaunch(launch, nil)
	} else { // Windows, where only the start commands change the environment
		launch = s.startLaunch(launch, []string{"--report", filepath.Join(state, LoginEnvReport), "--keep", strings.Join(keep, ",")})
	}
	session, window := s.RexSession(), s.RexWindow()
	newArgs, winArgs := []string{"rex", "new", session, "--window", window, "--json"}, []string{"rex", "window", "new", "-s", session, window, "--json"}
	if login != "" {
		// Rex would run it through the login shell's environment first
		// (the non-interactive part): the launch reads it instead, once,
		// so a key a startup file exports can't get past the auth kept.
		newArgs, winArgs = append(newArgs, "--shell=none"), append(winArgs, "--shell=none")
	}
	p.Rex = RexPlan{
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append(append(newArgs, "--"), launch...)},
		NewWindow:  Cmd{Argv: append(append(winArgs, "--"), launch...)},
	}
	if s.Session == "resume" && !cont {
		p.Rex.Note = noContinueYet(hc.Launch, "you have no conversation in "+s.Path)
	}
	return p, nil
}

// AccountVars are the variables an account sets up for its own copy of a
// harness: its credentials, its backend and its config home.
func AccountVars(a harness.Adapter) []string {
	out := slices.Clone(a.Info().HomeVars)
	if h := a.Auth().Host; h != nil {
		out = append(append(out, h.EnvKeys...), h.BackendKeys...)
	}
	return out
}

// HostExec runs argv in dir on the host (no argv: the account's login
// shell there, LoginShell), for an unisolated agent's window and shells.
func HostExec(dir string, argv []string) []string {
	if hostOS == "windows" {
		return launchArgs(nil, "", dir, "", nil, argv) // no argv: PowerShell there
	}
	if len(argv) == 0 {
		argv = LoginShell
	}
	return append([]string{"sh", "-c", hostPrelude + `cd "$1" && shift && exec "$@"`, "agentyard-agent", dir}, argv...)
}

// guestLaunchEcho is agentyard guest launch running argv in dir after
// printing line ("$ line"): a Windows tab's command.
func guestLaunchEcho(exe, dir, line string, argv []string) []string {
	out := []string{exe, "guest", "launch"}
	if dir != "" {
		out = append(out, "--cd", dir)
	}
	return append(append(out, "--echo", line, "--"), argv...)
}

// ShellExec is how a window runs argv for this agent: in its VM, or on the
// host in its folder when the machine has no sandbox.
func ShellExec(s *Spec, isolation, vm, tz, workdir string, argv []string) []string {
	if isolation == IsolationNone {
		return HostExec(s.Path, argv)
	}
	return VMExec(vm, tz, workdir, argv)
}

// sandboxWindow is a sandboxed agent's window: argv (its sandbox's exec),
// run on the host through `agentyard guest window`, which keeps from Rex
// the image commands that name a file. Rex opens those on this machine, not
// in the sandbox: they'd tell the agent which files are here, and one kind
// deletes the file. An unisolated agent's windows don't go through it: its
// programs can open the files themselves.
func sandboxWindow(argv []string) []string {
	return append([]string{HostLauncher, "guest", "window", "--"}, argv...)
}

// HostNote is the one line that says what an unisolated agent is.
func HostNote(user string) string {
	return "no sandbox on this machine: the agent runs as " + user + ", and can read and change everything this account can"
}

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

// launchArgs is `agentyard guest launch`: argv run in dir, with vars set
// and envFile's lines applied first (no argv: a shell). With report, the
// login shell's environment comes first, keeping vars and keep.
func launchArgs(vars []string, envFile, dir, report string, keep, argv []string) []string {
	return guestLaunch(HostLauncher, vars, envFile, dir, report, keep, argv)
}

// LoginEnvReport is the file in an agent's state dir where its harness's
// launch says how reading the login shell's environment went (the broker
// reads it at SessionStart).
const LoginEnvReport = "login-env.json"

// guestLaunch is exe's `guest launch` command line.
func guestLaunch(exe string, vars []string, envFile, dir, report string, keep, argv []string) []string {
	return guestLaunchAs(exe, vars, envFile, dir, report, "", keep, argv)
}

// guestLaunchAs is guestLaunch, ending the harness the last launch with
// pidfile replace started first ("" for none).
func guestLaunchAs(exe string, vars []string, envFile, dir, report, replace string, keep, argv []string) []string {
	out := []string{exe, "guest", "launch"}
	if dir != "" {
		out = append(out, "--cd", dir)
	}
	if report != "" {
		out = append(out, "--login-env", "--report", report)
		if len(keep) > 0 {
			out = append(out, "--keep", strings.Join(keep, ","))
		}
	}
	if envFile != "" {
		out = append(out, "--env-file", envFile)
	}
	if replace != "" {
		out = append(out, "--replace", replace)
	}
	for _, v := range vars {
		out = append(out, "--env", v)
	}
	return append(append(out, "--"), argv...)
}

// LaunchFirst is argv, a window's command line with a guest launch in it, with
// first run there right before the harness.
func LaunchFirst(argv, first []string) []string {
	var add []string
	for _, a := range first {
		add = append(add, "--first", a)
	}
	return launchWith(argv, add)
}

// launchWith is argv with flags given to the guest launch in it.
func launchWith(argv, flags []string) []string {
	for i := 0; i+1 < len(argv) && len(flags) > 0; i++ {
		if argv[i] == "guest" && argv[i+1] == "launch" {
			return slices.Insert(slices.Clone(argv), i+2, flags...)
		}
	}
	return argv
}

// Starts says whether the agent has start commands (shell_start:).
func (s *Spec) Starts() bool { return s != nil && strings.TrimSpace(s.ShellStart) != "" }

// startLaunch is argv, a guest launch, running the agent's start commands
// first if it has any; more are flags it then needs too.
func (s *Spec) startLaunch(argv, more []string) []string {
	if !s.Starts() {
		return argv
	}
	return launchWith(argv, append([]string{"--start"}, more...))
}

// StartTab is how a tab of an agent with start commands runs argv, or a
// shell (`agentyard guest shell`, which gets them from the daemon, so
// they're on no command line). A note is printed first. In a sandbox it's
// what its exec runs; hostDir, for an unisolated agent, is where it starts
// on this machine.
func (s *Spec) StartTab(env Env, hostDir, note string, argv []string) []string {
	out := []string{guestBinary, "guest", "shell", "--env", ReportDir}
	if hostDir != "" {
		out = []string{HostLauncher, "guest", "shell", "--sock", s.hostSocket(env), "--cd", hostDir}
	}
	if note != "" {
		out = append(out, "--note", note)
	}
	return append(append(out, "--"), argv...)
}

// hostSocket is the agent's socket on this machine.
func (s *Spec) hostSocket(env Env) string { return filepath.Join(env.Dir, "agents", s.Name+".sock") }

// sandboxLaunch starts a sandbox's harness with what its login shell
// sets up in /workspace, keeping the sandbox's own variables (vars, as
// K=V; PATH aside: its login shells put agentyard's layers back on it) and
// setting own, a subagent's.
// It ends the harness the last start left first: a sandbox's exec leaves
// it running when its window goes, and a restart keeps the sandbox.
func (s *Spec) sandboxLaunch(vars, own []string, envFile string, argv []string) []string {
	seen := map[string]bool{"PATH": true}
	var keep []string
	for _, kv := range append(vars, GitEnv()...) { // GitEnv: the exec's -e, kept over a login profile's

		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "AGENTYARD_") || strings.HasPrefix(k, "REX_") {
			continue // always kept
		}
		if !seen[k] {
			seen[k] = true
			keep = append(keep, k)
		}
	}
	slices.Sort(keep)
	return guestLaunchAs(guestBinary, own, envFile, "", s.guestState()+"/"+LoginEnvReport, s.guestState()+"/"+HarnessPIDFile, keep, argv)
}

// HarnessPIDFile is where, in the agent's state in its sandbox, the running harness's
// launch keeps its pid (guest launch --replace).
const HarnessPIDFile = "harness.pid"

// EndHarness is the command, run in a running sandbox before its harness
// starts again, that ends the one the last start left with everything it
// started: a sandbox's exec doesn't end its process when its window goes.
func (s *Spec) EndHarness() []string {
	return []string{guestBinary, "guest", "end", s.guestState() + "/" + HarnessPIDFile}
}

// hookExe is how a hook command names agentyard. On Windows a harness may
// run hooks in Git Bash or in PowerShell (whichever it finds); a bare path with forward slashes and no spaces works in both
// (the short 8.3 name drops the spaces).
func hookExe(exe string) string {
	if hostOS != "windows" {
		return harness.ShellQuote(exe)
	}
	p := strings.ReplaceAll(shortPath(exe), `\`, "/")
	if strings.ContainsAny(p, " '\"&;|()$`") {
		return harness.ShellQuote(p) // Git Bash's way; PowerShell would need & first
	}
	return p
}
