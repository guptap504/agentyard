package app

import (
	"cmp"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// Kind is one of the app's views.
type Kind string

const (
	Home      Kind = "home"
	Agent     Kind = "agent"
	Results   Kind = "results"
	Messages  Kind = "messages"
	Scheduled Kind = "scheduled"
	Activity  Kind = "activity"
	Peers     Kind = "peers"
	Machines  Kind = "machines" // all of them
	Machine   Kind = "machine"  // one of them, at an Entry
	Shell     Kind = "shell"    // the user's shells on one of them

	// The app's own settings, with Peers (SettingViews).
	General    Kind = "general"
	Updates    Kind = "updates"
	Background Kind = "background" // the daemon
)

// View is what's on screen: a view, with Kind Agent, whose, and with Kind
// Machine, which ("" this computer) and where on its page; with Shell, which.
type View struct {
	Kind  Kind
	Agent string
	Host  string
	Entry Entry
}

// Entry is a part of a machine's page, in its list (MachineViews).
type Entry string

const (
	Overview     Entry = "overview"
	CodingAgents Entry = "coding-agents" // what agents there can be, and the editor of their scripts
	Connectors   Entry = "connectors"    // the services agents use, and their editor
	Programs     Entry = "programs"      // what agents there are run with
)

// Pane is one of an agent's tabs that isn't a window: closing it only hides
// it.
type Pane string

const (
	Canvas  Pane = "canvas"
	Editor  Pane = "editor"
	Browser Pane = "browser"
	Works   Pane = "results" // what the agent published
)

// Panes are all of them, in the tabs' order.
var Panes = []Pane{Canvas, Editor, Browser, Works}

// Open is the state of an agent's tabs.
type Open struct {
	Windows []core.Window // its session's, nil while it isn't open here
	Active  string        // the window on screen
	Panes   []Pane        // the panes open, remembered across starts
	Pane    Pane          // the pane on screen instead of the window, "" none
	Opening bool          // its session is being opened, which may start it
	asking  bool          // whether it may start is being asked (Ask)
	Error   string        // why opening it failed
	lost    bool          // Error is of when its machine wasn't connected
	cut     bool          // its machine wasn't connected for a moment while it was being opened
	again   int           // times it was opened again by itself since the user did
	later   bool          // Error is of a running agent, whose session may be there once it has started
	State   wire.TabState // its tabs' programs, progress, bells and ports
	Unsaved int           // files open in its editor with unsaved changes
	bells   map[string]int
	order   []string // the tabs as the user moved them

	restarting bool // by Restart: another click asks nothing
	start      bool // the user wants it open: start it, should it not run after all
}

// Shown is the tab on screen: a Tab's ID.
func (o Open) Shown() string {
	switch {
	case o.Pane != "":
		return paneID(o.Pane)
	case len(o.Windows) == 0:
		return ""
	}
	return o.Active
}

// Named are the tabs that show in the header: all but the page of an agent
// that isn't running.
func (o Open) Named() []Tab {
	return slices.DeleteFunc(o.Tabs(), func(t Tab) bool { return t.ID == "" })
}

// Info is what's known of a window's tab.
func (o Open) Info(window string) wire.TabInfo {
	for _, t := range o.State.Tabs {
		if t.Window == window {
			return t
		}
	}
	return wire.TabInfo{Window: window}
}

// Bell says that a window rang since the user last looked at it.
func (o Open) Bell(window string) bool {
	seen, ok := o.bells[window]
	return ok && o.Info(window).Bells > seen && window != o.Shown()
}

// Tab is one of an agent's tabs.
type Tab struct {
	ID     string // a window's ID, "pane:canvas", "sub:web/review", or "" for the page of an agent that isn't running
	Window *core.Window
	Pane   Pane
	Sub    string // the address of the subagent it goes to
}

func paneID(p Pane) string { return "pane:" + string(p) }

// Tabs are its tabs in the header's order: its own window, its open panes,
// its shells, unless the user moved them.
func (o Open) Tabs() []Tab {
	var out []Tab
	panes := func() {
		for _, p := range Panes {
			if slices.Contains(o.Panes, p) {
				out = append(out, Tab{ID: paneID(p), Pane: p})
			}
		}
	}
	own := slices.IndexFunc(o.Windows, func(w core.Window) bool { return w.Agent })
	if own < 0 {
		if len(o.Windows) == 0 {
			out = append(out, Tab{})
		}
		panes()
	}
	for i, w := range o.Windows {
		out = append(out, Tab{ID: w.ID, Window: &w})
		if i == own {
			panes()
		}
	}
	if o.order != nil {
		at := func(t Tab) int {
			if i := slices.Index(o.order, t.ID); i >= 0 {
				return i
			}
			return len(o.order)
		}
		slices.SortStableFunc(out, func(x, y Tab) int { return at(x) - at(y) })
	}
	return out
}

// set changes the state of an agent's tabs.
func (a *App) set(agent string, fn func(*Open)) {
	m := maps.Clone(a.agents.Peek())
	o := m[agent]
	fn(&o)
	m[agent] = o
	a.agents.Set(m)
}

// ---- what core says

func (a *App) took(s core.Snapshot) {
	was := a.Snap.Peek()
	a.Snap.Set(s)
	defer func() {
		for _, x := range was.Agents {
			if now := s.Agent(x.Address); x.Running && now != nil && now.State == state.Stopped && !now.Away && s.Daemon != nil {
				a.AgentEnded(x.Address, false)
			}
		}
	}()
	if !a.Loaded.Peek() && a.View.Peek() == (View{Kind: Home}) && a.last == (View{}) {
		// It opens on the agent it was left on.
		if last := core.Pref(a.Core, "last-agent", ""); last != "" && s.Agent(last) != nil {
			a.Show(View{Kind: Agent, Agent: last})
			a.last = View{}
		}
	}
	a.Loaded.Set(true)
	for agent, o := range a.agents.Peek() {
		// One whose machine can't be heard keeps them: they say so, and are
		// back when it is.
		if x := s.Agent(agent); o.Windows != nil && (x == nil || !x.Running && !x.Away) && !o.Opening {
			a.forget(agent)
		}
		// An open that failed for want of the connection isn't said to have
		// once it's back, and is made again for the user who waits for it.
		switch x := s.Agent(agent); {
		case x == nil || !x.Away:
		case o.Opening && !o.cut:
			a.set(agent, func(o *Open) { o.cut = true })
		case o.Error != "" && !o.Opening && !o.asking && !o.lost:
			a.set(agent, func(o *Open) { o.lost = true })
		}
		if x, before := s.Agent(agent), was.Agent(agent); o.later && o.Error != "" && !o.asking && x != nil && x.Running && !x.Away && before != nil && begins(before.State) && !begins(x.State) {
			a.set(agent, func(o *Open) { o.Error, o.later, o.again = "", false, 0 }) // it has started since: openRunning
		}
		a.regain(agent)
	}
	// The agent on screen was removed: home. (Not while the mesh can't be
	// read, when no agent is listed.)
	v := a.View.Peek()
	if v.Kind != Agent || s.Error != "" {
		return
	}
	x := s.Agent(v.Agent)
	if x == nil && v.Agent != "" { // an instance has stopped: the subagent; or a subagent was: its agent
		for _, to := range []string{FirstOf(v.Agent), MainOf(v.Agent)} {
			if to != v.Agent && s.Agent(to) != nil {
				a.ShowAgent(to)
				return
			}
		}
	}
	if x == nil {
		a.View.Set(View{Kind: Home})
		a.Core.Viewing("")
		return
	}
	a.openRunning(x)
	a.openMain(v.Agent)
}

// begins says that an agent in this state has no session yet, or not for long.
func begins(s state.State) bool {
	return s == state.Starting || s == state.Building || s == state.Stopped
}

// openMain opens the session of a subagent's main agent, whose ports and panes
// are its own too.
func (a *App) openMain(agent string) {
	if main := MainOf(agent); main != agent {
		if x := a.PeekAgent(main); x != nil {
			a.openRunning(x)
		}
	}
}

// regain opens an agent again whose opening failed for want of the connection
// to its machine, once that's back.
func (a *App) regain(agent string) {
	x, o := a.PeekAgent(agent), a.PeekTabs(agent)
	if x == nil || x.Away || !o.lost || o.Opening || o.asking {
		return
	}
	a.set(agent, func(o *Open) { o.Error, o.lost = "", false })
	if x.Running && a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
		a.openRun(agent, "")
	}
}

// ofLink says that an error is of the link to another machine, as the daemon
// words it.
func ofLink(err error) bool {
	_, rest, ok := strings.Cut(err.Error(), "the link to ")
	return ok && (strings.Contains(rest, " is down") || strings.Contains(rest, " went down"))
}

// openRunning opens the session of a local agent on screen that runs. (One
// of another machine waits for the user: opening it connects.)
func (a *App) openRunning(x *core.Agent) {
	if o := a.PeekTabs(x.Address); x.Running && len(o.Windows) == 0 && !o.Opening && !o.asking && o.Error == "" && x.Host == nil && a.Snap.Peek().Daemon != nil {
		a.openRun(x.Address, "")
	}
}

const maxProgress = 600

// step keeps a step of the daemon's: a download's tick takes the place of
// the one before. A template's build says thousands of lines, which no view
// shows: they'd take the places of its steps.
func (a *App) step(e progress.Event) {
	if e.Verbose() {
		return
	}
	all := slices.Clone(a.Progress.Peek())
	replaced := false
	if e.Tick() {
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].Agent == e.Agent {
				if replaced = all[i].Step == e.Step && all[i].Tick(); replaced {
					all[i] = e
				}
				break
			}
		}
	}
	if !replaced {
		all = append(all, e)
	}
	if n := len(all) - maxProgress; n > 0 {
		all = all[n:]
	}
	a.Progress.Set(all)
	// The agent drew on its canvas, or published a result: its tab opens,
	// and what's on screen stays there.
	if e.Op == progress.OpCanvas && e.Agent != "" {
		a.openPane(e.Agent, Canvas)
	}
	if e.Step == progress.StepResult && e.Agent != "" {
		a.openPane(e.Agent, Works)
	}
}

// ---- going places

// Show goes to a view.
func (a *App) Show(v View) {
	a.leave(v)
	a.View.Set(v)
	a.Core.Viewing(v.Agent)
	if x := a.PeekAgent(v.Agent); x != nil {
		a.used(v.Agent)
		a.seen(v.Agent)
		a.openRunning(x)
		a.openMain(v.Agent)
	}
}

// ShowAgent goes to an agent, on the tab it was on.
func (a *App) ShowAgent(agent string) { a.Show(View{Kind: Agent, Agent: agent}) }

// ShowSettings goes to the settings, where they were left.
func (a *App) ShowSettings() { a.Show(View{Kind: cmp.Or(a.setting, General)}) }

// ShowMachine goes to a machine's page ("" this computer's), at an entry of
// it. At "" it's the one that's on screen of another machine, or the first.
func (a *App) ShowMachine(host string, at Entry) {
	if v := a.View.Peek(); at == "" && v.Kind == Machine {
		at = v.Entry
	}
	a.Show(View{Kind: Machine, Host: host, Entry: cmp.Or(at, Overview)})
}

// ShowShell goes to the user's shells on a machine ("" this computer).
func (a *App) ShowShell(host string) { a.Show(View{Kind: Shell, Host: host}) }

// leave keeps the view on screen as the one to go back to: moving between
// one agent's tabs isn't leaving it, nor is moving within the settings or the
// machines' pages.
func (a *App) leave(to View) {
	core.SetPref(a.Core, "last-agent", to.Agent)
	if to.Kind.Setting() {
		a.setting = to.Kind
	}
	if v := a.View.Peek(); v != to && !(v.Kind.Setting() && to.Kind.Setting()) && !(v.Kind == Machine && to.Kind == Machine) && !a.gone(v) {
		a.last = v
	}
}

// Back goes to the agent or view before; false if there's none any more.
func (a *App) Back() bool {
	if a.last == (View{}) || a.last.Kind == Agent && a.PeekAgent(a.last.Agent) == nil || a.gone(a.last) {
		return false
	}
	a.Show(a.last)
	return true
}

// gone says that v is the page or the shells of a machine that was removed.
func (a *App) gone(v View) bool {
	return (v.Kind == Machine || v.Kind == Shell) && v.Host != "" && !slices.ContainsFunc(a.Snap.Peek().Links, func(l control.LinkInfo) bool { return l.Host == v.Host })
}

// Target is a place in the app that something outside its window goes to: a
// notification, the Dock's menu, the launcher.
type Target struct {
	Agent  string
	Window string // one of the agent's windows, "" the one it was on
	Task   string // a held task, in Messages
	// Messages is all of them.
	Messages bool
	// Scheduled is the page of that name.
	Scheduled bool
}

// Go goes to a target, with the main window in front, made again if it was
// closed.
func (a *App) Go(t Target) {
	switch {
	case t.Task != "":
		a.Task.Set(t.Task)
		a.Show(View{Kind: Messages})
	case t.Scheduled:
		a.Show(View{Kind: Scheduled})
	case t.Messages:
		a.Show(View{Kind: Messages})
	case t.Window != "":
		a.ShowWindow(t.Agent, t.Window)
	case t.Agent != "" && a.PeekAgent(t.Agent) != nil:
		a.ShowAgent(t.Agent)
	}
	if a.opts.ToFront != nil {
		a.opts.ToFront()
	}
}

// Listed are the agents in the sidebar's order.
func Listed(s core.Snapshot) []core.Agent {
	var out []core.Agent
	for _, g := range Groups(s) {
		out = append(out, g.Agents...)
	}
	return out
}

// Rows are the agents that show in the sidebar: a folded agent's subagents
// don't, but for the one on screen.
func (a *App) Rows() []core.Agent {
	folded, here := a.Folded.Peek(), FirstOf(a.View.Peek().Agent)
	return slices.DeleteFunc(Listed(a.Snap.Peek()), func(x core.Agent) bool { return folded[x.Parent] && x.Parent != "" && x.Address != here })
}

// Step goes to the next (1) or previous (-1) agent of the sidebar.
func (a *App) Step(by int) {
	list := a.Rows()
	if len(list) == 0 {
		return
	}
	at := slices.IndexFunc(list, func(x core.Agent) bool { return x.Address == a.View.Peek().Agent })
	if at < 0 && by < 0 {
		at = 0
	}
	a.ShowAgent(list[(at+by+len(list))%len(list)].Address)
}

// Attention goes to the next agent that needs the user, after the one on
// screen.
func (a *App) Attention() {
	need := NeedYou(a.Snap.Peek())
	if len(need) == 0 {
		return
	}
	at := slices.IndexFunc(need, func(x core.Agent) bool { return x.Address == a.View.Peek().Agent })
	a.ShowAgent(need[(at+1)%len(need)].Address)
}

// ---- an agent's session

// Open opens an agent's session, starting the agent if it's stopped.
func (a *App) Open(agent string) { a.open(agent, "") }

func (a *App) open(agent, window string) {
	o := a.PeekTabs(agent)
	if o.asking || o.restarting {
		return
	}
	a.set(agent, func(o *Open) { o.again = 0 })
	// Only what the daemon last said has it running, and of a new agent it
	// may have said nothing yet: should it not run, it's started.
	if x := a.PeekAgent(agent); o.Opening || x != nil && x.Running {
		a.set(agent, func(o *Open) { o.start = true })
		a.openRun(agent, window) // nothing, while it's being opened already
		return
	}
	a.start(agent, window)
}

// start starts an agent and opens its session.
func (a *App) start(agent, window string) {
	a.mayStart(agent, false, func() { a.openNow(agent, window) }, func(err error) {
		a.set(agent, func(o *Open) { o.Error = err.Error() })
		a.cantOpen(agent, err)
	})
}

// cantOpen says why agent can't be opened where its page, which does, is under
// its editor or canvas, or under a shell's terminal: its own window went, and
// the session it's opened in again by itself has others.
func (a *App) cantOpen(agent string, err error) {
	if a.PeekTabs(agent).Shown() != "" && a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
		a.Fail("Opening "+agent, err)
	}
}

// mayStart runs then once the user has answered what agent's repo spec asks
// for, if it asks for anything new, unless they cancel.
func (a *App) mayStart(agent string, restart bool, then func(), failed func(error)) {
	a.set(agent, func(o *Open) { o.asking, o.Error, o.lost = true, "", false })
	a.Ask(agent, restart, func(start bool, err error) {
		a.set(agent, func(o *Open) { o.asking = false })
		switch {
		case err != nil:
			failed(err)
		case start:
			then()
		}
	})
}

func (a *App) openNow(agent, window string) { a.openWith(agent, window, a.Core.Open, nil) }

// openRun opens an agent that runs, and starts nothing: it may have been
// stopped, or all of agentyard, since the app last heard.
func (a *App) openRun(agent, window string) {
	a.openWith(agent, window, a.Core.OpenRunning, func(err error) { a.openLater(agent, window, err) })
}

// openLater tries an agent again that runs and couldn't be opened, a few
// times: its session may be between two, as when Rex restarted under it, and
// of an agent that was idle before and is again no news comes.
func (a *App) openLater(agent, window string, err error) {
	n := a.PeekTabs(agent).again
	a.set(agent, func(o *Open) { o.later, o.again = true, o.again+1 })
	if n >= 3 {
		return
	}
	a.after(time.Second/2<<n, func() {
		x, o := a.PeekAgent(agent), a.PeekTabs(agent)
		if x == nil || !x.Running || x.Away || o.Opening || o.asking || o.Error != err.Error() {
			return
		}
		a.set(agent, func(o *Open) { o.Error = "" }) // gone from the screen, it's opened as it's shown
		if a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
			a.openRun(agent, window)
		}
	})
}

// openWith opens an agent's session with open. failed, if any, is called when
// that fails of something else than the connection.
func (a *App) openWith(agent, window string, open func(string) (core.Opened, error), failed func(error)) {
	if a.PeekTabs(agent).Opening {
		return
	}
	a.set(agent, func(o *Open) { o.Opening, o.Error, o.lost, o.cut, o.later = true, "", false, false, false })
	Go(a, func() (core.Opened, error) { return open(agent) }, func(t core.Opened, err error) {
		start := a.PeekTabs(agent).start
		a.set(agent, func(o *Open) {
			o.Opening, o.start = false, false
			if errors.Is(err, core.ErrNotRunning) {
				return // its page says so, and offers to start it
			}
			if err != nil {
				o.Error = err.Error()
				// The connection can be back before this answer is here, or
				// break and return with no news of either. So can a daemon
				// that restarts.
				if (o.cut || ofLink(err) || errors.Is(err, core.ErrCut)) && o.again < 3 {
					o.lost, o.again = true, o.again+1
				}
				return
			}
			o.again = 0
			o.Windows = t.Windows
			has := func(id string) bool {
				return slices.ContainsFunc(t.Windows, func(w core.Window) bool { return w.ID == id })
			}
			switch {
			case window != "" && has(window):
				o.Active = window
			case !has(o.Active):
				o.Active = t.Agent
			}
			if !has(o.Active) && len(t.Windows) > 0 {
				o.Active = t.Windows[0].ID
			}
		})
		switch {
		case a.PeekTabs(agent).lost:
			a.after(time.Second, func() { a.regain(agent) })
		case err != nil && !errors.Is(err, core.ErrNotRunning) && failed != nil:
			failed(err)
		}
		if err == nil {
			a.CloseToast("act:Opening " + agent) // an earlier try's, which is no longer so
			a.readTabs(agent)
			// Another machine's main agent too: it's connected to now.
			if main := MainOf(agent); main != agent {
				if x, o := a.PeekAgent(main), a.PeekTabs(main); x != nil && x.Running && o.Windows == nil && !o.asking && o.Error == "" {
					a.openRun(main, "")
				}
			}
		} else if !errors.Is(err, core.ErrNotRunning) {
			a.cantOpen(agent, err)
		} else if start {
			a.start(agent, window)
		} else {
			// Stopped and started again at once, it runs for all the app
			// heard, and no news of it comes.
			a.after(time.Second, func() {
				if x := a.PeekAgent(agent); x != nil && a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
					a.openRunning(x)
				}
			})
		}
	})
}

// forget lets go of an agent's windows: it stopped, or restarts.
func (a *App) forget(agent string) {
	a.seq[agent]++
	a.set(agent, func(o *Open) {
		o.Windows, o.Active, o.State, o.bells, o.order = nil, "", wire.TabState{}, nil, nil
	})
}

// AgentEnded tells the features that an agent stopped, or was started anew.
func (a *App) AgentEnded(agent string, asked bool) {
	for _, f := range a.Features {
		if f.Ended != nil {
			f.Ended(agent, asked)
		}
	}
}

// Restart restarts an agent and opens its session again if it was open.
func (a *App) Restart(agent string) {
	if o := a.PeekTabs(agent); o.asking || o.restarting {
		return
	}
	a.mayStart(agent, true, func() { a.restart(agent) }, func(err error) { a.Fail("Restarting "+agent, err) })
}

func (a *App) restart(agent string) {
	if a.PeekTabs(agent).restarting {
		return
	}
	was, active := a.PeekTabs(agent).Windows != nil, a.PeekTabs(agent).Active
	a.forget(agent)
	a.set(agent, func(o *Open) { o.Opening, o.restarting, o.Error, o.lost = true, true, "", false })
	Go(a, func() (struct{}, error) { return struct{}{}, a.Core.Restart(agent) }, func(_ struct{}, err error) {
		a.set(agent, func(o *Open) { o.Opening, o.restarting = false, false })
		if err != nil {
			a.Fail("Restarting "+agent, err)
		} else {
			active = "" // its window is a new one
			a.AgentEnded(agent, true)
		}
		if was && a.View.Peek() == (View{Kind: Agent, Agent: agent}) {
			a.openRun(agent, active) // it was just started, was stopped since, or runs on as it was
		}
	})
}

// ShowWindow puts a window of an agent on screen, opening its session first
// if need be.
func (a *App) ShowWindow(agent, window string) {
	if a.PeekTabs(agent).Windows == nil {
		a.leave(View{Kind: Agent, Agent: agent})
		a.set(agent, func(o *Open) { o.Pane = "" })
		a.View.Set(View{Kind: Agent, Agent: agent})
		a.Core.Viewing(agent)
		a.open(agent, window)
		return
	}
	a.set(agent, func(o *Open) { o.Active, o.Pane = window, "" })
	a.Show(View{Kind: Agent, Agent: agent})
}

// ShowPane opens an agent's canvas or editor and puts it on screen. A
// subagent's are its main agent's.
func (a *App) ShowPane(agent string, p Pane) {
	agent = MainOf(agent)
	if p == Editor && !CanEdit(a.PeekAgent(agent)) {
		return
	}
	a.openPane(agent, p)
	a.set(agent, func(o *Open) { o.Pane = p })
	a.Show(View{Kind: Agent, Agent: agent})
}

// Beside opens a pane among an agent's tabs, and leaves what's on screen.
func (a *App) Beside(agent string, p Pane) { a.openPane(agent, p) }

func (a *App) openPane(agent string, p Pane) {
	agent = MainOf(agent)
	if !slices.Contains(a.PeekTabs(agent).Panes, p) {
		a.set(agent, func(o *Open) { o.Panes = append(slices.Clone(o.Panes), p) })
		a.savePanes()
	}
}

// ShowTab puts one of the tabs over an agent on screen.
func (a *App) ShowTab(agent string, t Tab) {
	agent = MainOf(agent)
	switch {
	case t.Sub != "":
		a.ShowAgent(t.Sub)
		// Its tab is there as it runs. One on another machine is connected to
		// as the user goes to it.
		if x, o := a.PeekAgent(t.Sub), a.PeekTabs(t.Sub); x != nil && x.Running && o.Windows == nil && !o.Opening {
			a.Open(t.Sub)
		}
	case t.Pane != "":
		a.ShowPane(agent, t.Pane)
	case t.Window != nil:
		a.ShowWindow(agent, t.ID)
	default:
		a.set(agent, func(o *Open) { o.Pane = "" })
		a.Show(View{Kind: Agent, Agent: agent})
	}
}

// MoveTab moves a tab to another place in an agent's Bar; a subagent's stay.
func (a *App) MoveTab(agent string, from, to int) {
	if MainOf(agent) != agent {
		return
	}
	bar := a.PeekBar(agent)
	a.set(agent, func(o *Open) {
		var ids []string
		for _, t := range bar.Tabs {
			ids = append(ids, t.ID)
		}
		if from < 0 || from >= len(ids) || to < 0 || to >= len(ids) {
			return
		}
		id := ids[from]
		o.order = slices.Insert(slices.Delete(ids, from, from+1), to, id)
	})
}

// StepTab goes to the next (1) or previous (-1) tab of the agent on screen;
// false if it has no other.
func (a *App) StepTab(by int) bool {
	agent := a.View.Peek().Agent
	if agent == "" {
		return false
	}
	bar := a.PeekBar(agent)
	tabs, at := bar.Tabs, bar.At
	if agent == MainOf(agent) && len(a.PeekTabs(agent).Windows) == 0 { // its page is one of them
		tabs, at = append([]Tab{{}}, tabs...), at+1
	}
	if at < 0 || len(tabs) < 2 {
		return false
	}
	a.ShowTab(agent, tabs[(at+by+len(tabs))%len(tabs)])
	return true
}

// TabAt puts the tab at a place in the bar on screen, from 0, whatever it is.
// False if there's none.
func (a *App) TabAt(i int) bool {
	agent := a.View.Peek().Agent
	tabs := a.PeekBar(agent).Tabs
	if agent == "" || i >= len(tabs) {
		return false
	}
	a.ShowTab(agent, tabs[i])
	return true
}

// NewShell opens a shell where an agent runs and shows it, opening the
// agent's session first. A subagent's are its main agent's.
func (a *App) NewShell(agent string) {
	agent = MainOf(agent)
	a.ShowAgent(agent)
	if x := a.PeekAgent(agent); x != nil && !x.Running {
		if a.PeekTabs(agent).asking {
			return
		}
		a.mayStart(agent, false, func() { a.newShell(agent) }, func(err error) { a.Fail("Opening a shell in "+agent, err) })
		return
	}
	a.newShell(agent)
}

func (a *App) newShell(agent string) {
	Go(a, func() (core.Window, error) {
		if a.Core != nil && !slices.Contains(a.Core.OpenAgents(), agent) {
			if _, err := a.Core.Open(agent); err != nil {
				return core.Window{}, err
			}
		}
		return a.Core.NewShell(agent)
	}, func(w core.Window, err error) {
		if err != nil {
			a.Fail("Opening a shell in "+agent, err)
			return
		}
		a.list(agent, func() { a.ShowWindow(agent, w.ID) })
	})
}

// CloseTab closes a tab: a shell ends, a pane hides (the editor asks first
// if files aren't saved), and an instance of a subagent stops. An agent's own
// window stays, and a subagent's.
func (a *App) CloseTab(agent string, t Tab) {
	agent = MainOf(agent)
	if t.Sub != "" {
		if len(a.PeekBar(t.Sub).Tabs) > 1 {
			a.closeSub(t.Sub)
		}
		return
	}
	if t.Pane != "" {
		if f := a.pane(t.Pane); f != nil && f.MayClose != nil {
			f.MayClose(agent, func() { a.hidePane(agent, t.Pane) })
			return
		}
		a.hidePane(agent, t.Pane)
		return
	}
	if t.Window == nil || t.Window.Agent {
		return
	}
	name := t.Window.Label
	if name == "" {
		name = "the shell"
	}
	a.Act("Closing "+name, func() error { return a.Core.CloseWindow(agent, t.ID) }, func() { a.list(agent, nil) })
}

func (a *App) hidePane(agent string, p Pane) {
	a.set(agent, func(o *Open) {
		o.Panes = slices.DeleteFunc(slices.Clone(o.Panes), func(x Pane) bool { return x == p })
		if o.Pane == p {
			o.Pane = ""
		}
	})
	a.savePanes()
}

func (a *App) savePanes() {
	all := map[string][]Pane{}
	for agent, o := range a.agents.Peek() {
		if len(o.Panes) > 0 {
			all[agent] = o.Panes
		}
	}
	core.SetPref(a.Core, "panes", all)
}

// SetUnsaved is the editor's: how many of an agent's open files have
// unsaved changes, which the tab shows. (Quitting asks Feature.Unsaved.)
func (a *App) SetUnsaved(agent string, n int) {
	if a.PeekTabs(agent).Unsaved != n {
		a.set(agent, func(o *Open) { o.Unsaved = n })
	}
}

// Ended says that the program of a window ended or the window closed
// (Terminal's OnEnd): its tab goes if the window did.
func (a *App) Ended(agent, window string) {
	a.list(agent, nil)
	a.after(time.Second, func() { a.elsewhere(agent, window) })
}

// elsewhere opens an agent again that runs in another session than the one
// whose window ended: it stopped and was started at once, by a message say, and
// runs for all the app heard, so no news of it comes.
func (a *App) elsewhere(agent, window string) {
	still := func() bool {
		x := a.PeekAgent(agent)
		return x != nil && x.Running && !x.Away && slices.ContainsFunc(a.PeekTabs(agent).Windows, func(w core.Window) bool { return w.ID == window })
	}
	if !still() {
		return
	}
	Go(a, func() (struct{}, error) { _, err := a.Core.Windows(agent); return struct{}{}, err }, func(_ struct{}, err error) {
		if err != nil && still() {
			a.openRun(agent, "")
		}
	})
}

// ---- windows and tab states, read again as core says they changed

// settle is how long a burst of changes is waited out.
const settle = 80 * time.Millisecond

func (a *App) soon(what, agent string, read func(string)) {
	key := what + agent
	if a.PeekTabs(agent).Windows == nil || a.due[key] {
		return
	}
	a.due[key] = true
	a.after(settle, func() {
		delete(a.due, key)
		read(agent)
	})
}

func (a *App) relist(agent string) {
	a.list(agent, func() { a.readTabs(agent) })
}

// list reads an open agent's windows again; only the latest list asked for
// counts, so that a slow one can't undo a newer one. A new window isn't
// shown; one on screen that's gone gives way to the one before it.
func (a *App) list(agent string, then func()) {
	before := a.PeekTabs(agent)
	a.seq[agent]++
	n := a.seq[agent]
	Go(a, func() ([]core.Window, error) { return a.Core.Windows(agent) }, func(ws []core.Window, err error) {
		if err != nil || n != a.seq[agent] || a.PeekTabs(agent).Windows == nil && before.Windows != nil {
			return
		}
		a.set(agent, func(o *Open) {
			i := slices.IndexFunc(o.Windows, func(w core.Window) bool { return w.ID == o.Active })
			o.Windows = ws
			if len(ws) > 0 && !slices.ContainsFunc(ws, func(w core.Window) bool { return w.ID == o.Active }) {
				o.Active = ws[min(max(0, i-1), len(ws)-1)].ID
			}
		})
		// The agent has another window now: it was started again, as when Rex
		// restarted. Opening it finds which.
		own := slices.ContainsFunc(ws, func(w core.Window) bool { return w.Agent })
		if x := a.PeekAgent(agent); x != nil && x.Running && !own {
			a.openRun(agent, "")
			return
		}
		if own {
			a.CloseToast("act:Opening " + agent) // it's there: what a try to open it said is no longer so
		}
		if then != nil {
			then()
		}
	})
}

func (a *App) readTabs(agent string) {
	Go(a, func() (wire.TabState, error) { return a.Core.TabState(agent) }, func(ts wire.TabState, err error) {
		if err == nil { // else an older daemon, or it went: the tabs show as they are
			a.SetTabState(agent, ts)
		}
	})
}

// SetTabState keeps an agent's tab states, as Core.Forward and Unforward
// answer with too. Bells rung before the app first saw a tab count as seen.
func (a *App) SetTabState(agent string, ts wire.TabState) {
	if a.PeekTabs(agent).Windows == nil {
		return
	}
	a.set(agent, func(o *Open) {
		o.State, o.bells = ts, maps.Clone(o.bells)
		if o.bells == nil {
			o.bells = map[string]int{}
		}
		for _, t := range ts.Tabs {
			if _, ok := o.bells[t.Window]; !ok {
				o.bells[t.Window] = t.Bells
			}
		}
	})
	if a.View.Peek().Agent == agent {
		a.seen(agent)
	}
}

// seen marks the bells of the tab on screen as seen.
func (a *App) seen(agent string) {
	o := a.PeekTabs(agent)
	w := o.Shown()
	if n, ok := o.bells[w]; !ok || n >= o.Info(w).Bells {
		return
	}
	a.set(agent, func(o *Open) {
		o.bells = maps.Clone(o.bells)
		o.bells[w] = o.Info(w).Bells
	})
}

// ---- words for agents

// Tone is how an agent's state looks.
type Tone int

const (
	ToneUnknown Tone = iota
	ToneIdle
	ToneWorking
	ToneBlocked
	ToneStarting
	ToneError
	ToneStopped
)

// ToneOf is an agent state's tone.
func ToneOf(s state.State) Tone {
	switch s {
	case state.Blocked:
		return ToneBlocked
	case state.Working, state.Waiting: // background work will start a turn by itself
		return ToneWorking
	case state.Idle:
		return ToneIdle
	case state.Starting, state.Building:
		return ToneStarting
	case state.Error:
		return ToneError
	case state.Stopped:
		return ToneStopped
	}
	return ToneUnknown
}

// Host is the machine an agent is on, "" this one.
func Host(c registry.Card) string {
	if c.Host == nil {
		return ""
	}
	return *c.Host
}

// Waiting is how many messages an agent has waiting, and whether any waits
// for the user.
func Waiting(c registry.Card) (n int, asks bool) {
	if i := c.Inbox; i != nil {
		return i.Queued + i.AwaitingAccept + i.AwaitingApproval, i.AwaitingAccept+i.AwaitingApproval > 0
	}
	return 0, false
}

// NeedYou are the agents that need the user, in the sidebar's order, and the
// instances of subagents that do.
func NeedYou(s core.Snapshot) []core.Agent {
	return slices.DeleteFunc(slices.Clone(s.Agents), func(x core.Agent) bool { return x.Attention == "" || x.Kind == "worker" })
}

// CanEdit says whether an agent has a folder for the editor: a project's,
// not an orchestrator's or a worker's.
func CanEdit(x *core.Agent) bool {
	return x != nil && x.Kind == "project" && x.Path != nil && *x.Path != ""
}

// Group is a machine's agents.
type Group struct {
	Host   string // "" this computer
	Agents []core.Agent
}

// Groups are the agents by machine: this one first, linked ones by name,
// also those with no agents. Workers are left out: they live in their
// project's session; and so are a subagent's further instances.
func Groups(s core.Snapshot) []Group {
	by := map[string][]core.Agent{"": nil}
	for _, l := range s.Links {
		by[l.Host] = nil
	}
	for _, x := range s.Agents {
		if x.Kind != "worker" && x.InstanceOf == "" {
			by[Host(x.Card)] = append(by[Host(x.Card)], x)
		}
	}
	var out []Group
	for _, h := range slices.Sorted(maps.Keys(by)) {
		out = append(out, Group{h, by[h]})
	}
	return out
}

// HarnessName is a harness as people know it.
func HarnessName(name string) string {
	if a, ok := harness.Get(name); ok {
		return a.Info().Label
	}
	return name
}

// Subtitle is the line under an agent's name: its description, or what
// it is without a folder, or how it runs; model stands for an
// unset one.
func Subtitle(s core.Snapshot, x core.Agent, model string) string {
	if t := About(s, x); t != "" {
		return t
	}
	return RunsOn(x, model)
}

// About is what an agent is for: its description, or for one without a folder
// what it is; "" where nothing says.
func About(s core.Snapshot, x core.Agent) string {
	if x.Description != nil && *x.Description != "" {
		return kit.Calm(cut(*x.Description, 500))
	}
	switch KindOf(x) {
	case KindSub:
		return "subagent of " + x.Parent
	case KindLead:
		if of := s.Peers[x.Address]; len(of) > 0 {
			return "orchestrator · manages " + strings.Join(of, ", ")
		}
		return "orchestrator · manages no agents yet"
	case KindScratch:
		return "scratch · no folder"
	}
	return ""
}

// Trouble is why an agent doesn't run, or what its last turn ended with, on
// its machine or another ("": nothing's wrong, or nobody said).
func Trouble(x core.Agent) string {
	if x.State != state.Error && x.State != state.Stopped {
		return ""
	}
	return kit.Calm(cut(x.StartError, 500))
}

// RunsOn is an agent's harness and model; model stands for an unset one.
func RunsOn(x core.Agent, model string) string {
	if x.Model != nil && *x.Model != "" {
		model = *x.Model
	}
	parts := slices.DeleteFunc([]string{HarnessName(x.Harness), model}, func(p string) bool { return p == "" })
	return strings.Join(parts, " · ")
}

var rexName = regexp.MustCompile(`^Window [0-9a-f]{8}$`)

// WindowTitle is a tab's name: the agent's own keeps its name; a shell's is
// what runs in front of it, unless someone named it.
func WindowTitle(w core.Window, harness string, info wire.TabInfo) string {
	w.Label, info.Program = kit.Visible(cut(w.Label, 100)), kit.Visible(cut(info.Program, 100)) // programs choose them
	switch {
	case w.Agent && w.Label != "":
		return w.Label
	case w.Agent:
		return harness
	case w.Label == "" || w.Label == "shell" || w.Label == "mac" || rexName.MatchString(w.Label): // nobody's name for it
		if info.Program != "" {
			return info.Program
		}
	}
	if w.Label == "" {
		return "shell"
	}
	return w.Label
}
