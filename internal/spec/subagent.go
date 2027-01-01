package spec

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	toollayer "github.com/guptap504/agentyard/internal/layer"
)

// A subagent (config.Subagent) runs as an agent of its own, in what its main
// agent runs in: the same folder, sandbox, Rex session and logins, with its
// own harness, model, conversation, window and state dir. The sandbox is made
// for the main agent and all its subagents, whichever starts first.

// SubsDir is the folder of an agent's state dir that its subagents' are in, so
// that its sandbox has them with no mount of their own.
const SubsDir = "subs"

// SubIdle is subagent_idle_timeout where nothing sets it: a subagent is there
// for what it's sent, and continues its conversation at the next message, so
// it needn't take memory meanwhile.
const SubIdle = 5 * time.Minute

// ForSub is the spec of s's subagent c.
func (s *Spec) ForSub(m *config.Mesh, c *config.Subagent) *Spec {
	x := *s
	x.Main, x.Sub, x.Subs = s, c.Name, nil
	x.Sources, x.EntrySources = maps.Clone(s.Sources), maps.Clone(s.EntrySources)
	x.Warnings = []string{}
	x.Windows, x.Ports = []config.Window{}, []config.Port{} // the main agent's to open
	x.Coordinates = nil
	x.Held, x.Hold = nil, nil // the main agent's start says
	x.Lifecycle = "on-demand"
	own := func(key string, o config.Opt[string], to *string) {
		if o.Set {
			*to, x.Sources[key] = o.V, FromMesh
		}
	}
	x.Description = ""
	delete(x.Sources, "description")
	own("description", c.Overrides.Description, &x.Description)
	own("instructions", c.Overrides.Instructions, &x.Instructions)
	own("session", c.Overrides.Session, &x.Session)
	if h := c.Overrides.Harness; h.Set && h.V != s.Harness {
		x.Harness, x.Sources["harness"] = h.V, FromMesh
		x.Script = scriptOf(h.V)
		x.Model = "" // the main agent's is its harness's
		delete(x.Sources, "model")
		x.Toolchain.HarnessVersion = "latest"
		if v, ok := HarnessVersion(h.V); ok {
			x.Toolchain.HarnessVersion = v
		}
		x.Sources["harness_version"] = FromBuiltin
		x.Auth = s.authFor(h.V)
	}
	own("model", c.Overrides.Model, &x.Model)
	x.IdleTimeout, x.Sources["idle_timeout"] = s.SubIdle, s.Sources["subagent_idle_timeout"]
	x.Peers = orEmpty(m.PeersOf(x.Address()))
	if c.Instances > 1 { // each task begins a new conversation
		x.Instances, x.Session, x.Sources["session"] = c.Instances, "fresh", FromMesh
	}
	return &x
}

// forSubs are the specs of s's subagent c: its own, and its further
// instances', which differ from it by name alone.
func (s *Spec) forSubs(m *config.Mesh, c *config.Subagent) []*Spec {
	first := s.ForSub(m, c)
	out := []*Spec{first}
	for _, name := range c.Names()[1:] {
		x := *first
		x.Sub, x.Instances = name, 0
		x.Sources, x.EntrySources = maps.Clone(first.Sources), maps.Clone(first.EntrySources)
		x.Warnings = []string{}
		out = append(out, &x)
	}
	return out
}

// subDir is the folder a subagent's state is in, in SubsDir: its name, or
// review.2 for review#2, as "#" means something in URLs and shells.
func subDir(name string) string { return strings.Replace(name, "#", ".", 1) }

// SubDirs are the state dirs, in the agentyard home dir, of the subagent at
// addr with those of every instance it may have had.
func SubDirs(dir, agent, sub string) []string {
	out := []string{(&Spec{Name: agent, Sub: sub}).StateDir(dir)}
	for n := 2; n <= config.MaxInstances; n++ {
		out = append(out, (&Spec{Name: agent, Sub: fmt.Sprintf("%s#%d", sub, n)}).StateDir(dir))
	}
	return out
}

// Told is the spec of another machine's agent s's subagent name, whose own
// settings are in the mesh.yaml there.
func (s *Spec) Told(name string) *Spec {
	x := *s
	x.Main, x.Sub, x.Subs = s, name, nil
	x.Harness, x.Model, x.Description, x.Warnings = "", "", "", nil
	return &x
}

// Subagent is s's subagent called name, or nil.
func (s *Spec) Subagent(name string) *Spec {
	for _, x := range s.Subs {
		if x.Sub == name {
			return x
		}
	}
	return nil
}

// Whole is the main agent of a subagent, or s itself.
func (s *Spec) Whole() *Spec {
	if s.Main != nil {
		return s.Main
	}
	return s
}

// SandboxState is the state dir that the agent's sandbox has as /state: its
// own, or for a subagent its main agent's.
func (s *Spec) SandboxState(dir string) string { return s.Whole().StateDir(dir) }

// guestState is where the agent sees its own state dir in its sandbox.
func (s *Spec) guestState() string {
	if s.Sub != "" {
		return "/state/" + SubsDir + "/" + subDir(s.Sub)
	}
	return "/state"
}

// StateRoot splits an agent's state dir into the one that's mounted into its
// sandbox and the rest: what's below it is the sandbox's to change, so a
// writer on this machine opens it from there and follows no link out of it.
func StateRoot(stateDir string) (root, rel string) {
	up := filepath.Dir(stateDir)
	if filepath.Base(up) == SubsDir {
		return filepath.Dir(up), SubsDir + "/" + filepath.Base(stateDir)
	}
	return stateDir, "."
}

// NoSubagents says why the agent can't have any ("" if it can).
func (s *Spec) NoSubagents() string {
	switch {
	case s.Lifecycle == "ephemeral":
		return "each task sent to an ephemeral project gets a worker of its own (lifecycle: ephemeral)"
	case s.RexInVM():
		return "with rex: vm its windows are in its VM; use rex: host"
	}
	return ""
}

// needs are what a sandbox is made with beside its main agent's own: the
// hosts, credentials and tools of the subagents' harnesses.
type needs struct {
	egress []string
	creds  []Credential
	tools  []toollayer.Layer
}

// subNeeds are s's subagents' needs under iso. One that can't be configured is
// left out: its own start says why.
func (s *Spec) subNeeds(env Env, iso, sandbox string, p *Plan) needs {
	var n needs
	if s.NoSubagents() != "" {
		return n
	}
	for _, x := range s.Subs {
		if config.Instance(x.Address()) > 1 {
			continue // as the first's
		}
		a, err := x.Adapter()
		if err != nil || !runs(x, iso) {
			continue
		}
		hc, err := a.Configure(x.harnessInput(env, iso, sandbox))
		if err != nil {
			continue
		}
		xp := &Plan{Address: x.Address(), Isolation: p.Isolation}
		xp.applyConfig(x, env.Dir, hc)
		for _, c := range xp.Credentials {
			if !slices.ContainsFunc(slices.Concat(p.Credentials, n.creds), func(o Credential) bool { return o.Env == c.Env || o.Binding == c.Binding }) {
				n.creds = append(n.creds, c)
			}
		}
		n.egress = append(n.egress, hc.Egress...)
		if x.Harness == s.Harness {
			continue
		}
		if ls, err := x.ToolLayers(); err == nil {
			n.tools = append(n.tools, ls...)
		}
	}
	return n
}

// withTools are tools with those of more that aren't there by name: a
// subagent's harness and what it runs with.
func withTools(tools, more []toollayer.Layer) []toollayer.Layer {
	out := slices.Clone(tools)
	at := slices.IndexFunc(out, func(l toollayer.Layer) bool { return l.After })
	for _, l := range more {
		if slices.ContainsFunc(out, func(o toollayer.Layer) bool { return o.Name == l.Name }) {
			continue
		}
		if at >= 0 && !l.After {
			out = slices.Insert(out, at, l)
			at++
		} else {
			out = append(out, l)
		}
	}
	return out
}

// planSub is PlanSpawn for a subagent in a sandbox: its main agent's template
// and instance, with its own harness's config, credentials and window.
func planSub(s *Spec, env Env, iso string) (*Plan, error) {
	if why := s.Main.NoSubagents(); why != "" {
		return nil, fmt.Errorf("%s has no subagents to start: %s", s.Main.Address(), why)
	}
	a, err := s.Adapter()
	if err != nil {
		return nil, err
	}
	if !runs(s, iso) {
		return nil, fmt.Errorf("%s doesn't run where %s does (isolation %s); it runs under %s", s.Harness, s.Main.Address(), iso, strings.Join(a.Info().Isolations, ", "))
	}
	whole := *s.Main
	p, err := planSandbox(&whole, env, iso)
	if err != nil {
		return nil, err
	}
	others := slices.Concat(p.Credentials, p.others)
	hc, err := a.Configure(s.harnessInput(env, iso, sandboxName(iso)))
	if err != nil {
		return nil, err
	}
	p.Address, p.Rex = s.Address(), RexPlan{}
	p.applyConfig(s, env.Dir, hc)
	for i, c := range p.Credentials {
		p.Credentials[i].Warn = vmWarning(iso, c)
		for _, o := range others {
			if iso == IsolationVM && (o.Env == c.Env || o.Binding == c.Binding) && (o.Env != c.Env || o.File != c.File) {
				return nil, fmt.Errorf("%s and another agent in %s's VM sign in to %s differently, and one VM can't hold both: give them the same harness or login, or another isolation", s.Address(), s.Name, strings.Join(c.Hosts, ", "))
			}
		}
	}
	tools, err := s.ToolLayers()
	if err != nil {
		return nil, err
	}
	if p.Runs, err = s.runsLayer(env, tools); err != nil {
		return nil, err
	}

	// Its own variables go with its launch: the sandbox's are the main
	// agent's.
	vars := []string{HostStateEnv + "=" + s.guestState(), "AGENTYARD_AGENT=" + s.Address()}
	if hc.Home.Env != "" {
		vars = append(vars, hc.Home.Env)
	}
	vars = append(vars, hc.Env...)
	name := s.Address() + " (agentyard)"
	vars = append(vars, "GIT_AUTHOR_NAME="+name, "GIT_COMMITTER_NAME="+name)
	envFile := ""
	if p.Container != nil {
		c := *p.Container
		c.EnvFile, envFile = filepath.Join(s.StateDir(env.Dir), "env"), s.guestState()+"/env"
		p.Container = &c
	}
	launch := s.startLaunch(s.sandboxLaunch(p.vars, vars, envFile, hc.Launch.Argv), nil)
	vm := s.VMName()
	switch iso {
	case IsolationContainer:
		launch = ContainerExec(env.Container.Engine, vm, env.TZ, "", launch)
	case IsolationGVisor:
		launch = GVisorExec(env.GVisor, vm, env.TZ, s.Workdir(), launch)
	default:
		launch = VMExec(vm, env.TZ, "", launch)
	}
	p.Rex = rexWindow(s, launch)
	if s.Session == "resume" && !hc.Continues {
		p.Rex.Note = noContinueYet(hc.Launch, "it has no conversation")
	}
	return p, nil
}

func vmWarning(iso string, c Credential) string {
	if iso != IsolationVM {
		return ""
	}
	return vmPathsWarning(c)
}

// rexWindow is the Rex part of a sandboxed agent's plan, for a launch.
func rexWindow(s *Spec, launch []string) RexPlan {
	session, window := s.RexSession(), s.RexWindow()
	return RexPlan{
		Session:    session,
		Window:     window,
		NewSession: Cmd{Argv: append([]string{"rex", "new", session, "--window", window, "--json", "--"}, launch...)},
		NewWindow:  Cmd{Argv: append([]string{"rex", "window", "new", "-s", session, window, "--json", "--"}, launch...)},
	}
}

func sandboxName(iso string) string {
	switch iso {
	case IsolationContainer:
		return "a dev container"
	case IsolationGVisor:
		return "a gVisor sandbox"
	}
	return "a VM"
}
