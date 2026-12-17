// Package daemon is `smolmesh daemon`: one per host, in the foreground. It
// wires the broker to the real drivers (smolvm, Rex, the template builder,
// the Claude adapter), serves the agent sockets and the control socket,
// keeps the reused host login's token file fresh, and holds a pid lock in
// the smolmesh home.
//
// Shutting the daemon down leaves every agent running: smolmesh never
// stops an agent on its own (§2). Only `smolmesh stop`, `down` or closing
// the agent's window does.
package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/smolmesh/smolmesh/internal/audit"
	"github.com/smolmesh/smolmesh/internal/broker"
	"github.com/smolmesh/smolmesh/internal/config"
	"github.com/smolmesh/smolmesh/internal/control"
	"github.com/smolmesh/smolmesh/internal/creds"
	"github.com/smolmesh/smolmesh/internal/driver/rex"
	"github.com/smolmesh/smolmesh/internal/driver/smolvm"
	"github.com/smolmesh/smolmesh/internal/harness/claude"
	"github.com/smolmesh/smolmesh/internal/logx"
	"github.com/smolmesh/smolmesh/internal/progress"
	"github.com/smolmesh/smolmesh/internal/registry"
	"github.com/smolmesh/smolmesh/internal/spec"
	"github.com/smolmesh/smolmesh/internal/state"
	"github.com/smolmesh/smolmesh/internal/template"
)

// EnvRexServer names the Rex server (rex -S) when no flag does.
const EnvRexServer = "SMOLMESH_REX_SERVER"

// Options configure a daemon.
type Options struct {
	Dir       string // the smolmesh home
	UserHome  string
	RexServer string // rex -S address; "" is the user's default server
	TZ        string
	Getenv    func(string) string
	Log       io.Writer
	// LogTTY says Log is a terminal (`smolmesh daemon` in the
	// foreground): readable text, coloured if LogColor. Otherwise the log
	// is JSON Lines. $SMOLMESH_LOG_LEVEL=debug adds template build output.
	LogTTY   bool
	LogColor bool
	// GuestBinary is the linux/arm64 smolmesh mounted into every VM. ""
	// looks for linux-arm64/smolmesh beside this executable.
	GuestBinary string
}

// PIDFile holds the running daemon's pid, under an flock.
func PIDFile(dir string) string { return filepath.Join(dir, "smolmeshd.pid") }

// LogFile is where an autostarted daemon logs.
func LogFile(dir string) string { return filepath.Join(dir, "smolmeshd.log") }

// AuditFile is the audit and state database.
func AuditFile(dir string) string { return filepath.Join(dir, "audit.db") }

// Daemon is a running daemon: control.Daemon plus control.Lifecycle.
type Daemon struct {
	*broker.Broker
	o       Options
	log     *slog.Logger
	hub     *progress.Hub
	mesh    *config.Mesh
	specs   []*spec.Spec
	rex     *rexCLI
	started time.Time
	quit    context.CancelFunc

	mu      sync.Mutex
	login   time.Time
	notice  string
	lastErr string
}

// Run runs the daemon until ctx ends or a client asks it to stop.
func Run(ctx context.Context, o Options) error {
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if o.Log == nil {
		o.Log = os.Stderr
	}
	if o.RexServer == "" {
		o.RexServer = o.Getenv(EnvRexServer)
	}
	lg := logx.New(o.Log, logx.Options{TTY: o.LogTTY, Color: o.LogColor, Level: logx.ParseLevel(o.Getenv(logx.EnvLevel))})
	hub := &progress.Hub{Log: lg}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockPID(o.Dir)
	if err != nil {
		return err
	}
	defer unlock()

	mesh, err := config.LoadMesh(config.MeshFile(o.Dir), o.UserHome)
	if err != nil {
		return err
	}
	for _, w := range mesh.Warnings {
		lg.Warn("mesh.yaml: " + w)
	}
	specs, err := spec.ResolveAll(mesh)
	if err != nil {
		return err
	}
	if err := installGuest(o); err != nil {
		return fmt.Errorf("guest binary: %w", err)
	}

	db, err := audit.Open(AuditFile(o.Dir))
	if err != nil {
		return err
	}
	defer db.Close()
	q := audit.NewQueue(db)
	defer q.Close()

	vm := smolvm.New(o.Dir)
	var rexOpts []rex.Option
	if o.RexServer != "" {
		rexOpts = append(rexOpts, rex.WithServer(o.RexServer))
	}
	src := creds.FromEnv(o.Getenv, creds.HostRunner)
	b, err := broker.New(broker.Config{
		Dir: o.Dir, Mesh: mesh, TZ: o.TZ,
		VM: vm, Rex: rex.New(rexOpts...), Templates: &template.Builder{VM: vm},
		Harness: &claude.Renderer{VM: vm, Home: o.Dir, Creds: &creds.Projector{Home: o.Dir, Claude: src}},
		Audit:   q, Store: q, Progress: hub,
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d := &Daemon{Broker: b, o: o, log: lg, hub: hub, mesh: mesh, specs: specs, rex: &rexCLI{server: o.RexServer}, started: time.Now(), quit: cancel}

	// Agent sockets first, so guests replaying spooled hooks find them.
	if err := b.ListenAgents(ctx); err != nil {
		return err
	}
	if err := b.Start(); err != nil {
		return err
	}
	defer b.Close()
	stopLog := b.Subscribe(d.logChange)
	defer stopLog()

	sock := control.SocketPath(o.Dir)
	_ = os.Remove(sock) // ours: we hold the pid lock
	ln, err := net.Listen("unix", sock)
	if err != nil {
		return fmt.Errorf("control socket: %w", err)
	}
	_ = os.Chmod(sock, 0o600)
	defer os.Remove(sock)
	go control.Serve(ctx, ln, d)

	if needsLogin(specs) {
		go d.refresh(ctx, &creds.Refresher{Source: src, Home: o.Dir})
	}
	lg.Info("running", "pid", os.Getpid(), "home", o.Dir, "rex", orDefault(o.RexServer), "agents", len(d.local()))
	<-ctx.Done()
	lg.Info("shutting down; agents keep running")
	return nil
}

func orDefault(s string) string {
	if s == "" {
		return "(default server)"
	}
	return s
}

// lockPID takes the pid file's flock, so one daemon runs per home.
func lockPID(dir string) (func(), error) {
	f, err := os.OpenFile(PIDFile(dir), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := flock(f); err != nil {
		b, _ := os.ReadFile(PIDFile(dir))
		f.Close()
		return nil, fmt.Errorf("a smolmesh daemon is already running for %s (pid %s)", dir, string(b))
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(fmt.Sprint(os.Getpid())), 0)
	return func() {
		os.Remove(PIDFile(dir))
		f.Close() // releases the lock
	}, nil
}

// installGuest copies the linux/arm64 guest binary to <home>/guest, the
// dir every VM mounts read-only at /opt/smolmesh, when it differs.
func installGuest(o Options) error {
	src := o.GuestBinary
	if src == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		src = filepath.Join(filepath.Dir(exe), "linux-arm64", "smolmesh")
	}
	want, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("%w (build it with make guest)", err)
	}
	dst := filepath.Join(o.Dir, "guest", "smolmesh")
	if have, err := os.ReadFile(dst); err == nil && slices.Equal(have, want) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".new"
	if err := os.WriteFile(tmp, want, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func needsLogin(specs []*spec.Spec) bool {
	for _, s := range specs {
		if s.Local() && s.Harness == "claude" && s.Auth.Mode == spec.AuthReuse {
			return true
		}
	}
	return false
}

// refresh keeps the projected token fresh (§6) and, when nothing has
// refreshed the host login, asks the user to run the host harness once
// (§11 decision 6). It never refreshes the host login itself.
func (d *Daemon) refresh(ctx context.Context, r *creds.Refresher) {
	for {
		st, err := r.Check(ctx)
		notice := ""
		switch {
		case err != nil:
			d.log.Warn("credentials check failed", "error", err.Error())
		case st.LoginEnding:
			notice = fmt.Sprintf("the host Claude login ends at %s: log in to claude on the host again", st.LoginEnds.Format("Jan 2 15:04"))
		case st.Stale:
			notice = fmt.Sprintf("the host Claude login expires at %s and nothing has refreshed it: run claude on the host once", st.Expires.Format("15:04"))
		}
		d.mu.Lock()
		changed := notice != d.notice
		d.login, d.notice = st.Expires, notice
		if err != nil {
			d.lastErr = err.Error()
		} else {
			d.lastErr = ""
		}
		d.mu.Unlock()
		if changed {
			if notice != "" {
				d.log.Warn("notice: " + notice)
			}
			d.SetNotice(notice)
		}
		wait := 5 * time.Minute
		if err == nil && !st.Stale && !st.Expires.IsZero() {
			wait = max(time.Until(st.Expires)-30*time.Minute, time.Minute)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

func (d *Daemon) logChange(addr string, l registry.Live) {
	attrs := []any{"agent", addr, "state", string(l.State)}
	if l.StateReason != "" {
		attrs = append(attrs, "reason", string(l.StateReason))
	}
	if l.Task != nil {
		attrs = append(attrs, "task", *l.Task)
	}
	if in := l.Inbox; in != nil && in.Total() > 0 {
		attrs = append(attrs, "inbox", in.Total())
	}
	d.log.Info("state "+string(l.State), attrs...)
}

// SubscribeEvents streams the agents' progress events (none named: every
// agent's) until cancel (control.Progress).
func (d *Daemon) SubscribeEvents(agents []string) (<-chan progress.Event, func()) {
	if d.hub == nil {
		d.hub = &progress.Hub{}
	}
	return d.hub.Subscribe(agents)
}

// --- control.Lifecycle ---

var _ control.Lifecycle = (*Daemon)(nil)

func (d *Daemon) local() []*spec.Spec {
	var out []*spec.Spec
	for _, s := range d.specs {
		if s.Local() {
			out = append(out, s)
		}
	}
	return out
}

func (d *Daemon) specOf(addr string) (*spec.Spec, error) {
	for _, s := range d.local() {
		if s.Address() == addr {
			return s, nil
		}
	}
	return nil, fmt.Errorf("no local agent %q in %s", addr, d.mesh.File)
}

// Info describes the daemon (smolmesh status).
func (d *Daemon) Info() control.DaemonInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return control.DaemonInfo{PID: os.Getpid(), Started: d.started, Rex: d.o.RexServer, Login: d.login, Notice: d.notice, LastError: d.lastErr}
}

func (d *Daemon) stateOf(ctx context.Context, addr string) state.State {
	live, _ := d.Live(ctx)
	return live[addr].State
}

// Up starts agents: the named ones, or every resident one.
func (d *Daemon) Up(ctx context.Context, agents []string) (map[string]string, error) {
	if len(agents) == 0 {
		for _, s := range d.local() {
			if s.Lifecycle == "resident" {
				agents = append(agents, s.Address())
			}
		}
	}
	out := map[string]string{}
	for _, a := range agents {
		if _, err := d.specOf(a); err != nil {
			return out, err
		}
		if st := d.stateOf(ctx, a); st != state.Stopped {
			out[a] = "already " + string(st)
			continue
		}
		if err := d.Broker.Up(a); err != nil {
			return out, err
		}
		d.log.Info("up requested", "agent", a)
		out[a] = "starting"
	}
	return out, nil
}

// Down stops every local agent, then the daemon.
func (d *Daemon) Down(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	live, _ := d.Live(ctx)
	for _, s := range d.local() {
		if live[s.Address()].State == state.Stopped {
			out[s.Address()] = "stopped already"
		} else {
			out[s.Address()] = "stopped"
		}
	}
	err := d.Broker.Down()
	d.log.Info("down", "agents", out)
	go func() { time.Sleep(200 * time.Millisecond); d.quit() }() // after the answer
	return out, err
}

func (d *Daemon) Stop(ctx context.Context, agent string) error {
	if _, err := d.specOf(agent); err != nil {
		return err
	}
	d.log.Info("stop requested", "agent", agent)
	return d.Broker.Stop(agent)
}

func (d *Daemon) Restart(ctx context.Context, agent string) error {
	if _, err := d.specOf(agent); err != nil {
		return err
	}
	d.log.Info("restart requested", "agent", agent)
	return d.Broker.Restart(agent)
}

func (d *Daemon) Shutdown() {
	go func() { time.Sleep(200 * time.Millisecond); d.quit() }()
}

// Open starts the agent if it's stopped, waits for its Rex block, and adds
// the spec's other windows that the session lacks. A start that fails
// fails the open (it is retried in the background).
func (d *Daemon) Open(ctx context.Context, agent string) (control.OpenResult, error) {
	s, err := d.specOf(agent)
	if err != nil {
		return control.OpenResult{}, err
	}
	started := false
	n0, _, _ := d.SpawnAttempt(agent)
	if d.stateOf(ctx, agent) == state.Stopped {
		if err := d.Broker.UpFor(agent, progress.OpOpen); err != nil {
			return control.OpenResult{}, err
		}
		d.log.Info("open: starting it", "agent", agent)
		started = true
	}
	// A cold start may build the template first (about a minute).
	deadline := time.Now().Add(5 * time.Minute)
	for {
		if blk, ok := d.AgentBlock(agent); ok && blk.ID != "" {
			wins, err := d.rex.windows(ctx, blk.SessionID)
			if err != nil {
				return control.OpenResult{}, err
			}
			for _, w := range s.Windows {
				if slices.Contains(wins, w.Name) {
					continue
				}
				if err := d.rex.newWindow(ctx, blk.SessionID, w.Name, s.Path, w.Command); err != nil {
					return control.OpenResult{}, err
				}
				wins = append(wins, w.Name)
			}
			if i := slices.Index(wins, "agent"); i > 0 {
				wins = append(append([]string{"agent"}, wins[:i]...), wins[i+1:]...)
			}
			return control.OpenResult{Session: s.RexSession(), SessionID: blk.SessionID, Windows: wins, Started: started}, nil
		}
		if n, spawning, failure := d.SpawnAttempt(agent); started && n > n0 && !spawning && failure != "" {
			return control.OpenResult{}, fmt.Errorf("%s: %s (it tries again in 30 s; smolmesh log --agent %s)", agent, failure, agent)
		}
		if time.Now().After(deadline) {
			return control.OpenResult{}, errors.New(agent + " didn't start within 5 minutes; see smolmesh log --agent " + agent)
		}
		select {
		case <-ctx.Done():
			return control.OpenResult{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}
