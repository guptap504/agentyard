package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/daemon"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
)

// GUI is what the desktop app (desktop/) drives: the ui.Backend, plus what its terminals need: where an agent's windows are,
// and new shells.
type GUI struct {
	b       *uiBackend
	tunnels tunnels // to other machines' Rex servers (tunnel.go)
}

// NewGUI is the GUI's backend. build is the build ID of the agentyard binary
// the daemon runs (the one the app ships with, update.BuildIDOf), so a daemon
// from another build is reported as older.
func NewGUI(env Env, build string) *GUI {
	setup.UsePath(env.dir()) // the app's own terminals find setup's rex too
	b := newUIBackend(env)
	if build != "" {
		b.build = build
	}
	g := &GUI{b: b}
	b.removed = func(host string) {
		ctx, cancel := context.WithTimeout(context.Background(), tunnelWait)
		defer cancel()
		g.tunnels.drop(ctx, host, time.Now())
	}
	return g
}

// SetupNeeded reports whether the first daemon start will set this
// machine up first (download smolvm or Rex), which takes longer.
func (g *GUI) SetupNeeded() bool { return setup.Needed(g.b.env.dir()) }

// Backend is the app's backend: snapshot, events, log, lifecycle, tasks
// and config.
func (g *GUI) Backend() ui.Backend { return g.b }

// Close releases the audit log and ends the tunnels.
func (g *GUI) Close() {
	g.tunnels.close()
	g.b.close()
}

// EnsureDaemon starts the daemon if none runs, and reports whether it did.
// A daemon starts no agents by itself: it only takes back the ones still
// running.
func (g *GUI) EnsureDaemon(ctx context.Context) (started bool, err error) {
	env := g.b.env
	if _, err := env.Dial(ctx, env.dir()); !errors.Is(err, registry.ErrNoDaemon) {
		return false, err
	}
	if env.StartDaemon == nil {
		return false, errors.New("this agentyard can't start a daemon")
	}
	if err := env.StartDaemon(ctx, env.dir(), env.rexServer()); err != nil {
		return false, fmt.Errorf("starting the daemon: %w", err)
	}
	return true, nil
}

// DaemonDied reports whether the daemon ended without tidying up: it runs no
// more, and its pid file is still there. One stopped takes it away.
func (g *GUI) DaemonDied() bool {
	env := g.b.env
	if daemon.Held(env.dir()) { // first: what an ending daemon leaves is there once it's gone
		return false
	}
	_, err := os.Stat(daemon.PIDFile(env.dir()))
	return err == nil && !daemon.WasStopped(env.dir())
}

// Target is where an agent's terminals are: its Rex session, and its
// windows, the agent's own first.
type Target struct {
	Addr      string // the Rex server
	SessionID string
	Session   string
	Agent     string      // the agent's own window, by ID
	Windows   []ui.Window // every window of the session
	Started   bool        // this open started the agent

	host, remote string // on another machine: its name, and Addr there
}

// Open opens the agent's Rex session, starting the agent first if it's
// stopped (the daemon's progress events say how that goes), and says where
// its windows are.
func (g *GUI) Open(ctx context.Context, agent string) (Target, error) {
	lc, src, err := g.b.lc(ctx)
	if err != nil {
		return Target{}, err
	}
	if err := g.b.env.checkOlder(ctx, src, false, agent); err != nil {
		return Target{}, err
	}
	res, err := lc.Open(ctx, agent)
	if err != nil {
		return Target{}, err
	}
	return g.opened(ctx, src, agent, res)
}

// ErrNotRunning is OpenRunning's answer when there's nothing to open.
var ErrNotRunning = errors.New("it isn't running")

// OpenRunning is Open for what opens by itself, with nobody asking: it
// starts neither the agent nor a daemon. Someone may have stopped them a
// moment ago.
func (g *GUI) OpenRunning(ctx context.Context, agent string) (Target, error) {
	src, err := g.b.env.Dial(ctx, g.b.env.dir())
	if errors.Is(err, registry.ErrNoDaemon) {
		return Target{}, ErrNotRunning
	}
	if err != nil {
		return Target{}, err
	}
	open, ok := src.(control.RunningOpener)
	if !ok {
		return Target{}, errors.New("this daemon can't open agents")
	}
	if err := g.b.env.checkOlder(ctx, src, false, agent); err != nil {
		return Target{}, err
	}
	res, err := open.OpenRunning(ctx, agent)
	if err != nil {
		return Target{}, err
	}
	if res.NotRunning {
		return Target{}, ErrNotRunning
	}
	return g.opened(ctx, src, agent, res)
}

func (g *GUI) opened(ctx context.Context, src registry.Source, agent string, res control.OpenResult) (Target, error) {
	t := Target{Addr: res.RexServer, SessionID: res.SessionID, Session: res.Session, Started: res.Started}
	var wins []ui.Window
	var err error
	if res.RemoteHost != "" {
		// Its machine opened it on its own Rex server: reach that over ssh.
		t.host, t.remote = res.RemoteHost, res.RexServer
		var there bool
		if t, wins, there, err = g.through(ctx, t, tunnelWait); !there {
			return Target{}, err
		}
	} else {
		if t.Addr == "" { // an older daemon: its own server
			t.Addr = g.b.env.daemonRex(ctx, src)
		}
		wins, err = g.windows(ctx, t)
	}
	if err != nil {
		return t, err
	}
	t.Windows = wins
	raw := make([]rexattach.Window, len(wins))
	for i, w := range wins {
		raw[i] = rexattach.Window{ID: w.ID, Label: w.Label}
	}
	t.Agent = ownWindow(raw, res)
	return t, nil
}

// rexOn is an address here for host's Rex server, at remote there.
func (g *GUI) rexOn(ctx context.Context, host, remote string) (string, error) {
	m, err := g.b.env.loadMesh()
	if err != nil {
		return "", err
	}
	h := m.Host(host)
	if h == nil || !h.Dials() {
		return "", fmt.Errorf("mesh.yaml has no ssh url for %s", host)
	}
	return g.tunnels.rexTunnel(ctx, g.b.env, *h, remote)
}

// through is t with the way to its machine's server made, unless there is one
// that works, and its windows. One whose server says nothing within wait is
// made again, once. there is false when that failed, with why; else err is
// what the server said.
func (g *GUI) through(ctx context.Context, t Target, wait time.Duration) (_ Target, wins []ui.Window, there bool, err error) {
	for again := false; ; again = true {
		if t.Addr, err = g.rexOn(ctx, t.host, t.remote); err != nil {
			return t, nil, false, err
		}
		at := time.Now()
		look, cancel := ctx, context.CancelFunc(func() {})
		if !again {
			look, cancel = context.WithTimeout(ctx, wait)
		}
		wins, err = g.windows(look, t)
		hung := err != nil && look.Err() != nil && ctx.Err() == nil
		cancel()
		if err != nil && ctx.Err() != nil { // nobody knows whether the server is there
			return t, nil, false, ctx.Err()
		}
		if !hung {
			return t, wins, true, err
		}
		g.tunnels.drop(ctx, t.host, at)
	}
}

// Reach is t with a server that can be reached: the way to another machine's
// ends with the connection, and is made again.
func (g *GUI) Reach(ctx context.Context, t Target) (Target, error) {
	if t.host == "" {
		return t, nil
	}
	t, _, there, err := g.through(ctx, t, tunnelWait)
	if there {
		return t, nil // what the server says of the session, attaching hears too
	}
	return t, err
}

// CheckWay is Reach when the machine's link has just gone down, or is back:
// a way there that doesn't answer soon is a dead one, and ends with the
// terminals on it, which then try again.
func (g *GUI) CheckWay(ctx context.Context, t Target) error {
	if t.host == "" {
		return nil
	}
	_, _, there, err := g.through(ctx, t, recheckWait)
	if there {
		return nil
	}
	return err
}

// SignInTarget is where a sign-in's terminal is: here, or on the machine it
// runs on, over ssh.
func (g *GUI) SignInTarget(ctx context.Context, r control.SignInRun) (Target, error) {
	addr := r.RexServer
	if r.Host != "" {
		var err error
		if addr, err = g.rexOn(ctx, r.Host, r.RexServer); err != nil {
			return Target{}, err
		}
	}
	return Target{Addr: addr, SessionID: r.SessionID, Session: r.Session, Agent: r.Window}, nil
}

// ShellsTarget is where a machine's own shells are: here, or on that machine,
// over ssh.
func (g *GUI) ShellsTarget(ctx context.Context, r control.MachineShells) (Target, error) {
	return g.Reach(ctx, ShellsWay(r))
}

// ShellsWay is ShellsTarget without going there: for CheckWay.
func ShellsWay(r control.MachineShells) Target {
	t := Target{Addr: r.RexServer, SessionID: r.SessionID, Session: r.Session}
	if r.Host != "" {
		t.host, t.remote = r.Host, r.RexServer
	}
	return t
}

// CloseWindow closes one of the session's windows, a shell's or another
// tab's, ending what runs in it. The agent's own window isn't one: closing
// it would stop the agent (agentyard stop does that, saying so).
func (g *GUI) CloseWindow(ctx context.Context, t Target, window string) error {
	if window == t.Agent {
		return errors.New("that's the agent's own window: stop the agent instead")
	}
	return rexattach.CloseWindow(ctx, rexattach.LookOptions{Addr: t.Addr, SessionID: t.SessionID, Session: t.Session, Window: window, Version: Version})
}

// Windows lists the session's windows again (after a shell opened or a
// window closed).
func (g *GUI) Windows(ctx context.Context, t Target) ([]ui.Window, error) { return g.windows(ctx, t) }

func (g *GUI) windows(ctx context.Context, t Target) ([]ui.Window, error) {
	look := rexattach.Look
	if g.b.env.Look != nil {
		look = g.b.env.Look
	}
	p, err := look(ctx, rexattach.LookOptions{Addr: t.Addr, SessionID: t.SessionID, Session: t.Session, Version: Version})
	if err != nil {
		return nil, err
	}
	out := make([]ui.Window, 0, len(p.Windows))
	for _, w := range p.Windows {
		out = append(out, ui.Window{ID: w.ID, Label: w.Label, Active: w.Active})
	}
	return out, nil
}

// Shell opens a new shell window in the agent's VM (as agentyard shell
// --no-focus does) and returns its ID.
func (g *GUI) Shell(ctx context.Context, agent string) (string, error) {
	src, err := g.b.src(ctx)
	if err != nil {
		return "", err
	}
	n := attachNav{src: src}
	id, err := n.openShell(ctx, agent)
	if err != nil && errors.Is(ctx.Err(), context.Canceled) {
		return "", ctx.Err()
	}
	return id, err
}
