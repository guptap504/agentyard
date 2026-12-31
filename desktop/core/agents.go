package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
)

// ErrStopping is what an agent's start, stop, restart or opening answers
// while StopAgentyard runs (each would start a daemon again).
var ErrStopping = errors.New("agentyard is stopping")

// Start starts agents (none: every resident one), the daemon first if need
// be. It returns each agent's outcome.
func (c *Core) Start(agents ...string) (map[string]string, error) {
	if c.stopping.Load() {
		return nil, ErrStopping
	}
	defer c.forceRefresh()
	return c.b.Start(c.ctx, agents)
}

// Stop stops an agent; its windows end.
func (c *Core) Stop(agent string) error {
	if c.stopping.Load() {
		return ErrStopping
	}
	defer c.forceRefresh()
	c.forget(agent)
	return c.b.Stop(c.ctx, agent)
}

// Restart restarts an agent; Open it again after.
func (c *Core) Restart(agent string) error {
	if c.stopping.Load() {
		return ErrStopping
	}
	defer c.forceRefresh()
	c.forget(agent)
	return c.b.Restart(c.ctx, agent)
}

// RepoSpec is what a project's own .agentyard.yaml asks for beyond what the
// user allowed. No start applies any of it before RepoAnswer.
func (c *Core) RepoSpec(agent string, restart bool) (RepoReview, error) {
	if c.stopping.Load() {
		return RepoReview{}, ErrStopping
	}
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	return c.b.RepoSpec(ctx, agent, restart)
}

// RepoAnswer is the user's yes or no to what they were shown of it. If the
// file asks for anything else by now nothing is allowed: the answer says
// Changed, with what it asks for now.
func (c *Core) RepoAnswer(agent string, allow bool, shown RepoReview) (RepoReview, error) {
	if c.stopping.Load() {
		return RepoReview{}, ErrStopping
	}
	defer c.forceRefresh()
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	return c.b.RepoAnswer(ctx, agent, allow, spec.AskIDs(shown.Changes))
}

// Remove takes the project out of the mesh, its agent stopped and its
// terminals closed first. purge also deletes its sandbox and saved state,
// never its folder.
func (c *Core) Remove(agent string, purge bool) error {
	defer c.forceRefresh()
	c.forget(agent)
	return c.b.Remove(c.ctx, agent, purge)
}

// Removal is what a Remove takes with it: the terminals it closes, and
// what a purge would delete.
func (c *Core) Removal(agent string) (Removal, error) {
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	return c.b.Removal(ctx, agent)
}

// StopAgentyard is the app's Stop agentyard…: every local agent with its
// VM or sandbox, the daemon and agentyard's own Rex server (as agentyard
// down), each step a Stopping event, then the app quits. Agents on other
// machines keep running.
func (c *Core) StopAgentyard() error { return c.stop(c.b.Down) }

// StopAndDelete is StopAgentyard that also deletes agentyard's data here.
// Then Windows' list of apps opens, to remove the app itself: it's for the
// Microsoft Store's, whose uninstall runs nothing of ours.
func (c *Core) StopAndDelete() error {
	if err := c.stop(c.b.Purge); err != nil {
		return err
	}
	return c.sys.OpenExternal("ms-settings:appsfeatures")
}

func (c *Core) stop(how func(context.Context, func(string)) error) error {
	if !c.stopping.CompareAndSwap(false, true) {
		return ErrStopping
	}
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	c.mu.Lock()
	c.targets = map[string]cli.Target{}
	c.stopWait = cancel
	c.mu.Unlock()
	if err := how(ctx, func(l string) { c.emit(Stopping{l}) }); err != nil {
		if ctx.Err() != nil && c.ctx.Err() == nil {
			err = errors.New("you stopped waiting. What was being stopped may still stop")
		}
		c.stopping.Store(false)
		c.forceRefresh()
		return err
	}
	c.emit(Stopping{"agentyard stopped"})
	crash.AfterFunc(700*time.Millisecond, c.opts.Quit)
	return nil
}

// StopWaiting has a StopAgentyard under way return, with an error: for one
// that hangs.
func (c *Core) StopWaiting() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopWait != nil {
		c.stopWait()
	}
}

// StartDaemon starts the daemon after it was stopped. It starts no agents.
func (c *Core) StartDaemon() error {
	if c.stopping.Load() {
		return ErrStopping
	}
	defer c.forceRefresh()
	ctx, cancel := c.call(15 * time.Minute) // it may set this machine up first
	defer cancel()
	_, err := c.gui.EnsureDaemon(progress.With(ctx, c.setupReporter(nil)))
	c.mu.Lock()
	if c.daemonStartErr = ""; err != nil && c.ctx.Err() == nil {
		c.daemonStartErr = err.Error()
	}
	c.mu.Unlock()
	return err
}

// RestartDaemon replaces the daemon with this agentyard's build; agents
// keep running. Once an update replaced that build it's ErrRelaunch.
func (c *Core) RestartDaemon() (string, error) {
	if c.replacedBy() != "" {
		return "", ErrRelaunch
	}
	defer c.forceRefresh()
	msg, err := c.b.RestartDaemon(c.ctx)
	if err == nil {
		c.mu.Lock()
		c.daemonStartErr = ""
		c.mu.Unlock()
	}
	return msg, err
}

// Recheck sets this machine up again after an admin step and restarts the
// daemon; the answer says what changed. It may download what's missing: its
// steps go out as Progress, with Agent SetupAgent.
func (c *Core) Recheck() (string, error) {
	defer c.forceRefresh()
	return c.b.Recheck(progress.With(c.ctx, c.setupReporter(nil)))
}

// setupReporter gives setup's steps out as Progress; step, unless nil, gets
// each new one, but for a download's ticks.
func (c *Core) setupReporter(step func(msg string)) *progress.Reporter {
	return progress.NewReporter(progress.SinkFunc(func(e progress.Event) {
		c.emit(Progress{e})
		if step != nil && !e.Tick() {
			step(e.Msg)
		}
	}), SetupAgent, progress.OpSetup, nil)
}

// ---- windows

// Window is one of an agent's windows: a tab.
type Window struct {
	ID     string
	Label  string
	Active bool
	Agent  bool // the agent's own window (its harness)
}

// Opened is an open agent's windows, its own first.
type Opened struct {
	Agent   string // its own window's ID
	Windows []Window
	Started bool // opening it started the agent
}

// Open opens an agent's session, starting the agent if it's stopped
// (Progress says how that goes), and lists its windows.
func (c *Core) Open(agent string) (Opened, error) { return c.open(agent, c.gui.Open) }

// ErrNotRunning is OpenRunning's answer when the agent, or the daemon, was
// stopped meanwhile.
var ErrNotRunning = cli.ErrNotRunning

// OpenRunning opens an agent that runs, with nobody asking: it starts neither
// the agent nor a daemon. What was stopped on purpose stays stopped.
func (c *Core) OpenRunning(agent string) (Opened, error) {
	o, err := c.open(agent, c.gui.OpenRunning)
	if errors.Is(err, ErrNotRunning) {
		c.forceRefresh()
	}
	return o, err
}

func (c *Core) open(agent string, open func(context.Context, string) (cli.Target, error)) (Opened, error) {
	if c.stopping.Load() {
		return Opened{}, ErrStopping
	}
	ctx, cancel := c.call(15 * time.Minute)
	defer cancel()
	t, err := open(ctx, agent)
	if err != nil {
		return Opened{}, err
	}
	c.mu.Lock()
	c.targets[agent] = t
	c.mu.Unlock()
	kick(c.wake)
	return Opened{Agent: t.Agent, Windows: windowsOf(t.Windows, t.Agent, c.others(agent)), Started: t.Started}, nil
}

// CloseWindow closes one of an open agent's windows (not the agent's own).
func (c *Core) CloseWindow(agent, window string) error {
	t, err := c.target(agent)
	if err != nil {
		return err
	}
	ctx, cancel := c.call(10 * time.Second)
	defer cancel()
	return c.gui.CloseWindow(ctx, t, window)
}

// Windows lists an open agent's windows again.
func (c *Core) Windows(agent string) ([]Window, error) {
	t, err := c.target(agent)
	if err != nil {
		return nil, err
	}
	ctx, cancel := c.call(10 * time.Second)
	defer cancel()
	ws, err := c.gui.Windows(ctx, t)
	if err != nil {
		return nil, err
	}
	return windowsOf(ws, t.Agent, c.others(agent)), nil
}

// others says which windows of the session an agent shares with its subagents
// aren't its own: a subagent has its own window alone, and an agent all but
// those of its subagents, which are called by their addresses.
func (c *Core) others(agent string) func(w ui.Window) bool {
	if config.SubOf(agent) != "" {
		return func(ui.Window) bool { return true }
	}
	subs := map[string]bool{}
	c.mu.Lock()
	for _, x := range c.snap.Agents {
		if a, err := config.ParseAddress(x.Address); err == nil && x.Parent == agent {
			subs[a.There()] = true
		}
	}
	c.mu.Unlock()
	return func(w ui.Window) bool { return subs[w.Label] }
}

// windowsOf lists the windows as tabs, the agent's own first: a restart
// gives the agent a new window, which Rex puts last. Those of others are left
// out.
func windowsOf(ws []ui.Window, agentWin string, others func(ui.Window) bool) []Window {
	out := make([]Window, 0, len(ws))
	for _, w := range ws {
		if w.ID != agentWin && others(w) {
			continue
		}
		win := Window{ID: w.ID, Label: w.Label, Active: w.Active, Agent: w.ID == agentWin}
		if win.Agent {
			out = append([]Window{win}, out...)
		} else {
			out = append(out, win)
		}
	}
	return out
}

// NewShell opens a shell where the agent runs and returns its window.
func (c *Core) NewShell(agent string) (Window, error) {
	if c.stopping.Load() {
		return Window{}, ErrStopping
	}
	ctx, cancel := c.call(time.Minute)
	defer cancel()
	id, err := c.gui.Shell(ctx, agent)
	if err != nil {
		return Window{}, err
	}
	if ws, err := c.Windows(agent); err == nil {
		for _, w := range ws {
			if w.ID == id {
				return w, nil
			}
		}
	}
	return Window{ID: id, Label: "shell"}, nil
}

// Attach is where one window's terminal is: what rexattach.Attach takes.
type Attach struct {
	Agent, Window            string
	Addr, SessionID, Session string
	Own                      bool // the agent's own window
	Version                  string
	// Asks: its program isn't known to be past what it asks first, such as
	// whether it trusts the folder.
	Asks bool
	// Typing, for the agent's own window only (else nil), is told each key
	// you type there: it's how the daemon knows you're at it, without
	// reading the screen. Close it with the terminal.
	Typing *rexattach.Typing
}

// Attach says where an open agent's window is, for a terminal on it. For an
// agent on another machine it may take a while.
func (c *Core) Attach(agent, window string) (Attach, error) {
	t, err := c.target(agent)
	if err != nil {
		return Attach{}, err
	}
	reach, cancel := c.call(20 * time.Second)
	defer cancel()
	if t, err = c.gui.Reach(reach, t); err != nil {
		return Attach{}, err
	}
	a := Attach{Agent: agent, Window: window, Addr: t.Addr, SessionID: t.SessionID, Session: t.Session, Own: window == t.Agent, Version: cli.Version}
	if a.Own {
		s := c.Snapshot()
		x := s.Agent(agent)
		a.Asks = x == nil || x.State != state.Idle && x.State != state.Working
		a.Typing = rexattach.NewTyping(func(ended bool) {
			ctx, cancel := c.call(5 * time.Second)
			defer cancel()
			_ = c.b.Keys(ctx, agent, ended)
		}, 0)
	}
	return a, nil
}

// lookAtWays sees to the terminals on a machine whose link went down or came
// back. They have a connection of their own, whose ssh takes up to a minute
// to notice that the network under it is gone: till then a window looks live
// and swallows what's typed. One that doesn't answer is made again, and once
// the machine is back its terminals needn't wait for their next try
// (HostBack).
func (c *Core) lookAtWays(links []control.LinkInfo) {
	for _, l := range links {
		was, known := c.linkUp[l.Host]
		c.linkUp[l.Host] = l.Up
		if !known || was == l.Up {
			continue
		}
		c.mu.Lock()
		if _, on := c.looking[l.Host]; on {
			c.looking[l.Host] = l.Up // and it's looked at once more
			c.mu.Unlock()
			continue
		}
		for agent, t := range c.targets {
			if strings.HasSuffix(agent, "@"+l.Host) {
				c.looking[l.Host] = l.Up
				crash.Go(func() { c.lookAtWay(l.Host, t) })
				break
			}
		}
		c.mu.Unlock()
	}
}

func (c *Core) lookAtWay(host string, t cli.Target) {
	for {
		c.mu.Lock()
		up := c.looking[host]
		c.mu.Unlock()
		ctx, cancel := c.call(20 * time.Second)
		_ = c.gui.CheckWay(ctx, t) // its terminals say how it goes
		cancel()
		if up {
			c.emit(HostBack{host})
		}
		c.mu.Lock()
		same := c.looking[host] == up
		if same {
			delete(c.looking, host)
		}
		c.mu.Unlock()
		if same || c.ctx.Err() != nil {
			return
		}
	}
}

func (c *Core) target(agent string) (cli.Target, error) {
	c.mu.Lock()
	t, ok := c.targets[agent]
	c.mu.Unlock()
	if !ok {
		return t, fmt.Errorf("%s isn't open", agent)
	}
	return t, nil
}

// forget drops an agent's session (it's stopping): its terminals end by
// themselves when the windows close.
func (c *Core) forget(agent string) {
	c.mu.Lock()
	delete(c.targets, agent)
	c.mu.Unlock()
}
