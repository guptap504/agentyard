package cli

import (
	"cmp"
	"context"
	"errors"
	"os"
	"runtime"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/clientapi"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// runClient is `agentyard client --stdio [--home DIR]`: how an app that
// isn't agentyard's own (on a phone, in a browser) shows and drives this
// computer's agents, over ssh. It speaks internal/clientapi, does what the
// desktop app does, as the user, and ends with its stdin.
func runClient(ctx context.Context, args []string, env Env) error {
	fs := newFlagSet("client", "client --stdio [--home DIR]", env)
	stdio := fs.Bool("stdio", false, "speak the client protocol on stdin and stdout")
	home := fs.String("home", "", "the agentyard home (default $AGENTYARD_HOME, else ~/.agentyard)")
	pos, err := parseFlags(fs, args)
	if err != nil {
		return err
	}
	if !*stdio || len(pos) > 0 {
		return usagef("usage: agentyard client --stdio [--home DIR]\n\nApps run it over ssh to show and drive this computer's agents; you don't run it yourself.\nThe protocol: https://github.com/guptap504/agentyard/blob/main/docs/client-protocol.md")
	}
	if *home != "" {
		getenv := env.Getenv
		env.Getenv = func(k string) string {
			if k == "AGENTYARD_HOME" {
				return *home
			}
			return getenv(k)
		}
		os.Setenv("AGENTYARD_HOME", *home) // the daemon it starts reads it
	}
	in, out := env.Stdin, env.Stdout
	if in == nil {
		in = os.Stdin
	}
	g := NewGUI(env, "")
	defer g.Close()
	c := &clientBackend{g: g, b: g.b}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	crash.Go(func() { c.ensure(ctx) })
	return clientapi.Serve(ctx, in, out, c)
}

// clientBackend is the app's backend, in the client protocol's words.
type clientBackend struct {
	g *GUI
	b *uiBackend

	mu       sync.Mutex
	startErr error           // why the daemon couldn't be started
	last     clientapi.State // the last whose agents could be read
}

// ensure starts the daemon if none runs, unless the user stopped it.
func (c *clientBackend) ensure(ctx context.Context) {
	dir := c.b.env.dir()
	if daemon.WasStopped(dir) {
		return
	}
	err := config.SpaceOpen(dir)
	if err == nil {
		_, err = c.g.EnsureDaemon(ctx)
	}
	c.mu.Lock()
	c.startErr = err
	c.mu.Unlock()
}

func (c *clientBackend) Hello() clientapi.Hello {
	name, _ := os.Hostname()
	id, _ := config.ID(c.b.env.dir())
	return clientapi.Hello{Agentyard: Version, Computer: name, Platform: runtime.GOOS + "/" + runtime.GOARCH, ID: id}
}

// State is what there is now. A mesh.yaml with a typo, or a daemon that
// doesn't answer, says nothing of the agents: they stay as they were, with
// why in Problem, rather than vanish from every app.
func (c *clientBackend) State(ctx context.Context) clientapi.State {
	s, err := c.read(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.last = s
		return s
	}
	if len(s.Agents) == 0 && len(c.last.Agents) > 0 {
		kept := c.last
		kept.Running, kept.Problem = s.Running, s.Problem
		return kept
	}
	return s
}

func (c *clientBackend) read(ctx context.Context) (clientapi.State, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	s := c.b.Snapshot(ctx)
	out := clientapi.State{Agents: []clientapi.Agent{}, Tasks: []clientapi.Task{}, Machines: []clientapi.Machine{}, Running: s.Daemon != nil, Paused: s.Paused != nil && s.Paused.All}
	c.mu.Lock()
	err := c.startErr
	c.mu.Unlock()
	switch {
	case s.Err != nil:
		out.Problem = s.Err.Error()
	case s.Daemon == nil && err != nil:
		out.Problem = err.Error()
	case s.Daemon != nil && s.Daemon.MeshError != "":
		out.Problem = s.Daemon.MeshError
	}
	for _, k := range s.Cards {
		a := clientapi.Agent{Address: k.Address, Name: k.Name, Machine: str(k.Host), Kind: string(k.Kind), Path: str(k.Path), Description: str(k.Description),
			Harness: k.Harness, Model: str(k.Model), State: string(k.State), Reason: str(k.StateReason), Error: k.StartError,
			Running: ui.Running(k), NeedsYou: ui.NeedsYou(k), Changed: k.Stale != nil && *k.Stale, Changes: k.Changes, Task: str(k.Task), Peers: s.Peers[k.Address],
			Awaits: k.Awaits, Instances: k.Instances, Working: k.InstancesWorking, InstanceOf: k.InstanceOf}
		if k.Parent != "" { // the address's part, as every name
			if at, err := config.ParseAddress(k.Address); err == nil {
				a.Name, a.Parent = at.There(), k.Parent
			}
		}
		if k.Inbox != nil {
			a.Queued = k.Inbox.Total()
		}
		if k.Silent != nil {
			a.Silent = &clientapi.Silent{Since: k.Silent.Since, Tool: k.Silent.Tool}
		}
		for _, r := range k.Reserved {
			a.Reserved = append(a.Reserved, clientapi.Reserved{Path: r.Path, Why: r.Why, Since: r.Since})
		}
		out.Agents = append(out.Agents, a)
	}
	for _, t := range s.Tasks {
		out.Tasks = append(out.Tasks, clientTask(t))
	}
	for _, l := range s.Links {
		m := clientapi.Machine{Name: l.Host, Up: l.Up}
		if !l.Up {
			m.Error = l.LastError
		}
		out.Machines = append(out.Machines, m)
	}
	return out, s.Err
}

func str(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func clientTask(t wire.Task) clientapi.Task {
	out := clientapi.Task{ID: t.TaskID, Status: t.Status, From: t.From, To: t.To, Message: t.Message, Reply: t.Summary, Error: t.Error,
		Held: t.Held, Queued: t.Queued, ShowFirst: t.RepoAsks, Check: t.Check, CheckNote: t.CheckNote, Created: t.Created, Updated: t.Updated}
	if a := t.Artifacts; a != nil {
		out.Commit, out.Branch, out.Files, out.Tests, out.Deviations, out.Breaking = a.Commit, a.Branch, a.Files, a.Tests, a.Deviations, a.Breaking
	}
	return out
}

func (c *clientBackend) Events(ctx context.Context) (<-chan clientapi.Event, error) {
	in, err := c.b.Events(ctx)
	if err != nil {
		return nil, err
	}
	out := make(chan clientapi.Event)
	crash.Go(func() {
		defer close(out)
		for e := range in {
			o := clientapi.Event{Time: e.Time.UTC(), Agent: e.Agent, Step: e.Step, Status: string(e.Status), Message: e.Msg}
			if e.Bytes != nil {
				o.Done, o.Total = e.Bytes.Done, e.Bytes.Total
			}
			select {
			case out <- o:
			case <-ctx.Done():
				return
			}
		}
	})
	return out, nil
}

func (c *clientBackend) admin() orchAdmin { return orchAdmin{b: c.b, user: true} }

var errNoAgent = errors.New("name the agent")

func (c *clientBackend) Start(ctx context.Context, agent string) error {
	if agent == "" { // which would start every resident agent
		return errNoAgent
	}
	_, err := c.admin().Start(ctx, agent)
	return err
}

func (c *clientBackend) Stop(ctx context.Context, agent string) error { return c.b.Stop(ctx, agent) }
func (c *clientBackend) Restart(ctx context.Context, agent string) error {
	return c.b.Restart(ctx, agent)
}

func (c *clientBackend) Add(ctx context.Context, p clientapi.AddParams) (clientapi.Added, error) {
	a, err := c.admin().AddAgent(ctx, wire.AddAgentParams{Kind: cmp.Or(p.Kind, wire.AddProject), Path: p.Path, Host: p.Machine, Name: p.Name, Description: p.Description,
		Harness: p.Harness, Model: p.Model, Isolation: p.Isolation, Coordinates: p.Coordinates})
	return clientapi.Added{Agent: a}, err
}

func (c *clientBackend) Remove(ctx context.Context, p clientapi.RemoveParams) error {
	return c.b.Remove(ctx, p.Agent, p.Purge)
}

func (c *clientBackend) Folders(ctx context.Context, p clientapi.FoldersParams) (clientapi.Folders, error) {
	d, err := c.b.Dirs(ctx, p.Machine, p.Path)
	out := clientapi.Folders{Path: d.Path, Parent: d.Parent, Git: d.Git, Folders: []clientapi.Folder{}}
	for _, f := range d.Dirs {
		out.Folders = append(out.Folders, clientapi.Folder{Name: f.Name, Git: f.Git})
	}
	return out, err
}

func (c *clientBackend) Options(ctx context.Context, p clientapi.OptionsParams) (clientapi.Options, error) {
	m, err := c.b.Machine(ctx, p.Machine)
	out := clientapi.Options{Harnesses: []clientapi.Choice{}, Isolations: []clientapi.Choice{}}
	for _, h := range m.Harnesses {
		out.Harnesses = append(out.Harnesses, clientapi.Choice{ID: h.ID, Label: h.Label, Detail: h.Detail, Default: h.ID == m.DefaultHarness, Available: h.Available, Why: h.Why})
	}
	for _, s := range m.Sandboxes {
		out.Isolations = append(out.Isolations, clientapi.Choice{ID: s.ID, Label: s.Label, Detail: s.Detail, Default: s.ID == m.Default, Available: s.Available, Why: s.Why})
	}
	return out, err
}

func (c *clientBackend) SendTask(ctx context.Context, p clientapi.SendParams) (clientapi.Task, error) {
	t, err := c.b.Send(ctx, p.To, p.Message)
	return clientTask(t), err
}

func (c *clientBackend) Task(ctx context.Context, id string) (clientapi.Task, error) {
	t, err := c.b.Task(ctx, id)
	return clientTask(t), err
}

func (c *clientBackend) Accept(ctx context.Context, id string) error { return c.b.Accept(ctx, id) }
func (c *clientBackend) Defer(ctx context.Context, id string) error  { return c.b.Defer(ctx, id) }
func (c *clientBackend) SendNow(ctx context.Context, id string) (clientapi.Sent, error) {
	note, err := c.b.SendNow(ctx, id)
	return clientapi.Sent{Note: note}, err
}
func (c *clientBackend) Approve(ctx context.Context, id string) error { return c.b.Approve(ctx, id) }
func (c *clientBackend) Deny(ctx context.Context, id string) error    { return c.b.Deny(ctx, id) }

// running is where a running agent's terminals are. It starts nothing.
func (c *clientBackend) running(ctx context.Context, agent string) (Target, error) {
	t, err := c.g.OpenRunning(ctx, agent)
	if errors.Is(err, ErrNotRunning) || errors.Is(err, registry.ErrNoDaemon) {
		err = &clientapi.Failure{Kind: clientapi.KindNotRunning, Message: agent + " isn't running: start it first"}
	}
	return t, err
}

func (c *clientBackend) Tabs(ctx context.Context, agent string) (clientapi.Tabs, error) {
	t, err := c.running(ctx, agent)
	if err != nil {
		return clientapi.Tabs{}, err
	}
	var subs []string
	for _, k := range c.b.Snapshot(ctx).Cards {
		if k.Parent == agent {
			subs = append(subs, k.Address)
		}
	}
	out := clientapi.Tabs{Tabs: []clientapi.Tab{}}
	for _, w := range ui.OwnWindows(t.Windows, t.Agent, agent, subs) {
		out.Tabs = append(out.Tabs, clientapi.Tab{ID: w.ID, Label: w.Label, Agent: w.ID == t.Agent})
	}
	return out, nil
}

func (c *clientBackend) OpenTab(ctx context.Context, p clientapi.OpenTabParams) (clientapi.Tab, error) {
	if p.Agent == "" {
		return clientapi.Tab{}, errNoAgent
	}
	t, err := c.admin().OpenTab(ctx, wire.TabParams{Agent: p.Agent, Command: p.Command, Label: p.Label})
	return clientapi.Tab{ID: t.ID, Label: t.Label, Agent: t.Agent}, err
}

func (c *clientBackend) CloseTab(ctx context.Context, p clientapi.TabParams) error {
	t, err := c.running(ctx, p.Agent)
	if err != nil {
		return err
	}
	return c.g.CloseWindow(ctx, t, p.Tab)
}

func (c *clientBackend) Find(ctx context.Context, agent, tab string) (clientapi.Terminal, error) {
	t, err := c.running(ctx, agent)
	if err != nil {
		return nil, err
	}
	if tab == "" {
		tab = t.Agent
	}
	for _, w := range t.Windows {
		if w.ID == tab {
			return &clientTerminal{b: c.b, agent: agent, at: t, tab: tab}, nil
		}
	}
	return nil, &clientapi.Failure{Kind: clientapi.KindNoTerminal, Message: agent + " has no such tab: it was closed"}
}

type clientTerminal struct {
	b          *uiBackend
	agent, tab string
	at         Target
}

func (t *clientTerminal) Tab() string { return t.tab }

func (t *clientTerminal) Run(ctx context.Context, s clientapi.Screen) (string, bool) {
	o := rexattach.Options{Addr: t.at.Addr, SessionID: t.at.SessionID, Session: t.at.Session, Window: t.tab, NoDetach: true, ReadOnly: s.ReadOnly,
		History: s.History, Version: Version, In: s.In, Out: s.Out, Size: s.Size, Resized: s.Resized, Own: s.Focus, Resize: s.Grid, Replace: true, Keep: true}
	if t.tab == t.at.Agent && !s.ReadOnly {
		// The daemon is told that somebody types there, as by the app.
		keys := rexattach.NewTyping(func(ended bool) {
			ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			_ = t.b.Keys(ctx, t.agent, ended)
		}, 0)
		defer keys.Close()
		o.Typed = keys.Keys
	}
	r, err := rexattach.Attach(ctx, o)
	if err != nil {
		return err.Error(), false
	}
	return r.Reason, r.Closed
}
