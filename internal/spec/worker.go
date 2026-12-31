package spec

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"

	"github.com/guptap504/agentyard/internal/config"
)

// lifecycle: ephemeral (PLAN.md §2, spike P10): the project has
// no long-lived agent. Each task sent to it gets its own worker: a VM
// created cold from the project's template, with a `git clone --shared`
// of the project as /workspace, a fresh state dir and its own socket. Its
// commits come back as branch agentyard/<task>, through a git bundle, and
// the worker is deleted afterwards.

// Worker labels, beside agentyard.agent (the project), template, create and
// home.
const (
	LabelTask  = "agentyard.task"
	LabelRole  = "agentyard.role"
	RoleWorker = "worker"
)

// MaxSocketPath is the longest Unix socket path macOS takes (sun_path is
// 104 bytes, NUL included).
const MaxSocketPath = 103

// taskIDRE is an agentyard task id: workers are named after one.
var taskIDRE = regexp.MustCompile(`^t-[0-9]+$`)

// WorkerAddress is a worker's address: <project>#<task>.
func WorkerAddress(project, task string) string { return project + "#" + task }

// ParseWorker splits a worker address into its project and task.
func ParseWorker(addr string) (project, task string, ok bool) {
	for i := len(addr) - 1; i > 0; i-- {
		if addr[i] == '#' {
			project, task = addr[:i], addr[i+1:]
			if config.ValidName(project) == nil && taskIDRE.MatchString(task) {
				return project, task, true
			}
			return "", "", false
		}
	}
	return "", "", false
}

// WorkerVM is a worker's VM: <project>-<task>.
func WorkerVM(project, task string) string { return project + "-" + task }

// WorkerSocket is a worker's agent socket, bridged into its VM at
// /run/agentyard.sock like any agent's: the path is the identity.
func WorkerSocket(dir, project, task string) string {
	return filepath.Join(dir, "agents", project+"--"+task+".sock")
}

// WorkerClone is the worker's workspace on the host: a git clone --shared
// of the project, mounted at /workspace.
func WorkerClone(dir, project, task string) string {
	return filepath.Join(dir, "work", project, task)
}

// WorkerOut is the worker's result dir, mounted at /out: the bundle of its
// commits is written there.
func WorkerOut(dir, project, task string) string { return WorkerClone(dir, project, task) + ".out" }

// WorkerStateDir is the worker's state dir: rendered fresh from the spec,
// never the project agent's own.
func WorkerStateDir(dir, project, task string) string {
	return filepath.Join(dir, "state", project, "tasks", task)
}

// WorkerBranch is the branch a worker works on, and lands as.
func WorkerBranch(task string) string { return "agentyard/" + task }

// Worker reports whether the spec is a worker's (ForTask).
func (s *Spec) Worker() bool { return s.Task != "" }

// VMName is the agent's VM: <name>-agent, or a worker's <project>-<task>,
// after its home's VMPrefix.
func (s *Spec) VMName() string {
	if s.Task != "" {
		return s.VMPrefix + WorkerVM(s.Name, s.Task)
	}
	return AgentVM(s.VMPrefix, s.Name)
}

// AgentVM is the VM of the agent name in the home whose VMPrefix is prefix.
func AgentVM(prefix, name string) string { return prefix + name + "-agent" }

// SSHSocketPath is the agent's SSH agent socket: the daemon's filter in
// front of the user's keys, bridged in at SSHGuestSocket.
func (s *Spec) SSHSocketPath(dir string) string {
	return filepath.Join(dir, "agents", s.Name+".ssh.sock")
}

// UsesSSH reports whether the agent gets the user's SSH keys: it has
// some, and a sandbox (with none it uses the user's SSH itself), and it
// isn't a worker.
func (s *Spec) UsesSSH(isolation string) bool {
	return s.SSH.On() && s.Task == "" && isolation != IsolationNone
}

// SSHGuestSocket is where a sandbox reaches its SSH agent
// (sshagent.GuestSocket, relay.GuestSSH).
const SSHGuestSocket = "/run/agentyard-ssh.sock"

// SSHEnv is the sandbox environment that points ssh and git at the
// agent's SSH agent and its config (/state/ssh, written at each start).
func SSHEnv() []string {
	return []string{"SSH_AUTH_SOCK=" + SSHGuestSocket, "GIT_SSH_COMMAND=ssh -F /state/ssh/config"}
}

// SSHConfig is the agent's /state/ssh/config: the agent socket, the
// known hosts agentyard wrote, no agent forwarding; proxied (gVisor, dev
// containers) goes out through its HTTPS proxy.
func SSHConfig(proxied bool) string {
	c := "# agentyard: your SSH keys, used through agentyard (they aren't in this sandbox)\n" +
		"Host *\n" +
		"  IdentityAgent " + SSHGuestSocket + "\n" +
		"  UserKnownHostsFile /state/ssh/known_hosts\n" +
		"  StrictHostKeyChecking yes\n" +
		"  ForwardAgent no\n"
	if proxied {
		c += "  ProxyCommand " + guestBinary + " guest connect %h %p\n"
	}
	return c
}

// SocketPath is the agent's socket on the host.
func (s *Spec) SocketPath(dir string) string {
	if s.Task != "" {
		return WorkerSocket(dir, s.Name, s.Task)
	}
	return filepath.Join(dir, "agents", s.Name+".sock")
}

// resolveEphemeral fills Ephemeral from the layers and applies what
// lifecycle: ephemeral forces. Called by Resolve once Lifecycle and Rex
// are known.
func (s *Spec) resolveEphemeral(layers []layer) {
	if s.Kind != KindProject {
		s.Warnings = append(s.Warnings, "lifecycle: ephemeral is for projects; an agent without a folder runs on-demand")
		s.Lifecycle = "on-demand"
		return
	}
	e := get(s, layers, "ephemeral", func(l *config.Layer) config.Opt[config.Ephemeral] { return l.Ephemeral })
	if e.MaxParallel == 0 {
		e.MaxParallel = config.DefaultMaxParallel
	}
	if e.Base == "" {
		e.Base = config.BaseHead
	}
	s.Ephemeral = &e
	// Every task starts a fresh conversation in a fresh VM.
	if s.Session != "fresh" {
		s.Session = "fresh"
		s.Sources["session"] = FromBuiltin
	}
	if s.RexInVM() {
		// The project has no VM of its own to hold a Rex server, and a
		// worker's window must be in the project's session (P10 open
		// question): workers use your Rex server.
		s.Warnings = append(s.Warnings, "rex: vm doesn't apply to an ephemeral project yet: its workers' windows are on your Rex server (rex: host)")
		s.Rex = config.RexHost
	}
	if len(s.Ports) > 0 {
		s.Warnings = append(s.Warnings, "ports aren't forwarded to an ephemeral project's workers: parallel workers would take the same host port")
	}
}

// ForTask is the worker spec for one task of an ephemeral project: the
// project's spec, with the worker's identity, a fresh session, no ports
// (parallel workers would clash), no extra windows, no idle_timeout and
// rex: host.
func (s *Spec) ForTask(task string) *Spec {
	w := *s
	w.Kind, w.Task, w.Subs = KindWorker, task, nil
	w.Session = "fresh"
	w.Ports = []config.Port{}
	w.Windows = []config.Window{}
	w.IdleTimeout = 0
	w.Rex = config.RexHost
	w.Toolchain.RexVersion = ""
	w.Approval = false // the project's approval applied before the worker was made
	w.Warnings = slices.Clone(s.Warnings)
	return &w
}

// WorkerPlan is the part of a worker's plan that isn't a resident agent's:
// its workspace and how its result comes back.
type WorkerPlan struct {
	Task    string `json:"task"`
	Branch  string `json:"branch"`  // agentyard/<task>: the worker's branch, and the one it lands as
	Clone   string `json:"clone"`   // host workspace, mounted at /workspace
	Objects string `json:"objects"` // the project's object store, mounted read-only at the same path (the clone's alternates)
	Out     string `json:"out"`     // the result dir, mounted at /out
	Socket  string `json:"socket"`
	// Staged: the VM works on a copy of the clone on its own disk
	// (WorkerStaged), which the broker hands to the agent user after
	// each start; a graceful stop copies it back.
	Staged bool `json:"staged,omitempty"`
}

// checkSocket refuses a socket path macOS can't bind.
func checkSocket(path string) error {
	if len(path) > MaxSocketPath {
		return fmt.Errorf("the agent socket %s is %d bytes, over macOS's limit of %d: use a shorter project name or agentyard home", path, len(path), MaxSocketPath)
	}
	return nil
}
