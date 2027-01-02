// Package coretest is a daemon for tests: a mesh in memory with realistic
// agents, tasks, files and machines, that behaves as the real one does as far
// as the app sees it. It's a core.Core's Backend and Sessions both.
package coretest

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/backup"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/detect"
	scripts "github.com/guptap504/agentyard/internal/harness/plugins"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/projectfs"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/report"
	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/schedule"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sshagent"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// Fake is the daemon. Change what it holds in Update; the app sees it at its
// next read, or at once after Core.Wake.
type Fake struct {
	mu sync.Mutex
	*Mesh
	calls    []string
	searches []Search
	subs     map[chan progress.Event]bool
	fail     map[string]error
	delay    map[string]chan struct{}
	shells   int
	SentNote string // what SendNow says of a message
	browse   func(context.Context, wire.BrowseCall) wire.BrowseAnswer
	gone     bool // Down: no daemon
	died     bool // Kill: no daemon either

	// Gate, unless nil, is asked before each call is answered, and may wait
	// or fail it. Set it before the app starts.
	Gate func(ctx context.Context, method string) error
}

// Mesh is what the fake holds.
type Mesh struct {
	Snap       ui.Snapshot
	Windows    map[string][]ui.Window
	Tabs       map[string]wire.TabState
	Files      map[string]map[string]string // agent → path → text
	Git        map[string]control.GitStatus
	Places     map[string][]vcs.Place     // what there is to look at, by agent
	Looks      map[string]map[string]Look // and what's there, by agent and look
	GitDid     []control.GitDoParams      // the writes asked for
	Canvas     map[string]control.CanvasScene
	Results    []results.Result
	Schedules  []schedule.Schedule
	Connectors []connectors.Info // of these, only what the script doesn't say
	// ConnectorTexts are the scripts here, and Plugins those of the plugins
	// repository, by name; PluginsError is why that couldn't be looked at.
	// Taken is what each that's from there was when it was added.
	// Tried is how a tool did.
	ConnectorTexts map[string]string
	Taken          map[string]string
	Plugins        map[string]string
	PluginsError   string
	PluginFrom     map[string]string // the repository of those that aren't from agentyard's own
	PluginRepos    pluginindex.Repos // where else they're from, and AgentRepos the coding agents
	AgentRepos     pluginindex.Repos
	ReposFixed     string          // where both come from, as the environment says, "" it says nothing
	PluginsNewer   map[string]bool // those that need a newer agentyard
	PluginFolders  map[string]string
	ServerTools    []connectors.Tool // what each MCP server has, once it's signed in to
	Tried          *connectors.Tried
	// CodingAgents are those the user has, AgentShelf all there are and
	// AgentFiles the files of the scripts of both, by name. AgentShelfError is
	// why there may be more.
	CodingAgents    []versions.Listed
	AgentShelf      []versions.Shared
	AgentShelfError string
	AgentFiles      map[string]map[string][]byte
	// On are the other machines' own: nothing of it is shared. One that isn't
	// in it has this one's coding agents, and nothing else. Older are those
	// whose agentyard can't be asked for any of it.
	On           map[string]Own
	Older        map[string]bool
	ResultFiles  map[string][]byte // by "id/version/file"
	NoResults    map[string]string // why a machine's can't be read
	NoSchedules  map[string]string // the same
	Settings     map[string]ui.Settings
	Subs         map[string]config.SubagentFields // each subagent's own settings
	NoShellStart bool                             // the daemon is from before start commands
	Machines     map[string]ui.Machine            // "" is this one
	Hosts        []ui.Host
	HostRemovals map[string]ui.HostRemoval // what removing a machine would delete
	Targets      []ui.SSHTarget
	DaemonLog    string // agentyardd.log, for a report
	Lines        []ui.LogLine
	Mac          *macperm.Status
	SSH          sshagent.Status
	SetupNeeded  bool
	Models       []ui.Choice
	NewVersions  map[string][]versions.Status // what looking for newer harnesses on a machine finds
	Folders      map[string]ui.Dirs           // by path
	HostSteps    []progress.Event             // what AddHost reports, before it waits where Hold says
	// Browser is the version of the browser that's installed ("": none), and
	// BrowserSteps what InstallBrowser says, before it waits where Hold says.
	Browser      string
	AdBlocker    string // the ad blocker's version, likewise
	BrowserSteps []string
	// Recheck, unless nil, is what setting this machine up again changes,
	// and says.
	Recheck func(m *Mesh) string
	// Asks is what each agent's repo spec asks for now. PlanAsks is what a
	// folder's does, by its path.
	Asks     map[string][]spec.RepoChange
	PlanAsks map[string][]spec.RepoChange
	// Already are the projects of folders on other machines, not listed here.
	Already map[string]string
	// PlanRepoErr is why a folder being added has a repo spec that can't be
	// used.
	PlanRepoErr string
	Refused     map[string]bool
	// Untold, unless nil, has Add as a daemon that hasn't said yet that the
	// new agent is stopped: its state is unknown until it's opened. They're
	// in it.
	Untold map[string]bool
	// Needs is what an agent's login lacks, by its address, or a harness's
	// own on a machine, by "harness" or "harness@host". SignIns are those
	// under way, by the latter; a test says how they go.
	Needs   map[string]*signin.Need
	SignIns map[string]*control.SignInRun
	// Removals is what removing each agent takes with it.
	Removals map[string]ui.Removal
	// OwnShells are the machines' own, by host ("": this one).
	OwnShells map[string][]control.MachineShell
	Seen      string // where logins are, as last written (SignInSeen)
	// Dir is a user's home folder on the disk whose .agentyard the settings
	// that are backed up and imported are in; "": they can't be.
	Dir string
}

var (
	_ ui.Backend = (*Fake)(nil)
)

// New is a daemon with Sample's mesh.
func New() *Fake { return Of(Sample()) }

// Of is a daemon with that mesh.
func Of(m *Mesh) *Fake {
	return &Fake{Mesh: m, subs: map[chan progress.Event]bool{}, fail: map[string]error{}, delay: map[string]chan struct{}{}}
}

// Update changes what the daemon holds.
func (f *Fake) Update(fn func(m *Mesh)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f.Mesh)
}

// SetState changes an agent's state.
func (f *Fake) SetState(agent string, s state.State, reason string) {
	f.Update(func(m *Mesh) {
		for i := range m.Snap.Cards {
			c := &m.Snap.Cards[i]
			if c.Address == agent {
				c.State, c.StateReason = s, nil
				if reason != "" {
					c.StateReason = &reason
				}
			}
		}
	})
}

// Gone says whether a daemon runs, as after agentyard down.
func (f *Fake) Gone(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.gone = on
}

// Fail has a method ("Start", "FileWrite"…) answer err from now on (nil: as
// usual).
func (f *Fake) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[method] = err
}

// Panic is an error for Fail that has the method panic, once.
type Panic string

func (p Panic) Error() string { return string(p) }

// Hold has a method wait, as a slow machine does, until release.
func (f *Fake) Hold(method string) (release func()) {
	ch := make(chan struct{})
	f.mu.Lock()
	f.delay[method] = ch
	f.mu.Unlock()
	return sync.OnceFunc(func() {
		f.mu.Lock()
		delete(f.delay, method)
		f.mu.Unlock()
		close(ch)
	})
}

// Calls are the calls that change something, as "Start web", in order.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// Called is whether Calls has call.
func (f *Fake) Called(call string) bool { return slices.Contains(f.Calls(), call) }

// Send pushes a progress event to whoever listens.
func (f *Fake) Push(e progress.Event) {
	if e.Time.IsZero() {
		e.Time = time.Now()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs {
		ch <- e
	}
}

// Listeners are how many listen to Push.
func (f *Fake) Listeners() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs)
}

// begin waits where Hold says, and gives Fail's error.
func (f *Fake) begin(ctx context.Context, method string) error {
	f.mu.Lock()
	ch, err := f.delay[method], f.fail[method]
	if p, ok := err.(Panic); ok {
		delete(f.fail, method)
		defer panic(string(p))
	}
	f.mu.Unlock()
	if ch != nil {
		select {
		case <-ch:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if f.Gate != nil {
		if err := f.Gate(ctx, method); err != nil {
			return err
		}
	}
	return err
}

// do is a call that changes something.
func (f *Fake) do(ctx context.Context, method, what string, fn func(m *Mesh) error) error {
	f.mu.Lock()
	f.calls = append(f.calls, strings.TrimSpace(method+" "+what))
	f.mu.Unlock()
	if err := f.begin(ctx, method); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch method {
	case "Start", "Restart", "Open", "Shell": // as the real one: these start a daemon
		f.gone, f.died = false, false
	}
	if fn == nil {
		return nil
	}
	return fn(f.Mesh)
}

// DownOutside is agentyard down in a terminal: the app isn't told.
func (f *Fake) DownOutside() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.Mesh.Snap.Cards {
		if c.Host == nil {
			_ = f.Mesh.set(c.Address, state.Stopped)
		}
	}
	f.gone = true
}

func (f *Fake) Snapshot(ctx context.Context) ui.Snapshot {
	err := f.begin(ctx, "Snapshot")
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.Snap
	s.At, s.Err = time.Now(), err
	// Its own copy, as a real one is: Update changes the mesh while core reads.
	s.Cards, s.Tasks, s.Links = slices.Clone(s.Cards), slices.Clone(s.Tasks), slices.Clone(s.Links)
	s.Live, s.Peers, s.Versions = maps.Clone(s.Live), maps.Clone(s.Peers), slices.Clone(s.Versions)
	if s.Daemon != nil {
		d := *s.Daemon
		s.Daemon = &d
	}
	for i, c := range s.Cards {
		for _, x := range spec.Asks(f.Asks[c.Address]) {
			s.Cards[i].Held = append(s.Cards[i].Held, x.Short())
		}
	}
	for i := range s.Tasks { // the daemon's list has only the start of each; Task has all of it
		if m := []rune(strings.Join(strings.Fields(s.Tasks[i].Message), " ")); len(m) > 80 {
			s.Tasks[i].Message = string(m[:79]) + "…"
		} else {
			s.Tasks[i].Message = string(m)
		}
	}
	if f.gone || f.died {
		s.Daemon = nil
	}
	return s
}

func (f *Fake) Events(ctx context.Context) (<-chan progress.Event, error) {
	if err := f.begin(ctx, "Events"); err != nil {
		return nil, err
	}
	ch := make(chan progress.Event, 1000)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.subs[ch] = true
	context.AfterFunc(ctx, func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.subs, ch)
		close(ch)
	})
	return ch, nil
}

// Report is Facts, with the mesh's agents; "Report" can be held.
func (f *Fake) Report(ctx context.Context, from string) *report.Facts {
	_ = f.begin(ctx, "Report")
	s := f.Snapshot(ctx)
	k := report.Known{Home: "/Users/jane.doe", User: []string{"jane.doe"}}
	x := &report.Facts{Env: report.Env{Version: "1.0.0", Commit: "0123456789abcdef0123456789abcdef01234567", From: from, OS: "darwin", Arch: "arm64", System: "macOS 27.2", Go: "go1.27.5", Daemon: "running", Agents: len(s.Cards)},
		Log: report.ParseLog([]byte(f.DaemonLog)), Now: s.At}
	for _, c := range s.Cards {
		k.Agents = append(k.Agents, c.Address)
		x.Agents = append(x.Agents, report.Agent{Address: c.Address, Kind: string(c.Kind), Harness: c.Harness, Remote: c.Host != nil, State: string(c.State), StartError: c.StartError})
	}
	x.Scrub = report.NewScrubber(k)
	return x
}

func (f *Fake) Log(ctx context.Context, after int64, limit int) ([]ui.LogLine, error) {
	if err := f.begin(ctx, "Log"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.DeleteFunc(slices.Clone(f.Lines), func(l ui.LogLine) bool { return l.ID <= after })
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

func (m *Mesh) card(agent string) *registry.Card {
	for i := range m.Snap.Cards {
		if m.Snap.Cards[i].Address == agent {
			return &m.Snap.Cards[i]
		}
	}
	return nil
}

func (m *Mesh) set(agent string, s state.State) error {
	c := m.card(agent)
	if c == nil {
		return fmt.Errorf("no agent %q", agent)
	}
	c.State, c.StateReason, c.StartError = s, nil, ""
	return nil
}

func (f *Fake) Start(ctx context.Context, agents []string) (map[string]string, error) {
	out := map[string]string{}
	err := f.do(ctx, "Start", strings.Join(agents, " "), func(m *Mesh) error {
		if len(agents) == 0 {
			for _, c := range m.Snap.Cards {
				if c.Lifecycle == "resident" && c.Host == nil && c.State == state.Stopped {
					agents = append(agents, c.Address)
				}
			}
		}
		for _, a := range agents {
			if err := m.set(a, state.Idle); err != nil {
				return err
			}
			out[a] = "started"
		}
		return nil
	})
	return out, err
}

func (f *Fake) Stop(ctx context.Context, agent string) error {
	return f.do(ctx, "Stop", agent, func(m *Mesh) error {
		first, only := config.IsOnlyFirst(agent)
		if !only { // all its instances: those that don't run aren't listed
			m.Snap.Cards = slices.DeleteFunc(slices.Clone(m.Snap.Cards), func(c registry.Card) bool { return c.InstanceOf != "" && (c.InstanceOf == agent || c.Address == agent) })
			if config.FirstOf(agent) != agent {
				return nil
			}
		}
		return m.set(first, state.Stopped)
	})
}

// RepoSpec answers as the daemon does. It isn't one of Calls: every start
// asks.
func (f *Fake) RepoSpec(ctx context.Context, agent string, restart bool) (spec.RepoReview, error) {
	if err := f.begin(ctx, "RepoSpec"); err != nil {
		return spec.RepoReview{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.review(agent), nil
}

func (m *Mesh) review(agent string) spec.RepoReview {
	r := spec.RepoReview{Agent: agent, Changes: m.Asks[agent], File: "~/code/" + agent + "/.agentyard.yaml"}
	r.TooMuch, r.Refused = spec.TooMuch(r.Changes), m.Refused[agent] && len(r.Asks()) > 0
	if c := m.card(agent); c != nil {
		r.Running = c.State != state.Stopped && c.State != state.Error
	}
	return r
}

func (f *Fake) RepoAnswer(ctx context.Context, agent string, allow bool, shown []string) (spec.RepoReview, error) {
	var r spec.RepoReview
	err := f.do(ctx, "RepoAnswer", fmt.Sprint(agent, " ", allow), func(m *Mesh) error {
		if m.card(agent) == nil {
			return fmt.Errorf("no agent %q", agent)
		}
		r = m.review(agent)
		for _, id := range spec.AskIDs(r.Changes) {
			if !slices.Contains(shown, id) {
				r.Changed = true
				return nil
			}
		}
		if allow {
			delete(m.Asks, agent)
		} else {
			if m.Refused == nil {
				m.Refused = map[string]bool{}
			}
			m.Refused[agent] = true
		}
		return nil
	})
	return r, err
}

// MachineShells has the calls "MachineShells open devbox" and "MachineShells
// close devbox w"; a look isn't one of Calls.
func (f *Fake) MachineShells(ctx context.Context, p control.MachineShellsParams) (control.MachineShells, error) {
	r := control.MachineShells{RexServer: "unix:///rex.sock", Session: "shells"}
	do := func(m *Mesh) error {
		all := slices.Clone(m.OwnShells[p.Host])
		switch p.Action {
		case control.ShellsOpen:
			f.shells++
			r.Opened = fmt.Sprintf("ms-%d", f.shells)
			label := "shell"
			for i := 2; slices.ContainsFunc(all, func(x control.MachineShell) bool { return x.Label == label }); i++ {
				label = fmt.Sprintf("shell %d", i)
			}
			all = append(all, control.MachineShell{Window: r.Opened, Label: label})
		case control.ShellsClose:
			all = slices.DeleteFunc(all, func(x control.MachineShell) bool { return x.Window == p.Window })
		}
		if m.OwnShells == nil {
			m.OwnShells = map[string][]control.MachineShell{}
		}
		m.OwnShells[p.Host] = all
		if r.Shells = slices.Clone(all); len(all) > 0 {
			r.SessionID = "s-shells-" + p.Host
		}
		return nil
	}
	if p.Action != control.ShellsList {
		err := f.do(ctx, "MachineShells", strings.Join(strings.Fields(p.Action+" "+p.Host+" "+p.Window), " "), do)
		return r, err
	}
	if err := f.begin(ctx, "MachineShells"); err != nil {
		return r, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return r, do(f.Mesh)
}

func (f *Fake) ShellsTarget(ctx context.Context, r control.MachineShells) (cli.Target, error) {
	return cli.ShellsWay(r), f.begin(ctx, "ShellsTarget")
}

func (f *Fake) SignIn(ctx context.Context, p control.SignInParams) (control.SignInResult, error) {
	var r control.SignInResult
	key := p.Harness
	if p.Host != "" {
		key += "@" + p.Host
	}
	switch p.Action {
	case control.SignInStart, control.SignInEnd:
		err := f.do(ctx, "SignIn", strings.TrimSpace(p.Action+" "+key+" "+p.Pick), func(m *Mesh) error {
			if p.Action == control.SignInEnd {
				delete(m.SignIns, key)
				return nil
			}
			if m.SignIns == nil {
				m.SignIns = map[string]*control.SignInRun{}
			}
			if m.SignIns[key] == nil {
				m.SignIns[key] = &control.SignInRun{Harness: p.Harness, Label: p.Harness, Host: p.Host, SessionID: "s-" + key, Window: "w-" + key, Then: "Finish in the browser it opens."}
			}
			c := *m.SignIns[key]
			r.Run = &c
			return nil
		})
		return r, err
	}
	if err := f.begin(ctx, "SignIn"); err != nil { // not one of Calls: every start looks
		return r, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	switch m := f.Mesh; p.Action {
	case control.SignInLook:
		if p.Agent != "" {
			key = p.Agent
		}
		if n := m.Needs[key]; n != nil {
			c := *n
			r.Need = &c
		} else if p.Again {
			r.Need = &signin.Need{Harness: p.Harness, Label: p.Harness, State: signin.Refused, OS: "darwin", Host: p.Host, Command: p.Harness + " login"}
		}
	case control.SignInSeen:
		r.Seen = m.Seen
	case control.SignInStatus:
		run := m.SignIns[key]
		if run == nil {
			return r, errors.New("that sign-in isn't running any more")
		}
		c := *run
		r.Run = &c
	}
	return r, nil
}

func (f *Fake) OwnLogin(agent, harness string) error {
	return f.do(context.Background(), "OwnLogin", agent+" "+harness, func(m *Mesh) error {
		c := m.card(agent)
		if c == nil {
			return fmt.Errorf("no agent %q", agent)
		}
		c.OwnLogin = false
		delete(m.Needs, agent)
		return nil
	})
}

func (f *Fake) MoveFolder(agent, dir string) error {
	return f.do(context.Background(), "MoveFolder", agent+" "+dir, func(m *Mesh) error {
		c := m.card(agent)
		if c == nil {
			return fmt.Errorf("no agent %q", agent)
		}
		c.Path, c.State, c.StateReason, c.StartError = &dir, state.Stopped, nil, ""
		return nil
	})
}

func (f *Fake) SignInTarget(ctx context.Context, r control.SignInRun) (cli.Target, error) {
	return cli.Target{Addr: "fake", SessionID: r.SessionID, Agent: r.Window}, f.begin(ctx, "SignInTarget")
}

func (f *Fake) Restart(ctx context.Context, agent string) error {
	return f.do(ctx, "Restart", agent, func(m *Mesh) error { return m.set(agent, state.Idle) })
}

func (f *Fake) Down(ctx context.Context, say func(string)) error {
	return f.do(ctx, "Down", "", func(m *Mesh) error {
		for _, c := range m.Snap.Cards {
			if c.Host == nil && c.State != state.Stopped {
				say("stopped " + c.Address)
				_ = m.set(c.Address, state.Stopped)
			}
		}
		say("stopped the daemon")
		f.gone = true
		return nil
	})
}

func (f *Fake) Purge(ctx context.Context, say func(string)) error {
	return f.do(ctx, "Purge", "", func(*Mesh) error {
		say("removed the home")
		f.gone = true
		return nil
	})
}

func (f *Fake) RestartDaemon(ctx context.Context) (string, error) {
	err := f.do(ctx, "RestartDaemon", "", func(m *Mesh) error {
		m.Snap.DaemonOlder, f.gone = false, false
		return nil
	})
	return "restarted the daemon; agents kept running", err
}

func (f *Fake) Backup(app json.RawMessage) (b *backup.Backup, err error) {
	return b, f.do(context.Background(), "Backup", "", func(m *Mesh) error {
		if m.Dir == "" {
			return errors.New("mesh.yaml can't be read")
		}
		b, err = backup.Make(backup.Source{Home: filepath.Join(m.Dir, ".agentyard"), UserHome: m.Dir, Version: "1.0.0", Computer: "old-mac", App: app}, time.Now())
		return err
	})
}

func (f *Fake) ImportPlan(ctx context.Context, b *backup.Backup) (p backup.Plan, err error) {
	return p, f.do(ctx, "ImportPlan", "", func(m *Mesh) error {
		p, err = b.Plan(filepath.Join(m.Dir, ".agentyard"), m.Dir)
		for _, c := range m.Snap.Cards {
			if c.Host == nil && ui.Running(c) {
				p.Running = append(p.Running, c.Address)
			}
		}
		return err
	})
}

func (f *Fake) Import(ctx context.Context, b *backup.Backup, takeID bool, app json.RawMessage) (d backup.Done, err error) {
	return d, f.do(ctx, "Import", fmt.Sprint(takeID), func(m *Mesh) error {
		d, err = b.Import(filepath.Join(m.Dir, ".agentyard"), m.Dir, takeID, app, time.Now())
		return err
	})
}

func (f *Fake) Recheck(ctx context.Context) (string, error) {
	rep := progress.From(ctx)
	rep.Start("smolvm", "checking smolvm", nil)
	said := "Nothing changed."
	err := f.do(ctx, "Recheck", "", func(m *Mesh) error {
		if m.Recheck != nil {
			said = m.Recheck(m)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	rep.OK("smolvm", "smolvm is ready", nil)
	return said, nil
}

func (f *Fake) Look(context.Context, string, string, int) (ui.Look, error) {
	return ui.Look{}, errors.New("the app has no preview")
}

// ---- the project

func (f *Fake) CanvasLoad(ctx context.Context, agent string) (control.CanvasScene, error) {
	if err := f.begin(ctx, "CanvasLoad"); err != nil {
		return control.CanvasScene{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if sc, ok := f.Canvas[agent]; ok {
		return sc, nil
	}
	return control.CanvasScene{Agent: agent, Scene: json.RawMessage(`{"type":"excalidraw","version":2,"elements":[],"files":{}}`)}, nil
}

func (f *Fake) CanvasSave(ctx context.Context, agent, elements, files string) (control.CanvasScene, error) {
	var sc control.CanvasScene
	err := f.do(ctx, "CanvasSave", agent, func(m *Mesh) error {
		if files == "" {
			files = "{}"
		}
		sc = control.CanvasScene{Agent: agent, Version: m.Canvas[agent].Version + 1,
			Scene: json.RawMessage(`{"type":"excalidraw","version":2,"elements":` + elements + `,"files":` + files + `}`)}
		m.Canvas[agent] = sc
		return nil
	})
	return sc, err
}

func (f *Fake) Schedules(ctx context.Context, p control.SchedulesParams) (a control.SchedulesAnswer, err error) {
	if p.Action == control.SchedulesList {
		if err := f.begin(ctx, "Schedules"); err != nil {
			return a, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		a.Schedules, a.Missing = slices.Clone(f.Mesh.Schedules), maps.Clone(f.NoSchedules)
		schedule.Sort(a.Schedules)
		return a, nil
	}
	what := p.ID
	if p.Schedule != nil {
		what = strings.TrimSpace(fmt.Sprint(p.ID, " ", p.Schedule.Agent, " ", p.Schedule.When, ": ", p.Schedule.Message))
	}
	return a, f.do(ctx, "Schedule "+p.Action, what, func(m *Mesh) error {
		m.Schedules = slices.Clone(m.Schedules)
		i := slices.IndexFunc(m.Schedules, func(x schedule.Schedule) bool { return x.ID == p.ID })
		if i < 0 && p.ID != "" {
			return schedule.ErrNone
		}
		switch p.Action {
		case control.SchedulesSave:
			x, err := p.Schedule.Check()
			if err != nil {
				return err
			}
			if x.Next = x.When.Next(time.Now()); i >= 0 {
				m.Schedules[i] = x
			} else {
				x.ID = fmt.Sprint("s-", 90+len(m.Schedules))
				m.Schedules = append(m.Schedules, x)
			}
			a.One = &x
		case control.SchedulesPause, control.SchedulesResume:
			m.Schedules[i].Paused, m.Schedules[i].Why = p.Action == control.SchedulesPause, ""
		case control.SchedulesDelete:
			m.Schedules = slices.Delete(m.Schedules, i, i+1)
		case control.SchedulesRun:
			a.Task = "t-98"
			m.Schedules[i].Add(schedule.Run{At: time.Now(), Task: a.Task, How: schedule.Running})
		}
		return nil
	})
}

func (f *Fake) Results(ctx context.Context, p control.ResultsParams) (a control.ResultsAnswer, err error) {
	at := func(m *Mesh) int {
		return slices.IndexFunc(m.Results, func(r results.Result) bool { return r.ID == p.ID })
	}
	f.mu.Lock()
	gone := f.gone || f.died
	f.mu.Unlock()
	if gone {
		return a, errors.New("the daemon isn't running: starting an agent starts it (or agentyard up)")
	}
	switch p.Action {
	case control.ResultsList:
		if err := f.begin(ctx, "Results"); err != nil {
			return a, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return control.ResultsAnswer{Results: slices.Clone(f.Mesh.Results), Missing: maps.Clone(f.NoResults)}, nil
	case control.ResultsRead:
		if err := f.begin(ctx, "ReadResult"); err != nil {
			return a, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		b, ok := f.ResultFiles[fmt.Sprintf("%s/%d/%d", p.ID, p.Version, p.File)]
		if !ok || p.Off > int64(len(b)) {
			return a, results.ErrNone
		}
		return control.ResultsAnswer{Data: b[p.Off:], Size: int64(len(b))}, nil
	case control.ResultsSee:
		return a, f.do(ctx, "SeeResult", fmt.Sprint(p.ID, " ", p.Version), func(m *Mesh) error {
			if i := at(m); i >= 0 {
				m.Results = slices.Clone(m.Results)
				m.Results[i].Seen = max(m.Results[i].Seen, p.Version)
				return nil
			}
			return results.ErrNone
		})
	case control.ResultsAsk:
		a.Task = "t-99"
		return a, f.do(ctx, "AskOfResult", fmt.Sprint(p.ID, " ", p.Version, " ", p.Text), func(*Mesh) error { return nil })
	default:
		return a, f.do(ctx, "DeleteResult", p.ID, func(m *Mesh) error {
			i := at(m)
			if i < 0 {
				return results.ErrNone
			}
			m.Results = slices.Delete(slices.Clone(m.Results), i, i+1)
			return nil
		})
	}
}

// Own is what each machine has of its own; this computer's is in Mesh itself.
type Own struct {
	Connectors     []connectors.Info
	ConnectorTexts map[string]string
	Taken          map[string]string
	PluginRepos    pluginindex.Repos
	AgentRepos     pluginindex.Repos
	CodingAgents   []versions.Listed
	AgentFiles     map[string]map[string][]byte
}

func (m *Mesh) own() Own {
	return Own{m.Connectors, m.ConnectorTexts, m.Taken, m.PluginRepos, m.AgentRepos, m.CodingAgents, m.AgentFiles}
}

func (m *Mesh) setOwn(o Own) {
	m.Connectors, m.ConnectorTexts, m.Taken, m.PluginRepos, m.AgentRepos, m.CodingAgents, m.AgentFiles = o.Connectors, o.ConnectorTexts, o.Taken, o.PluginRepos, o.AgentRepos, o.CodingAgents, o.AgentFiles
}

// at has fn see a machine's own as if it were this computer's, and change it.
func (m *Mesh) at(host string, fn func(*Mesh) error) error {
	if host == "" {
		return fn(m)
	}
	l, ok := control.LinkInfo{}, false
	for _, x := range m.Snap.Links {
		if x.Host == host {
			l, ok = x, true
		}
	}
	switch {
	case !ok || !l.Up:
		return fmt.Errorf("%s isn't linked now", host)
	case m.Older[host]:
		return fmt.Errorf("%s's agentyard is older than this one: update it on its page first", host)
	}
	here := m.own()
	o, ok := m.On[host]
	if !ok {
		o.CodingAgents = slices.Clone(m.CodingAgents)
	}
	m.setOwn(o)
	err := fn(m)
	o = m.own()
	m.setOwn(here)
	if m.On = maps.Clone(m.On); m.On == nil {
		m.On = map[string]Own{}
	}
	m.On[host] = o
	return err
}

// everywhere has every machine that this one dials, and this one, do fn; the
// error is a line for each that couldn't, as the daemon's.
func (m *Mesh) everywhere(but string, fn func(*Mesh) error) error {
	hosts := []string{""}
	for _, l := range m.Snap.Links {
		if l.Dials {
			hosts = append(hosts, l.Host)
		}
	}
	var errs []error
	for _, host := range hosts {
		if host == but {
			continue
		}
		if err := m.at(host, fn); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", cmp.Or(host, "this computer"), err))
		}
	}
	return errors.Join(errs...)
}

// on is see and do of a machine's own: looking, and changing something, which
// is recorded with the machine's name before what's changed.
func (f *Fake) on(ctx context.Context, host string) (see func(string, func(*Mesh) error) error, do func(string, string, func(*Mesh) error) error) {
	see = func(name string, fn func(*Mesh) error) error {
		if err := f.begin(ctx, name); err != nil {
			return err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.Mesh.at(host, fn)
	}
	do = func(name, what string, fn func(*Mesh) error) error {
		return f.do(ctx, name, strings.TrimSpace(host+" "+what), func(m *Mesh) error {
			if fn == nil {
				fn = func(*Mesh) error { return nil }
			}
			return m.at(host, fn)
		})
	}
	return see, do
}

// connectors are the user's, with what their scripts say now.
func (m *Mesh) connectors() []connectors.Info {
	out := slices.Clone(m.Connectors)
	for i := range out {
		x := &out[i]
		if c, err := connectors.Load(context.Background(), m.ConnectorTexts[x.Name]); err != nil {
			x.Broken = err.Error()
		} else {
			x.Connector = *c
			x.Signed = x.Signed || c.Sign.Kind == connectors.SignNone
			if c.Chat != "" && x.Talk == nil {
				x.Talk = &connectors.TalkInfo{Act: true, Tell: true, Screen: true, Topics: true}
			}
			if c.MCP != "" && x.Signed {
				x.Tools, x.Looked = m.ServerTools, time.Now()
			}
		}
	}
	slices.SortStableFunc(out, func(a, b connectors.Info) int {
		return strings.Compare(strings.ToLower(a.Called), strings.ToLower(b.Called))
	})
	return out
}

func (m *Mesh) origin(name string) (o connectors.Origin) {
	is, was, now := m.ConnectorTexts[name], m.Taken[name], m.Plugins[name]
	if was == "" || now == "" {
		return o
	}
	o.Plugin, o.Changed = true, is != now && is != was
	o.Update = is != now && !o.Changed
	return o
}

func (m *Mesh) installed() []connectors.Installed {
	var out []connectors.Installed
	for _, name := range slices.Sorted(maps.Keys(m.ConnectorTexts)) {
		x := connectors.Installed{Origin: m.origin(name)}
		if c, err := connectors.Load(context.Background(), m.ConnectorTexts[name]); err != nil {
			x.Name, x.Title, x.Broken = name, name, err.Error()
		} else {
			x.Connector = *c
		}
		for _, y := range m.Connectors {
			if y.Name == name {
				x.Used = append(x.Used, y.Called)
			}
		}
		out = append(out, x)
	}
	return out
}

func (m *Mesh) setScript(name, text string) {
	if m.ConnectorTexts = maps.Clone(m.ConnectorTexts); m.ConnectorTexts == nil {
		m.ConnectorTexts = map[string]string{}
	}
	m.ConnectorTexts[name] = text
}

// nameTaken is why the connector id can't be called that.
func (m *Mesh) nameTaken(id, called string) error {
	for _, x := range m.Connectors {
		if x.ID != id && strings.EqualFold(x.Called, called) {
			return fmt.Errorf("you have an account named %s already: give this one another name", x.Called)
		}
	}
	return nil
}

// makeConnector is named after its plugin, with a number from the second on.
func (m *Mesh) makeConnector(plugin, called string) (id string, err error) {
	if err := m.nameTaken("", called); err != nil {
		return "", err
	}
	id = plugin
	for n := 2; slices.ContainsFunc(m.Connectors, func(x connectors.Info) bool { return x.ID == id }); n++ {
		id = fmt.Sprintf("%s-%d", plugin, n)
	}
	m.Connectors = append(slices.Clone(m.Connectors), connectors.Info{ID: id, Called: called, Name: plugin})
	return id, nil
}

// Connectors is as the daemon's, but it calls no service.
func (f *Fake) Connectors(ctx context.Context, p control.ConnectorsParams) (a control.ConnectorsAnswer, err error) {
	look, do := f.on(ctx, p.Host)
	change := func(name, args string, fn func(*connectors.Info)) error {
		return do(name, args, func(m *Mesh) error {
			m.Connectors = slices.Clone(m.Connectors)
			i := slices.IndexFunc(m.Connectors, func(x connectors.Info) bool { return x.ID == p.ID })
			if i < 0 {
				return errors.New("that account isn't there any more")
			}
			fn(&m.Connectors[i])
			return nil
		})
	}
	see := func(name string, fn func(m *Mesh)) error {
		return look(name, func(m *Mesh) error { fn(m); return nil })
	}
	drop := func(m *Mesh, is func(connectors.Info) bool) {
		m.Connectors = slices.DeleteFunc(slices.Clone(m.Connectors), is)
	}
	switch p.Action {
	case control.ConnectorsList:
		return a, see("Connectors", func(m *Mesh) { a.Connectors, a.Installed = m.connectors(), m.installed() })
	case control.ConnectorsKey:
		return a, change("SetConnectorKey", strings.TrimSpace(p.ID+" "+map[bool]string{true: "and a second"}[p.Second != ""]), func(x *connectors.Info) { x.Signed = true })
	case control.ConnectorsSignIn:
		a.URL = "https://accounts.example.com/"
		return a, change("SignInConnector", p.ID+" "+p.ClientID, func(x *connectors.Info) { x.Signed, x.App, x.Error = true, true, "" })
	case control.ConnectorsSignOut:
		return a, change("SignOutConnector", p.ID, func(x *connectors.Info) { x.Signed, x.App, x.Signing, x.Error = false, false, false, "" })
	case control.ConnectorsAccess:
		return a, change("LetUse", p.ID+" "+p.Agent+" "+string(p.Access), func(x *connectors.Info) {
			if x.Access = maps.Clone(x.Access); x.Access == nil {
				x.Access = map[string]connectors.Access{}
			}
			if x.Access[p.Agent] = p.Access; p.Access == "" {
				delete(x.Access, p.Agent)
			}
		})
	case control.ConnectorsTalk:
		b, _ := json.Marshal(p.Talk)
		return a, change("SetTalk", p.ID+" "+string(b), func(x *connectors.Info) {
			now := connectors.TalkInfo{}
			if x.Talk != nil {
				now = *x.Talk
			}
			who := now.User
			now.Talk = *p.Talk
			now.Stands = now.Standby != ""
			now.User, x.Talk = who, &now
		})
	case control.ConnectorsPair: // the user opens it at once
		a.URL = "https://t.me/yard_bot?start=code"
		return a, change("PairTalk", p.ID, func(x *connectors.Info) {
			t := connectors.TalkInfo{}
			if x.Talk != nil {
				t = *x.Talk
			}
			if t.Code != "" { // the test says when the user wrote it
				a.URL, a.Code, a.How = "https://chat.example.com/", t.Code, t.How
				return
			}
			t.User, t.On, t.Bot = &connectors.TalkUser{ID: "1", Name: "Robin (@robin)", Bot: "9"}, true, "@yard_bot"
			x.Talk = &t
		})
	case control.ConnectorsUnpair:
		return a, change("UnpairTalk", p.ID, func(x *connectors.Info) {
			t := *x.Talk
			t.User, t.On = nil, false
			x.Talk = &t
		})
	case control.ConnectorsMake:
		return a, do("MakeConnector", p.Name+" "+p.Called, func(m *Mesh) (err error) {
			a.ID, err = m.makeConnector(p.Name, p.Called)
			return err
		})
	case control.ConnectorsMove:
		return a, f.do(ctx, "MoveConnector", strings.TrimSpace(p.Host+" "+p.ID+" to "+p.To), func(all *Mesh) error {
			var x connectors.Info
			text := ""
			if err := all.at(p.Host, func(m *Mesh) error {
				i := slices.IndexFunc(m.Connectors, func(x connectors.Info) bool { return x.ID == p.ID })
				if i < 0 {
					return errors.New("that account isn't there any more")
				}
				x = m.Connectors[i]
				text = m.ConnectorTexts[x.Name]
				return nil
			}); err != nil {
				return err
			}
			if err := all.at(p.To, func(m *Mesh) error {
				if err := m.nameTaken("", x.Called); err != nil {
					return err
				}
				if m.ConnectorTexts = maps.Clone(m.ConnectorTexts); m.ConnectorTexts == nil {
					m.ConnectorTexts = map[string]string{}
				}
				m.ConnectorTexts[x.Name] = text
				m.Connectors = append(slices.Clone(m.Connectors), x)
				a.ID = x.ID
				return nil
			}); err != nil {
				return err
			}
			return all.at(p.Host, func(m *Mesh) error {
				drop(m, func(x connectors.Info) bool { return x.ID == p.ID })
				return nil
			})
		})
	case control.ConnectorsRename:
		return a, do("RenameConnector", p.ID+" "+p.Called, func(m *Mesh) error {
			if err := m.nameTaken(p.ID, p.Called); err != nil {
				return err
			}
			m.Connectors = slices.Clone(m.Connectors)
			for i := range m.Connectors {
				if m.Connectors[i].ID == p.ID {
					m.Connectors[i].Called = p.Called
				}
			}
			return nil
		})
	case control.ConnectorsRemove:
		return a, do("RemoveConnector", p.ID, func(m *Mesh) error {
			drop(m, func(x connectors.Info) bool { return x.ID == p.ID })
			return nil
		})
	case control.ConnectorsDrop:
		return a, do("RemovePlugin", p.Name, func(m *Mesh) error {
			drop(m, func(x connectors.Info) bool { return x.Name == p.Name })
			m.ConnectorTexts = maps.Clone(m.ConnectorTexts)
			delete(m.ConnectorTexts, p.Name)
			return nil
		})
	case control.ConnectorsText:
		if e := see("ConnectorText", func(m *Mesh) { a, err = m.connectorText(p.Name) }); e != nil {
			return a, e
		}
		return a, err
	case control.ConnectorsSave:
		return a, do("SaveConnector", p.Name, func(m *Mesh) (err error) {
			m.setScript(p.Name, p.Source)
			a, err = m.connectorText(p.Name)
			return err
		})
	case control.ConnectorsNew:
		return a, do("NewPlugin", p.Name, func(m *Mesh) error {
			if _, ok := m.ConnectorTexts[p.Name]; ok {
				return fmt.Errorf("there's a connector named %s already", p.Name)
			}
			dir, err := os.MkdirTemp("", "connectors")
			if err != nil {
				return err
			}
			defer os.RemoveAll(dir)
			set := connectors.Open(dir)
			if err := set.New(p.Name); err != nil {
				return err
			}
			text, err := set.Script(p.Name)
			if err != nil {
				return err
			}
			m.setScript(p.Name, text.Source)
			_, err = m.makeConnector(p.Name, p.Name)
			return err
		})
	case control.ConnectorsCheck:
		return a, see("CheckConnector", func(m *Mesh) {
			a.Script, a.Signed, a.Problem = connectors.Open("no-such-folder").Check(p.Name, "", p.Source)
			for _, x := range m.connectors() {
				a.Signed = a.Signed || a.Script != nil && x.ID == p.ID && x.Signed
			}
		})
	case control.ConnectorsTry:
		if err := do("TryConnector", p.Name+" "+p.ID+" "+p.Tool+" "+string(p.Input), func(*Mesh) error { return nil }); err != nil {
			return a, err
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if a.Tried = f.Mesh.Tried; a.Tried == nil {
			a.Tried = &connectors.Tried{Text: "Done."}
		}
		return a, nil
	case control.ConnectorsPlugins:
		list := func(m *Mesh) error {
			a.Plugins = &connectors.Plugins{From: connectors.PluginsRepo, Repos: m.PluginRepos.All(connectors.PluginsRepo, nil), Error: m.PluginsError}
			if at := m.ReposFixed; at != "" {
				a.Plugins.From, a.Plugins.Fixed, a.Plugins.Repos = at, true, nil
			}
			for _, name := range slices.Sorted(maps.Keys(m.Plugins)) {
				c, err := connectors.Load(ctx, m.Plugins[name])
				if err != nil {
					a.Plugins.Broken = append(a.Plugins.Broken, name+": "+err.Error())
					continue
				}
				a.Plugins.List = append(a.Plugins.List, connectors.Plugin{Name: c.Name, Kind: connectors.KindConnector, API: c.API, Title: c.Title, About: c.About, Newer: m.PluginsNewer[name], Folder: m.PluginFolders[name], From: m.PluginFrom[name],
					Connector: &connectors.Summary{Hosts: c.Hosts, MCP: c.MCP, Sign: c.Sign.Kind, Tools: summaries(c.Tools)}})
			}
			return nil
		}
		if p.Now {
			return a, do("LookForPlugins", "", list)
		}
		return a, look("Plugins", list)
	case control.ConnectorsFrom:
		return a, do("AddPluginRepo", p.Repo, func(m *Mesh) error { return setRepo(&m.PluginRepos, connectors.PluginsRepo, p.Repo, true) })
	case control.ConnectorsNotFrom:
		return a, do("DropPluginRepo", p.Repo, func(m *Mesh) error { return setRepo(&m.PluginRepos, connectors.PluginsRepo, p.Repo, false) })
	case control.ConnectorsEverywhere:
		if p.Repo != "" {
			return a, f.do(ctx, "PluginRepoEverywhere", p.Repo, func(m *Mesh) error {
				return m.everywhere("-", func(m *Mesh) error { return setRepo(&m.PluginRepos, connectors.PluginsRepo, p.Repo, true) })
			})
		}
		return a, f.do(ctx, "PluginEverywhere", strings.TrimSpace(p.Host+" "+p.Name), func(m *Mesh) error {
			var text, was string
			if err := m.at(p.Host, func(m *Mesh) error { text, was = m.ConnectorTexts[p.Name], m.Taken[p.Name]; return nil }); err != nil {
				return err
			}
			return m.everywhere(p.Host, func(m *Mesh) error {
				m.setScript(p.Name, text)
				if m.Taken = maps.Clone(m.Taken); m.Taken == nil {
					m.Taken = map[string]string{}
				}
				m.Taken[p.Name] = was
				return nil
			})
		})
	case control.ConnectorsReview:
		if e := see("ReadConnector", func(m *Mesh) {
			if p.Source == "" {
				p.Source = m.Plugins[p.Name]
				a.Text = &connectors.Script{Source: p.Source}
			}
			if a.Script, err = connectors.Load(ctx, p.Source); err == nil {
				_, a.Replaces = m.ConnectorTexts[a.Script.Name]
			}
		}); e != nil {
			return a, e
		}
		return a, err
	case control.ConnectorsServer:
		if err := do("ReadServer", strings.TrimSpace(p.URL+" "+p.How), func(*Mesh) error { return nil }); err != nil {
			return a, err
		}
		u, err := url.Parse(p.URL)
		if err != nil || u.Scheme != "https" {
			return a, errors.New("it has to be an https:// address, or one on this computer")
		}
		name, _, _ := strings.Cut(strings.TrimPrefix(u.Hostname(), "mcp."), ".")
		sign := fmt.Sprintf(`oauth { authorize = "https://%[1]s/authorize", token = "https://%[1]s/token", register = "https://%[1]s/register", scopes = { "read", "write" } }`, u.Host)
		if p.How != "" {
			sign = "key {}"
		}
		src := fmt.Sprintf("connector {\n  api = 2,\n  name = %q,\n  title = %q,\n  mcp = %q,\n  sign_in = %s,\n}\n", name, strings.ToUpper(name[:1])+name[1:], p.URL, sign)
		a.Text = &connectors.Script{Source: src}
		if e := see("ReadConnector", func(m *Mesh) {
			if a.Script, err = connectors.Load(ctx, src); err == nil {
				_, a.Replaces = m.ConnectorTexts[a.Script.Name]
			}
		}); e != nil {
			return a, e
		}
		return a, err
	case control.ConnectorsLook:
		return a, change("LookAgain", p.ID, func(x *connectors.Info) { x.Looked = time.Now() })
	case control.ConnectorsAdd:
		c, err := connectors.Load(ctx, p.Source)
		if err != nil {
			return a, err
		}
		return a, do("AddPlugin", strings.TrimSpace(c.Name+" "+p.Called), func(m *Mesh) (err error) {
			if p.Called != "" {
				if a.ID, err = m.makeConnector(c.Name, p.Called); err != nil {
					return err
				}
			}
			m.setScript(c.Name, p.Source)
			m.Taken = maps.Clone(m.Taken)
			if delete(m.Taken, c.Name); p.Source == m.Plugins[c.Name] {
				if m.Taken == nil {
					m.Taken = map[string]string{}
				}
				m.Taken[c.Name] = p.Source
			}
			return nil
		})
	}
	return a, fmt.Errorf("unknown connectors action %q", p.Action)
}

func summaries(l []connectors.Tool) (out []connectors.ToolSummary) {
	for _, t := range l {
		out = append(out, connectors.ToolSummary{Name: t.Name, About: t.About, Write: t.Write})
	}
	return out
}

func (m *Mesh) connectorText(name string) (a control.ConnectorsAnswer, err error) {
	src, ok := m.ConnectorTexts[name]
	if !ok {
		return a, fmt.Errorf("there's no connector %q", name)
	}
	a.Text = &connectors.Script{Source: src, Path: "/home/me/.agentyard/connectors/" + name + ".lua", Origin: m.origin(name)}
	return a, nil
}

func (f *Fake) FileList(ctx context.Context, agent, look, dir string) (control.FileList, error) {
	if err := f.begin(ctx, "FileList"); err != nil {
		return control.FileList{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	l, seen := control.FileList{Path: dir}, map[string]bool{}
	files, err := f.files(agent, look)
	if err != nil {
		return l, err
	}
	for p, text := range files {
		rest := p
		if dir != "" {
			var ok bool
			if rest, ok = strings.CutPrefix(p, dir+"/"); !ok {
				continue
			}
		}
		name, _, sub := strings.Cut(rest, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		e := control.FileEntry{Name: name, Dir: sub}
		if !sub {
			e.Size = int64(len(text))
		}
		l.Entries = append(l.Entries, e)
	}
	if dir != "" && len(l.Entries) == 0 {
		return l, fmt.Errorf("%s: no such folder", dir)
	}
	slices.SortFunc(l.Entries, func(a, b control.FileEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return l, nil
}

func (f *Fake) FileNames(ctx context.Context, agent, look string) (control.FileNames, error) {
	if err := f.begin(ctx, "FileNames"); err != nil {
		return control.FileNames{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, err := f.files(agent, look)
	return control.FileNames{Files: slices.Sorted(maps.Keys(files))}, err
}

// FileSearch searches the fake files as the daemon does a folder's.
func (f *Fake) FileSearch(ctx context.Context, agent, look string, q control.FileQuery, session string, fresh bool) (control.FileFound, error) {
	f.mu.Lock()
	f.searches = append(f.searches, Search{agent, look, q, session, fresh})
	f.mu.Unlock()
	if q.Short() { // it only ends the one before
		return control.FileFound{Matches: []control.FileMatch{}}, nil
	}
	if err := f.begin(ctx, "FileSearch"); err != nil {
		return control.FileFound{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, err := f.files(agent, look)
	if err != nil {
		return control.FileFound{}, err
	}
	return projectfs.SearchTexts(slices.Sorted(maps.Keys(files)), func(name string) string { return files[name] }, q), nil
}

// Searched are the searches asked for, those that only ended one too.
func (f *Fake) Searched() []Search {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.searches)
}

// Search is a search that was asked for.
type Search struct {
	Agent   string
	Look    string
	Query   control.FileQuery
	Session string
	Fresh   bool
}

// files are an agent's, or those of what's looked at in its repo (Looks).
func (m *Mesh) files(agent, look string) (map[string]string, error) {
	if look == "" {
		return m.Files[agent], nil
	}
	l, ok := m.Looks[agent][look]
	if !ok {
		return nil, fmt.Errorf("there's no branch %s any more", path.Base(look))
	}
	return l.Files, nil
}

// Look is a branch or a worktree to look at, by its look.
type Look struct {
	Files  map[string]string
	Status vcs.Status
}

// changed is every fake file's mtime, unless FileWrite wrote it since.
var changed = time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)

func stat(files map[string]string, p string) control.FileStat {
	text, ok := files[p]
	st := control.FileStat{Path: p, Exists: ok, Size: int64(len(text))}
	if ok {
		st.Mtime = changed.Add(time.Duration(len(text)) * time.Second) // another length, another time
	}
	return st
}

func (f *Fake) FileRead(ctx context.Context, agent, look, p string) (control.FileContent, error) {
	if err := f.begin(ctx, "FileRead"); err != nil {
		return control.FileContent{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, err := f.files(agent, look)
	if err != nil {
		return control.FileContent{}, err
	}
	text, ok := files[p]
	if !ok {
		return control.FileContent{}, fmt.Errorf("%s: no such file", p)
	}
	return control.FileContent{Stat: stat(files, p), Content: text}, nil
}

func (f *Fake) FileWrite(ctx context.Context, agent, p, content string, base *control.FileStat) (control.FileWritten, error) {
	var w control.FileWritten
	err := f.do(ctx, "FileWrite", agent+" "+p, func(m *Mesh) error {
		if now := stat(m.Files[agent], p); base != nil && (now.Exists != base.Exists || !now.Mtime.Equal(base.Mtime) || now.Size != base.Size) {
			w = control.FileWritten{FileStat: now, Conflict: true}
			return nil
		}
		if m.Files[agent] == nil {
			m.Files[agent] = map[string]string{}
		}
		m.Files[agent][p] = content
		w.FileStat = stat(m.Files[agent], p)
		return nil
	})
	return w, err
}

func (f *Fake) FileStat(ctx context.Context, agent, look, p string) (control.FileStat, error) {
	if err := f.begin(ctx, "FileStat"); err != nil {
		return control.FileStat{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, err := f.files(agent, look)
	return stat(files, p), err
}

// FilePart reads the fake files; what other files' paths go through is a folder.
func (f *Fake) FilePart(ctx context.Context, agent, p string, off int64, most int) (control.FilePart, error) {
	if err := f.begin(ctx, "FilePart"); err != nil {
		return control.FilePart{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	r := control.FilePart{Stat: stat(f.Files[agent], p)}
	for name := range f.Files[agent] {
		if p == "" || strings.HasPrefix(name, p+"/") {
			r.Exists, r.Dir = true, true
			return r, nil
		}
	}
	if most == 0 {
		most = projectfs.MaxPart
	}
	rest := f.Files[agent][p]
	rest = rest[min(int(off), len(rest)):]
	r.Data = []byte(rest[:min(most, len(rest))])
	return r, nil
}

func (f *Fake) GitStatus(ctx context.Context, agent string, p control.GitStatusParams) (control.GitStatus, error) {
	if err := f.begin(ctx, "GitStatus"); err != nil {
		return control.GitStatus{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Places {
		return control.GitStatus{Places: slices.Clone(f.Places[agent])}, nil
	}
	if p.Look != "" {
		if _, err := f.files(agent, p.Look); err != nil {
			return control.GitStatus{}, err
		}
		return control.GitStatus{Status: f.Looks[agent][p.Look].Status}, nil
	}
	return f.git(agent), nil
}

func (m *Mesh) git(agent string) control.GitStatus {
	g := m.Git[agent]
	g.Files = slices.Clone(g.Files)
	g.Writable, g.Why = true, ""
	if c := m.card(agent); c != nil && (c.State == state.Working || c.State == state.Blocked) {
		g.Writable, g.Why = false, agent+" is "+string(c.State)
	}
	return g
}

func (f *Fake) GitDiff(ctx context.Context, agent string, p control.GitDiffParams) (control.GitDiff, error) {
	if err := f.begin(ctx, "GitDiff"); err != nil {
		return control.GitDiff{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files, err := f.files(agent, p.Look)
	now := files[p.Path]
	return control.GitDiff{Path: p.Path, Original: strings.Replace(now, "\n", "\n// before\n", 1), Modified: now}, err
}

func (f *Fake) GitDo(ctx context.Context, agent string, p control.GitDoParams) (control.GitStatus, error) {
	var g control.GitStatus
	if p.Look != "" {
		return g, errors.New("that's only to look at")
	}
	err := f.do(ctx, "GitDo", strings.TrimSpace(agent+" "+p.Op+" "+strings.Join(p.Paths, " ")+p.Branch+p.Message), func(m *Mesh) error {
		m.GitDid = append(m.GitDid, p)
		if g = m.git(agent); !g.Writable {
			return errors.New(g.Why)
		}
		in := func(path string) bool { return len(p.Paths) == 0 || slices.Contains(p.Paths, path) }
		for i := range g.Files {
			x := &g.Files[i]
			switch {
			case p.Op == control.GitStage && in(x.Path) && x.Work != " ":
				x.Index, x.Work = strings.Replace(x.Work, "?", "A", 1), " "
			case p.Op == control.GitUnstage && in(x.Path) && x.Index != " ":
				x.Index, x.Work = " ", strings.Replace(x.Index, "A", "?", 1)
			case p.Op == control.GitDiscard && in(x.Path):
				x.Work = " "
			case p.Op == control.GitCommit:
				x.Index = " "
			}
		}
		g.Files = slices.DeleteFunc(g.Files, func(x vcs.File) bool { return x.Index == " " && x.Work == " " })
		switch p.Op {
		case control.GitCommit:
			g.Ahead++
		case control.GitPush:
			g.Ahead = 0
		case control.GitPull:
			g.Behind = 0
		case control.GitSwitch:
			if p.Create {
				g.Branches = append(slices.Clone(g.Branches), p.Branch)
			}
			g.Branch = p.Branch
		}
		m.Git[agent] = g
		return nil
	})
	return g, err
}

func (f *Fake) Keys(ctx context.Context, agent string, ended bool) error { return nil }

func (f *Fake) TabState(ctx context.Context, agent string) (wire.TabState, error) {
	if err := f.begin(ctx, "TabState"); err != nil {
		return wire.TabState{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Tabs[agent], nil
}

func (f *Fake) Forward(ctx context.Context, agent string, port int, open bool) (wire.TabState, error) {
	var t wire.TabState
	err := f.do(ctx, "Forward", fmt.Sprintf("%s %d %v", agent, port, open), func(m *Mesh) error {
		t = m.Tabs[agent]
		t.Ports = slices.Clone(t.Ports)
		for i := range t.Ports {
			if p := &t.Ports[i]; p.Port == port {
				p.Forward, p.URL = nil, ""
				if open {
					p.Forward, p.URL = &wire.Forward{Local: port, Via: "ssh"}, fmt.Sprintf("http://localhost:%d", port)
				}
			}
		}
		m.Tabs[agent] = t
		return nil
	})
	return t, err
}

func (f *Fake) SetForwardPorts(ctx context.Context, mode string) error {
	return f.do(ctx, "SetForwardPorts", mode, func(m *Mesh) error {
		for a, t := range m.Tabs {
			t.AutoForward = mode == "auto"
			m.Tabs[a] = t
		}
		return nil
	})
}

// ---- tasks

func (f *Fake) task(ctx context.Context, method, id string, fn func(t *wire.Task)) error {
	return f.do(ctx, method, id, func(m *Mesh) error {
		for i := range m.Snap.Tasks {
			if t := &m.Snap.Tasks[i]; t.TaskID == id {
				held := t.Held
				fn(t)
				if c := m.card(t.To); held != "" && t.Held == "" && c != nil && c.Inbox != nil {
					in := *c.Inbox
					if held == "approval" {
						in.AwaitingApproval--
					} else {
						in.AwaitingAccept--
					}
					c.Inbox = &in
				}
				return nil
			}
		}
		return fmt.Errorf("no task %s", id)
	})
}

func deliver(t *wire.Task) { t.Held, t.Queued, t.Status = "", "", "working" }

// SendNow gives an agent its message; Note is what it says of it.
func (f *Fake) SendNow(ctx context.Context, id string) (string, error) {
	return f.SentNote, f.task(ctx, "SendNow", id, func(t *wire.Task) {
		if t.Queued == "reply" {
			t.Queued = ""
		} else {
			deliver(t)
		}
	})
}

func (f *Fake) Accept(ctx context.Context, id string) error {
	return f.task(ctx, "Accept", id, deliver)
}
func (f *Fake) Approve(ctx context.Context, id string) error {
	return f.task(ctx, "Approve", id, deliver)
}
func (f *Fake) Defer(ctx context.Context, id string) error {
	return f.task(ctx, "Defer", id, func(t *wire.Task) { t.Held, t.Queued = "deferred", "message" })
}
func (f *Fake) Deny(ctx context.Context, id string) error {
	return f.task(ctx, "Deny", id, func(t *wire.Task) { t.Held, t.Status, t.Error = "", "failed", "you denied it" })
}

func (f *Fake) Pause(ctx context.Context, trace string) ([]string, error) {
	return nil, f.do(ctx, "Pause", trace, func(m *Mesh) error {
		if trace == "" {
			m.Snap.Paused = &control.PauseInfo{All: true}
		} else {
			m.Snap.Paused = &control.PauseInfo{Traces: []string{trace}}
		}
		return nil
	})
}

func (f *Fake) Resume(ctx context.Context, trace string) ([]string, error) {
	return nil, f.do(ctx, "Resume", trace, func(m *Mesh) error { m.Snap.Paused = nil; return nil })
}

func (f *Fake) Kill(ctx context.Context, trace string) ([]string, error) {
	return nil, f.do(ctx, "Kill", trace, nil)
}

func (f *Fake) Task(ctx context.Context, id string) (wire.Task, error) {
	if err := f.begin(ctx, "Task"); err != nil {
		return wire.Task{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.Snap.Tasks {
		if t.TaskID == id {
			return t, nil
		}
	}
	return wire.Task{}, fmt.Errorf("no task %s", id)
}

func (f *Fake) Forget(ctx context.Context, ids []string) (removed, kept []string, err error) {
	err = f.do(ctx, "Forget", strings.Join(ids, " "), func(m *Mesh) error {
		m.Snap.Tasks = slices.DeleteFunc(slices.Clone(m.Snap.Tasks), func(t wire.Task) bool {
			done := t.Status == "completed" || t.Status == "failed" || t.Status == "canceled"
			if done && (len(ids) == 0 || slices.Contains(ids, t.TaskID)) {
				removed = append(removed, t.TaskID)
				return true
			}
			if slices.Contains(ids, t.TaskID) {
				kept = append(kept, t.TaskID+" is still "+t.Status)
			}
			return false
		})
		return nil
	})
	return removed, kept, err
}

func (f *Fake) Send(ctx context.Context, to, message string) (wire.Task, error) {
	var t wire.Task
	err := f.do(ctx, "Send", to+" "+message, func(m *Mesh) error {
		t = wire.Task{TaskID: fmt.Sprintf("t-%d", 100+len(m.Snap.Tasks)), Status: "submitted", From: "the user", To: to, Message: message, Created: time.Now().UTC().Format(time.RFC3339)}
		m.Snap.Tasks = append(slices.Clone(m.Snap.Tasks), t)
		return nil
	})
	return t, err
}

// ---- config

func (f *Fake) PlanAdd(ctx context.Context, r ui.AddRequest) (ui.AddPlan, error) {
	if err := f.begin(ctx, "PlanAdd"); err != nil {
		return ui.AddPlan{}, err
	}
	if r.Path == "" {
		return ui.AddPlan{}, errors.New("choose a folder")
	}
	if r.Name == "" {
		r.Name = config.SanitizeName(path.Base(strings.ReplaceAll(r.Path, `\`, "/")))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	// As the backend: a name is unique on its machine, isn't a machine's,
	// and isn't one a new agent can't have.
	if err := config.NewName(r.Name); err != nil {
		return ui.AddPlan{}, err
	}
	for _, c := range f.Snap.Cards {
		if c.Name == r.Name && (c.Host == nil && r.Host == "" || c.Host != nil && *c.Host == r.Host) {
			return ui.AddPlan{}, fmt.Errorf("%s is already an agent on this machine (pick another name with --name)", r.Name)
		}
	}
	if slices.ContainsFunc(f.Mesh.Hosts, func(h ui.Host) bool { return h.Name == r.Name }) {
		return ui.AddPlan{}, fmt.Errorf("%s is a machine's name: give the agent another, such as %s-app", r.Name, r.Name)
	}
	if n := f.Mesh.Already[r.Path]; n != "" {
		return ui.AddPlan{Request: r, Dir: r.Path, Name: n, Already: n, Note: "It's already project " + n + " on " + r.Host + ". This computer's mesh.yaml will list it as " + n + "@" + r.Host + "."}, nil
	}
	repo := &spec.RepoReview{Agent: r.Name, File: r.Path + "/.agentyard.yaml", Changes: f.PlanAsks[r.Path], TooMuch: spec.TooMuch(f.PlanAsks[r.Path])}
	return ui.AddPlan{Repo: repo, RepoErr: f.PlanRepoErr, Request: r, Dir: r.Path, Name: r.Name, Found: []string{"Go 1.27"}, Egress: []string{"proxy.golang.org"},
		YAML: "projects:\n  " + r.Name + ":\n    path: " + r.Path + "\n"}, nil
}

func (f *Fake) Toolchains(ctx context.Context, host, p string) ([]detect.Found, error) {
	return []detect.Found{{Key: "go", From: "go.mod"}}, f.begin(ctx, "Toolchains")
}

func (f *Fake) Dirs(ctx context.Context, host, p string) (ui.Dirs, error) {
	if err := f.begin(ctx, "Dirs"); err != nil {
		return ui.Dirs{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if p == "" {
		p = "~"
	}
	if d, ok := f.Folders[p]; ok {
		return d, nil
	}
	return ui.Dirs{Path: p, Parent: path.Dir(p)}, nil
}

func (f *Fake) Add(ctx context.Context, p ui.AddPlan) error {
	return f.do(ctx, "Add", p.Name, func(m *Mesh) error {
		dir := p.Dir
		c := registry.Card{Address: p.Name, Name: p.Name, Kind: "project",
			State: state.Stopped, Harness: p.Request.Harness, Lifecycle: "resident", Inbound: "auto", Path: &dir}
		if host := p.Request.Host; host != "" {
			c.Address, c.Host = p.Name+"@"+host, &host
		}
		if m.Untold != nil {
			c.State, m.Untold[c.Address] = state.Unknown, true
		}
		m.Snap.Cards = append(slices.Clone(m.Snap.Cards), c)
		if x := m.PlanAsks[p.Dir]; x != nil {
			if m.Asks == nil {
				m.Asks = map[string][]spec.RepoChange{}
			}
			m.Asks[c.Address] = x
		}
		m.Settings[c.Address] = ui.Settings{Host: p.Request.Host, Harness: p.Request.Harness, Model: p.Request.Model, Isolation: p.Request.Isolation,
			Auth: p.Request.Auth, Egress: p.Egress, Toolchains: p.Request.Toolchains, Python: p.Request.Python}
		return nil
	})
}

func (f *Fake) AddOrchestrator(ctx context.Context, r ui.OrchestratorRequest) error {
	return f.do(ctx, "AddOrchestrator", r.Name, func(m *Mesh) error {
		// As the backend: it runs here, so its name is free of this
		// computer's agents and of the machines.
		if err := config.NewName(r.Name); err != nil {
			return fmt.Errorf("orchestrator %v", err)
		}
		if slices.ContainsFunc(m.Snap.Cards, func(c registry.Card) bool { return c.Name == r.Name && c.Host == nil }) {
			return fmt.Errorf("%s is already a project's name: pick another for the orchestrator", r.Name)
		}
		if slices.ContainsFunc(m.Hosts, func(h ui.Host) bool { return h.Name == r.Name }) {
			return fmt.Errorf("%s is a machine's name: give the agent another, such as %s-app", r.Name, r.Name)
		}
		kind := spec.KindOrchestrator
		if r.Scratch {
			kind = spec.KindScratch
		}
		m.Settings[r.Name] = ui.Settings{Coordinates: slices.Clone(r.Coordinates), Scratch: r.Scratch, Description: r.Description, Harness: r.Harness, Model: r.Model, Isolation: r.Isolation, Auth: r.Auth, APIKey: r.APIKey}
		m.Snap.Cards = append(slices.Clone(m.Snap.Cards), registry.Card{Address: r.Name, Name: r.Name, Kind: kind,
			State: state.Idle, Harness: r.Harness, Lifecycle: "resident", Inbound: "auto", Description: &r.Description})
		return nil
	})
}

func (f *Fake) Settings(agent string) (ui.Settings, error) {
	if err := f.begin(context.Background(), "Settings"); err != nil {
		return ui.Settings{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.Mesh.Settings[agent]
	if s.ShellStart == nil && !f.Mesh.NoShellStart { // as every daemon that knows them says
		s.ShellStart = new("")
	}
	if s.SubagentIdle == nil && !f.Mesh.NoShellStart {
		s.SubagentIdle, s.SubagentsUp = new(""), new("")
	}
	return s, nil
}

func (f *Fake) SaveSettings(agent string, s ui.Settings) error {
	return f.do(context.Background(), "SaveSettings", agent, func(m *Mesh) error {
		m.Settings[agent] = s
		return nil
	})
}

// Subagent and SaveSubagent keep a subagent's own settings in Subs, and its
// card as they say.
func (f *Fake) Subagent(agent string) (config.SubagentFields, error) {
	if err := f.begin(context.Background(), "Subagent"); err != nil {
		return config.SubagentFields{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	x, ok := f.Mesh.Subs[agent]
	if !ok {
		return x, fmt.Errorf("no agent %q", agent)
	}
	return x, nil
}

func (f *Fake) SaveSubagent(agent string, x config.SubagentFields, add bool) error {
	return f.do(context.Background(), "SaveSubagent", fmt.Sprint(agent, " ", add), func(m *Mesh) error {
		if c := m.card(agent); (c != nil) == add {
			return fmt.Errorf("%s: there or not", agent)
		}
		m.AddSub(agent, x)
		return nil
	})
}

func (f *Fake) Peer(a, b string, oneWay bool) error {
	return f.do(context.Background(), "Peer", a+" "+b, func(m *Mesh) error {
		p := maps.Clone(m.Snap.Peers)
		if p == nil {
			p = map[string][]string{}
		}
		p[a] = append(slices.Clone(p[a]), b)
		if !oneWay {
			p[b] = append(slices.Clone(p[b]), a)
		}
		m.Snap.Peers = p
		return nil
	})
}

func (f *Fake) AllowLinks(ctx context.Context, host, self string, links [][2]string) error {
	return f.do(ctx, "AllowLinks", fmt.Sprint(host, " ", self, " ", links), func(*Mesh) error { return nil })
}

func (f *Fake) Unpeer(a, b string, oneWay bool) error {
	return f.do(context.Background(), "Unpeer", a+" "+b, func(m *Mesh) error {
		p := maps.Clone(m.Snap.Peers)
		p[a] = slices.DeleteFunc(slices.Clone(p[a]), func(x string) bool { return x == b })
		if !oneWay {
			p[b] = slices.DeleteFunc(slices.Clone(p[b]), func(x string) bool { return x == a })
		}
		m.Snap.Peers = p
		return nil
	})
}

func (f *Fake) Remove(ctx context.Context, agent string, purge bool) error {
	call := agent
	if purge {
		call += " purge"
	}
	return f.do(ctx, "Remove", call, func(m *Mesh) error {
		m.Snap.Cards = slices.DeleteFunc(slices.Clone(m.Snap.Cards), func(c registry.Card) bool { return c.Address == agent })
		return nil
	})
}

// Removal isn't one of Calls: every removal asks.
func (f *Fake) Removal(ctx context.Context, agent string) (ui.Removal, error) {
	if err := f.begin(ctx, "Removal"); err != nil {
		return ui.Removal{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Mesh.Removals[agent], nil
}

func (f *Fake) MacPermissions(ctx context.Context) (*macperm.Status, error) {
	if err := f.begin(ctx, "MacPermissions"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Mac == nil {
		return nil, nil
	}
	st := *f.Mac
	return &st, nil
}

func (f *Fake) SSHStatus(ctx context.Context, host string, hosts []string) (*sshagent.Status, error) {
	if err := f.begin(ctx, "SSHStatus"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.SSH
	return &st, nil
}

func (f *Fake) Machine(ctx context.Context, host string) (ui.Machine, error) {
	if err := f.begin(ctx, "Machine"); err != nil {
		return ui.Machine{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.Machines[host]
	if !ok {
		return m, fmt.Errorf("no machine %q", host)
	}
	return m, nil
}

func (f *Fake) Models(ctx context.Context, host, harness string) ([]ui.Choice, error) {
	if err := f.begin(ctx, "Models"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Mesh.Models, nil
}

// InstallBrowser says BrowserSteps, and has Browser be installed.
func (f *Fake) InstallBrowser(ctx context.Context, say func(string)) error {
	f.mu.Lock()
	steps := slices.Clone(f.Mesh.BrowserSteps)
	f.mu.Unlock()
	for _, s := range steps {
		if say != nil {
			say(s)
		}
	}
	return f.do(ctx, "InstallBrowser", "", func(m *Mesh) error {
		m.Browser = cmp.Or(m.Browser, "156.0.35")
		return nil
	})
}

// Browse keeps do, for Do.
func (f *Fake) Browse(ctx context.Context, do func(context.Context, wire.BrowseCall) wire.BrowseAnswer) error {
	f.mu.Lock()
	f.browse = do
	f.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

// Do has the app do an agent's browser tool; nil until it's there for them.
func (f *Fake) Do() func(context.Context, wire.BrowseCall) wire.BrowseAnswer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.browse
}

// BrowserInstalled is Browser's, in a folder that isn't there.
func (f *Fake) BrowserInstalled() (dir, version string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.Mesh.Browser; v != "" {
		return "/agentyard/runtime/browser/" + v, v, true
	}
	return "", "", false
}

// AdBlockerInstalled is AdBlocker's.
func (f *Fake) AdBlockerInstalled() (dir string, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if v := f.Mesh.AdBlocker; v != "" {
		return "/agentyard/runtime/" + setup.AdBlocker + "/" + v, true
	}
	return "", false
}

// setRepo adds or removes a repository, without a look at it.
func setRepo(r *pluginindex.Repos, ours, at string, on bool) error {
	at, err := pluginindex.Tidy(at)
	switch {
	case err != nil:
		return err
	case at == ours:
		r.NotOurs = !on
	case on:
		r.Own = append(slices.Clone(r.Own), at)
	default:
		r.Own = slices.DeleteFunc(slices.Clone(r.Own), func(x string) bool { return x == at })
	}
	return nil
}

// Harnesses is as the daemon's, but it gets nothing.
func (f *Fake) Harnesses(ctx context.Context, p control.HarnessesParams) (a control.HarnessesAnswer, err error) {
	see, do := f.on(ctx, p.Host)
	// one changes the one that's named.
	one := func(fn func(*Mesh, *versions.Listed)) func(*Mesh) error {
		return func(m *Mesh) error {
			m.CodingAgents = slices.Clone(m.CodingAgents)
			i := slices.IndexFunc(m.CodingAgents, func(x versions.Listed) bool { return x.Name == p.Name })
			if i < 0 {
				return fmt.Errorf("there's no coding agent %q here", p.Name)
			}
			fn(m, &m.CodingAgents[i])
			return nil
		}
	}
	on := func(m *Mesh, x versions.Shared) {
		now := time.Now()
		m.CodingAgents = append(slices.Clone(m.CodingAgents), versions.Listed{Name: x.Name, Label: x.Title, About: x.About, Any: true, HarnessSummary: *x.Harness,
			Program: versions.Status{Harness: x.Name, Label: x.Title, Version: "1.0.0", State: versions.Current, Looked: now, Choices: []string{"1.0.0"}}})
	}
	switch p.Action {
	case control.HarnessesList:
		return a, see("CodingAgents", func(m *Mesh) error { a.Installed = slices.Clone(m.CodingAgents); return nil })
	case control.HarnessesEverywhere:
		if p.Repo != "" {
			return a, f.do(ctx, "AgentRepoEverywhere", p.Repo, func(m *Mesh) error {
				return m.everywhere("-", func(m *Mesh) error { return setRepo(&m.AgentRepos, scripts.Repo, p.Repo, true) })
			})
		}
		return a, f.do(ctx, "CodingAgentEverywhere", strings.TrimSpace(p.Host+" "+p.Name), func(m *Mesh) error {
			var is versions.Listed
			if err := m.at(p.Host, one(func(_ *Mesh, x *versions.Listed) { is = *x })); err != nil {
				return err
			}
			return m.everywhere(p.Host, func(m *Mesh) error {
				m.CodingAgents = append(slices.DeleteFunc(slices.Clone(m.CodingAgents), func(x versions.Listed) bool { return x.Name == is.Name }), is)
				return nil
			})
		})
	case control.HarnessesLibrary:
		look := func(m *Mesh) error {
			a.Library = &versions.Library{From: scripts.Repo, Repos: m.AgentRepos.All(scripts.Repo, nil), List: slices.Clone(m.AgentShelf), Error: m.AgentShelfError}
			if at := m.ReposFixed; at != "" {
				a.Library.From, a.Library.Fixed, a.Library.Repos = at, true, nil
			}
			return nil
		}
		if p.Now {
			return a, do("LookAtAgentShelf", "", look)
		}
		return a, see("AgentShelf", look)
	case control.HarnessesAdd:
		return a, do("AddCodingAgent", p.Name, func(m *Mesh) error {
			i := slices.IndexFunc(m.AgentShelf, func(x versions.Shared) bool { return x.Name == p.Name })
			if i < 0 {
				return fmt.Errorf("nobody shares a coding agent %q", p.Name)
			}
			on(m, m.AgentShelf[i])
			return nil
		})
	case control.HarnessesFrom:
		return a, do("AddAgentRepo", p.Repo, func(m *Mesh) error { return setRepo(&m.AgentRepos, scripts.Repo, p.Repo, true) })
	case control.HarnessesNotFrom:
		return a, do("DropAgentRepo", p.Repo, func(m *Mesh) error { return setRepo(&m.AgentRepos, scripts.Repo, p.Repo, false) })
	case control.HarnessesRemove:
		return a, do("RemoveCodingAgent", p.Name, func(m *Mesh) error {
			m.CodingAgents = slices.DeleteFunc(slices.Clone(m.CodingAgents), func(x versions.Listed) bool { return x.Name == p.Name })
			return nil
		})
	case control.HarnessesVersion:
		return a, do("SetCodingAgent", strings.TrimSpace(p.Name+" "+p.Version), one(func(_ *Mesh, x *versions.Listed) {
			v := &x.Program
			v.Kept, v.State, v.Newest, v.Failed = p.Version != "", versions.Current, "", nil
			if v.Version = cmp.Or(p.Version, v.Choices[0]); !slices.Contains(v.Choices, v.Version) {
				v.Choices = append(slices.Clone(v.Choices), v.Version)
			}
		}))
	case control.HarnessesLook:
		return a, do("LookForCodingAgents", "", nil)
	case control.HarnessesReview:
		return a, see("CheckCodingAgent", func(m *Mesh) error {
			a.Review = &control.HarnessReview{Replaces: slices.ContainsFunc(m.CodingAgents, func(x versions.Listed) bool { return x.Name == p.Name })}
			a.Review.Name, a.Review.Title = p.Name, p.Name
			x, err := scripts.Made(p.Name, p.Files, func(int) string { return "1" })
			if err != nil {
				a.Review.Problem = err.Error()
				return nil
			}
			a.Review.Plugin = scripts.Entry(x)
			return nil
		})
	case control.HarnessesFiles:
		return a, see("CodingAgentFiles", func(m *Mesh) error { a.Files = maps.Clone(m.AgentFiles[p.Name]); return nil })
	case control.HarnessesWrite:
		return a, do("SaveCodingAgent", p.Name+" "+strings.Join(slices.Sorted(maps.Keys(p.Files)), " "), func(m *Mesh) error {
			x, err := scripts.Made(p.Name, p.Files, func(int) string { return "1" })
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(m.CodingAgents, func(x versions.Listed) bool { return x.Name == p.Name }) {
				on(m, versions.Shared{Plugin: scripts.Entry(x)})
			}
			if m.AgentFiles = maps.Clone(m.AgentFiles); m.AgentFiles == nil {
				m.AgentFiles = map[string]map[string][]byte{}
			}
			m.AgentFiles[p.Name] = p.Files
			return one(func(_ *Mesh, x *versions.Listed) { x.Own, x.Broken = true, "" })(m)
		})
	case control.HarnessesRestore:
		return a, do("RestoreCodingAgent", p.Name, one(func(_ *Mesh, x *versions.Listed) { x.Own = false }))
	}
	return a, fmt.Errorf("unknown harnesses action %q", p.Action)
}

// CheckVersions finds NewVersions[host], if a test has any.
func (f *Fake) CheckVersions(ctx context.Context, host string) error {
	return f.do(ctx, "CheckVersions", host, func(m *Mesh) error {
		if vs, ok := m.NewVersions[host]; ok {
			v := m.Machines[host]
			v.Versions = vs
			m.Machines[host] = v
			if host == "" {
				m.Snap.Versions = vs
			}
		}
		return nil
	})
}

// UseVersion sets the version, as the daemon's next status has it.
func (f *Fake) UseVersion(ctx context.Context, host, harness, version string) error {
	return f.do(ctx, "UseVersion", strings.TrimSpace(host+" "+harness+" "+version), func(m *Mesh) error {
		vs := slices.Clone(m.Machines[host].Versions)
		if host == "" {
			vs = slices.Clone(m.Snap.Versions)
		}
		for i := range vs {
			if v := &vs[i]; v.Harness == harness {
				v.Kept, v.State = version != "", versions.Current
				v.Version = version
				if version == "" {
					v.Version = v.Choices[0]
				}
			}
		}
		v := m.Machines[host]
		v.Versions = vs
		m.Machines[host] = v
		if host == "" {
			m.Snap.Versions = vs
		}
		return nil
	})
}

// InstallVersion moves one from what the machine can have to what it looks
// after, and RemoveVersion back.
func (f *Fake) InstallVersion(ctx context.Context, host, harness, version string) error {
	return f.do(ctx, "InstallVersion", strings.TrimSpace(host+" "+harness+" "+version), func(m *Mesh) error {
		if harness == setup.AdBlocker {
			m.AdBlocker = cmp.Or(version, setup.AdBlockerVersion)
		}
		f.move(m, host, harness, func(v *versions.Status) {
			v.State, v.Removable, v.Doing, v.Looked = versions.Current, true, "", time.Now()
			if v.Kept = version != ""; v.Kept {
				v.Version = version
			}
		})
		return nil
	})
}

func (f *Fake) RemoveVersion(ctx context.Context, host, harness string) error {
	return f.do(ctx, "RemoveVersion", strings.TrimSpace(host+" "+harness), func(m *Mesh) error {
		f.move(m, host, harness, func(v *versions.Status) { v.State, v.Removable, v.Kept = versions.Absent, false, false })
		return nil
	})
}

func (f *Fake) move(m *Mesh, host, harness string, change func(*versions.Status)) {
	mc := m.Machines[host]
	have := mc.Versions
	if host == "" {
		have = m.Snap.Versions
	}
	var in, out []versions.Status
	for _, v := range slices.Concat(have, mc.Available) {
		if v.Harness == harness {
			change(&v)
		}
		if v.State == versions.Absent || v.State == versions.Idle {
			out = append(out, v)
		} else {
			in = append(in, v)
		}
	}
	mc.Versions, mc.Available = in, out
	m.Machines[host] = mc
	if host == "" {
		m.Snap.Versions = in
	}
}

func (f *Fake) ForwardLogin(host string, on bool) error {
	return f.do(context.Background(), "ForwardLogin", fmt.Sprint(host, " ", on), func(m *Mesh) error {
		m.Hosts = slices.Clone(m.Hosts)
		for i := range m.Hosts {
			if m.Hosts[i].Name == host {
				m.Hosts[i].ForwardLogin = on
			}
		}
		if v, ok := m.Machines[host]; ok {
			v.Logins = slices.Clone(v.Logins)
			for i := range v.Logins {
				if !v.Logins[i].Here {
					v.Logins[i].Forwarding, v.Logins[i].ForwardFrom = on, "studio"
				}
			}
			v.Forwards, v.ForwardFrom = on, "studio"
			m.Machines[host] = v
		}
		return nil
	})
}

func (f *Fake) DefaultIsolation(ctx context.Context, host, isolation string) error {
	return f.do(ctx, "DefaultIsolation", host+" "+isolation, func(m *Mesh) error {
		v := m.Machines[host]
		v.Chose, v.Default = isolation, cmp.Or(isolation, v.Best)
		m.Machines[host] = v
		return nil
	})
}

func (f *Fake) UseLogins(ctx context.Context, host string) error {
	return f.do(ctx, "UseLogins", host, func(m *Mesh) error {
		v := m.Machines[host]
		v.Logins = slices.Clone(v.Logins)
		for i := range v.Logins {
			if l := &v.Logins[i]; l.LentBy != "" && l.CanForward {
				l.LentBy, l.ForwardFrom, l.Detail = "", "studio", "uses studio's login"
			}
		}
		m.Machines[host] = v
		return nil
	})
}

func (f *Fake) Hosts() ([]ui.Host, error) {
	if err := f.begin(context.Background(), "Hosts"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Mesh.Hosts), nil
}

func (f *Fake) SSHTargets() []ui.SSHTarget { return f.Targets }

func (f *Fake) AddHost(ctx context.Context, r ui.HostRequest, step func(progress.Event)) (ui.Machine, error) {
	step(progress.Event{Time: time.Now(), Agent: r.Name, Op: progress.OpSetup, Step: "connect", Status: progress.Start, Msg: "connecting to " + r.Target})
	f.mu.Lock()
	more := slices.Clone(f.HostSteps)
	f.mu.Unlock()
	for _, e := range more {
		step(e)
	}
	var out ui.Machine
	err := f.do(ctx, "AddHost", r.Name, func(m *Mesh) error {
		// As the backend: no agent, on any machine, has a machine's name.
		if slices.ContainsFunc(m.Snap.Cards, func(c registry.Card) bool { return c.Name == r.Name }) {
			return fmt.Errorf("%s is already an agent's name; give the host another", r.Name)
		}
		m.Hosts = append(slices.Clone(m.Hosts), ui.Host{Name: r.Name, Target: r.Target, SSHArgs: r.SSHArgs, Space: spaceOf(r), ForwardLogin: spaceOf(r) != ""})
		out = m.Machines[""]
		out.Host, out.Space = r.Name, spaceOf(r)
		if out.Space != "" {
			out.Forwards, out.ForwardFrom, out.Logins = true, "studio", slices.Clone(out.Logins)
			for i := range out.Logins {
				l := &out.Logins[i]
				l.Theirs, l.Here, l.CanForward, l.Forwarding, l.ForwardFrom = l.Here, false, l.Here, l.Here, "studio"
			}
		}
		m.Machines[r.Name] = out
		return nil
	})
	return out, err
}

// spaceOf is the folder a new machine gets.
func spaceOf(r ui.HostRequest) string {
	switch r.Space {
	case ui.OwnAgentyard:
		return ""
	case "":
		return "~/.agentyard-k3x9qa"
	}
	return "~/.agentyard-" + r.Space
}

func (f *Fake) HostRemoval(ctx context.Context, name string) (ui.HostRemoval, error) {
	if err := f.begin(ctx, "HostRemoval"); err != nil {
		return ui.HostRemoval{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Mesh.HostRemovals[name], nil
}

func (f *Fake) RemoveHost(ctx context.Context, name string, here bool, step func(progress.Event)) ([]string, error) {
	what := name
	if here {
		what += " here"
	}
	step(progress.Event{Time: time.Now(), Agent: name, Op: progress.OpSetup, Step: "stop", Status: progress.Start, Msg: "stopping its agents and its daemon"})
	return nil, f.do(ctx, "RemoveHost", what, func(m *Mesh) error {
		m.Hosts = slices.DeleteFunc(slices.Clone(m.Hosts), func(h ui.Host) bool { return h.Name == name })
		return nil
	})
}

// ---- sessions (cli.GUI's side)

func (f *Fake) SetupNeeded() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Mesh.SetupNeeded
}

// Die ends the daemon as a crash does.
func (f *Fake) Die() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.died = true
}

func (f *Fake) DaemonDied() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.died
}

func (f *Fake) EnsureDaemon(ctx context.Context) (bool, error) {
	if err := f.begin(ctx, "EnsureDaemon"); err != nil {
		return false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	was := f.gone || f.died
	f.gone, f.died = false, false
	return was, nil
}

// target is an agent's session. A subagent's is its agent's, in which its
// window is called by its address.
func (f *Fake) target(agent string) cli.Target {
	main := config.MainOf(agent)
	t := cli.Target{Addr: "fake", SessionID: "s-" + main, Session: main, Windows: slices.Clone(f.Mesh.Windows[main])}
	own := func(w ui.Window) bool { return config.SubOf(w.Label) == "" }
	if agent != main {
		own = func(w ui.Window) bool { return w.Label == there(agent) }
	}
	if i := slices.IndexFunc(t.Windows, own); i >= 0 {
		t.Agent = t.Windows[i].ID
	}
	return t
}

func there(agent string) string {
	a, err := config.ParseAddress(agent)
	if err != nil {
		return agent
	}
	return a.There()
}

func (f *Fake) Open(ctx context.Context, agent string) (cli.Target, error) {
	var t cli.Target
	err := f.do(ctx, "Open", agent, func(m *Mesh) error {
		c := m.card(agent)
		if c == nil {
			return fmt.Errorf("no agent %q", agent)
		}
		started := c.State == state.Stopped || m.Untold[agent]
		if started {
			c.State = state.Idle
			delete(m.Untold, agent)
		}
		if t = f.target(agent); t.Agent == "" {
			main := config.MainOf(agent)
			m.Windows[main] = append(slices.Clone(m.Windows[main]), ui.Window{ID: "w-" + agent, Label: there(agent), Active: agent == main})
			t = f.target(agent)
		}
		t.Started = started
		return nil
	})
	return t, err
}

func (f *Fake) OpenRunning(ctx context.Context, agent string) (cli.Target, error) {
	if err := f.begin(ctx, "OpenRunning"); err != nil {
		return cli.Target{}, err
	}
	f.mu.Lock()
	c := f.Mesh.card(agent)
	stopped := f.gone || f.died || c != nil && (c.State == state.Stopped || f.Mesh.Untold[agent])
	f.mu.Unlock()
	if stopped {
		return cli.Target{}, cli.ErrNotRunning
	}
	return f.Open(ctx, agent)
}

func (f *Fake) Windows(ctx context.Context, t cli.Target) ([]ui.Window, error) {
	if err := f.begin(ctx, "Windows"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.Mesh.Windows[t.Session]), nil
}

func (f *Fake) Reach(ctx context.Context, t cli.Target) (cli.Target, error) {
	return t, f.do(ctx, "Reach", t.Session, func(*Mesh) error { return nil })
}

func (f *Fake) CheckWay(ctx context.Context, t cli.Target) error {
	return f.do(ctx, "CheckWay", t.Session, func(*Mesh) error { return nil })
}

func (f *Fake) CloseWindow(ctx context.Context, t cli.Target, window string) error {
	return f.do(ctx, "CloseWindow", t.Session+" "+window, func(m *Mesh) error {
		if window == t.Agent {
			return errors.New("that's the agent's own window: stop the agent instead")
		}
		m.Windows[t.Session] = slices.DeleteFunc(slices.Clone(m.Windows[t.Session]), func(w ui.Window) bool { return w.ID == window })
		return nil
	})
}

func (f *Fake) Shell(ctx context.Context, agent string) (string, error) {
	var id string
	err := f.do(ctx, "Shell", agent, func(m *Mesh) error {
		f.shells++
		id = fmt.Sprintf("sh-%d", f.shells)
		m.Windows[agent] = append(slices.Clone(m.Windows[agent]), ui.Window{ID: id, Label: "shell"})
		return nil
	})
	return id, err
}

func (f *Fake) Close() {}
