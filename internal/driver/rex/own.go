package rex

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/sys"
)

// Own keeps a Rex server running at its driver's address: the home's own
// (rexhome), with its state and config under the home, or one named by -S
// (Rex's own defaults then, and only started, never restarted).
//
// It starts the server with `rex -S <addr> server start --state-dir …
// --config …`: Rex runs `rex server run --listen <addr> …` detached from
// the daemon, so the server, and every agent in it, outlives daemon
// restarts and app updates, and Rex gives it the login environment and the
// size-limited log a persistent server has. Run checks it every Every and
// starts it again when it stops answering, with a growing pause between
// tries; Rex restores the saved sessions from the state dir, and the
// broker relaunches each harness the restart ended (server_restarted).
type Own struct {
	d        *Driver
	home     string
	stateDir string
	config   string
	own      bool
	// Log, if set, says each start.
	Log *slog.Logger
	// App is the app macOS judges what this daemon starts by
	// (macperm.App): written down when it starts the server, which keeps
	// answering to it after this daemon is gone.
	App string
	// Other, if set, is asked when this server can't be started, or isn't
	// reached though it runs: it has the driver's rex be another version, or
	// a sound copy, and says whether it did. Ran hears the version of each
	// server that's started.
	Other func(ctx context.Context, why error) bool
	Ran   func(version string)
	// Program, if set, is where the rex of a version is ("": not here).
	Program func(version string) string
	// Every is how often Run checks (default 5 s); Grace how long a server
	// that runs but doesn't answer gets before it's stopped and started
	// again (default 30 s: a large state dir takes a while to restore).
	Every, Grace time.Duration
	// alive, ours and kill find and stop a server process (tests swap
	// them): ours says its command line names this state dir. works is why
	// the driver's rex doesn't run at all.
	alive func(pid int) bool
	ours  func(pid int, stateDir string) bool
	kill  func(pid int) error
	works func(ctx context.Context) error
	now   func() time.Time

	mu       sync.Mutex
	info     rexhome.Info
	downAt   time.Time // when it was first seen not answering
	backoff  time.Duration
	nextTry  time.Time
	started  bool // this daemon started it, or saw it up (a later start is a restart)
	poke     chan struct{}
	starting chan struct{} // holds the one Ensure that starts it
	notified func(rexhome.Info)
}

// Own is the supervisor of this driver's server. home names agentyard's
// home: its own server (rexhome.Own) gets the home's state dir and
// config; another address gets Rex's defaults.
func (d *Driver) Own(home string) *Own {
	o := &Own{d: d, home: home, alive: processAlive, ours: processOurs, kill: processKill, now: time.Now, poke: make(chan struct{}, 1), starting: make(chan struct{}, 1)}
	o.works = func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, statusTimeout)
		defer cancel()
		_, err := d.run.Run(ctx, []string{"version"}, nil)
		return err
	}
	if rexhome.Own(home, d.server) {
		o.own, o.stateDir, o.config = true, rexhome.StateDir(home), rexhome.ConfigFile(home)
		d.mu.Lock()
		d.sup = o // its StartServer and event stream use this one
		d.mu.Unlock()
	}
	o.info = rexhome.Info{Addr: d.server, Own: o.own, StateDir: o.stateDir, Config: o.config}
	return o
}

// Supervised reports whether Run keeps the server running (the home's
// own server; one named by -S is only started).
func (o *Own) Supervised() bool { return o.own }

// StartServer is Ensure (driver.ServerStarter).
func (o *Own) StartServer(ctx context.Context) (bool, error) { return o.Ensure(ctx) }

// Ensure starts the server if none answers, and says whether it did. A
// server process of this state dir that runs without answering is left
// for Grace (it may be restoring), then stopped and replaced. One that can't
// be started, or reached, with the driver's rex is tried with Other's once.
func (o *Own) Ensure(ctx context.Context) (bool, error) {
	if st, err := o.status(ctx); err == nil {
		o.up(st)
		o.foundApp(st.PID)
		return false, nil
	}
	if !o.d.localServer() {
		err := fmt.Errorf("no Rex server answers at %s; agentyard starts only a local one", o.d.server)
		o.down(err)
		return false, err
	}
	// One start at a time: a second asked for meanwhile would end the server
	// the first has just started, which doesn't answer yet.
	select {
	case o.starting <- struct{}{}:
		defer func() { <-o.starting }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	started, err := o.start(ctx)
	if err != nil && ctx.Err() == nil && o.own && o.Other != nil && !errors.Is(err, errWait) && o.Other(ctx, err) {
		started, err = o.start(ctx)
	}
	return started, err
}

// errWait: the server runs and may answer yet.
var errWait = errors.New("doesn't answer")

// start is Ensure with the driver's rex as it is. One runs at a time.
func (o *Own) start(ctx context.Context) (bool, error) {
	if st, err := o.status(ctx); err == nil {
		o.up(st)
		o.foundApp(st.PID)
		return false, nil
	}
	if o.own {
		if err := rexhome.Check(o.home); err != nil {
			o.down(err)
			return false, err
		}
		if err := rexhome.WriteConfig(o.home); err != nil {
			o.down(err)
			return false, fmt.Errorf("writing %s: %w", rexhome.ConfigFile(o.home), err)
		}
		if err := o.clearHung(ctx); err != nil {
			o.down(err)
			return false, err
		}
	}
	var started struct {
		PID     int    `json:"pid"`
		Log     string `json:"log_path"`
		Version string `json:"rex_version"`
		Started bool   `json:"started"`
	}
	if _, real := o.d.run.(execRunner); real && startRun != nil && o.own {
		// Windows: agentyard starts rex server run itself, with a hidden
		// console (own_windows.go).
		pid, log, err := startRun(o)
		if err != nil {
			err = fmt.Errorf("starting the Rex server at %s (rex server run): %w", o.d.server, err)
			o.down(err)
			return false, err
		}
		started.PID, started.Log = pid, log
	} else {
		args := append(o.d.global(), "server", "start", "--json")
		if o.stateDir != "" {
			args = append(args, "--state-dir", o.stateDir, "--config", o.config)
		}
		sctx, cancel := context.WithTimeoutCause(ctx, startTimeout, fmt.Errorf("it didn't finish in %s", startTimeout))
		out, err := o.d.run.Run(sctx, args, nil)
		if why := context.Cause(sctx); err != nil && why != nil {
			err = why
		}
		cancel()
		if err != nil {
			err = fmt.Errorf("starting the Rex server at %s (rex server start): %w", o.d.server, err)
			o.down(err)
			return false, err
		}
		_ = json.Unmarshal(out, &started)
	}
	st, err := o.waitUp(ctx)
	if err != nil {
		err = fmt.Errorf("rex server start ran, but no server answers at %s: %w", o.d.server, err)
		o.down(err)
		return true, err
	}
	o.mu.Lock()
	restart := o.started
	o.started = true
	if restart {
		o.info.Restarts++
	}
	if started.Log != "" {
		o.info.Log = started.Log
	}
	if started.Version != "" {
		o.info.Version = started.Version
	}
	o.info.App = o.App
	o.mu.Unlock()
	o.up(st)
	if v := o.version(ctx); v != "" && o.Ran != nil {
		o.Ran(v)
	}
	if o.own {
		o.writeInfo(st.PID)
	}
	if o.Log != nil {
		what := "started agentyard's Rex server"
		if restart {
			what = "started agentyard's Rex server again: it had stopped answering"
		}
		if !o.own {
			what = "started the Rex server: none was running"
		}
		o.Log.Info(what, "rex", o.d.server, "pid", st.PID, "state", o.stateDir)
	}
	return true, nil
}

// version asks the server for its own, for Info ("": it doesn't say).
func (o *Own) version(ctx context.Context) string {
	var v struct {
		Version string `json:"rex_version"`
	}
	if o.d.call(ctx, "server.version", map[string]any{}, &v) != nil || v.Version == "" {
		return ""
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.info.Version = v.Version
	return v.Version
}

// Renew stops the home's own server if it runs another version than version
// with nothing in it, no session and no client, which the server itself
// judges. The next Ensure starts it as the driver's rex.
func (o *Own) Renew(ctx context.Context, version string) {
	if !o.own {
		return
	}
	st, err := o.status(ctx)
	if err != nil || st.Sessions > 0 {
		return
	}
	if v := o.version(ctx); v == "" || v == version || o.Stop(ctx, true) != nil {
		return
	}
	for range 50 {
		if st.PID <= 0 || !o.alive(st.PID) || ctx.Err() != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// waitUp is the started server's status, once it answers (it may take a
// moment to listen when agentyard started it itself).
func (o *Own) waitUp(ctx context.Context) (ownStatus, error) {
	var st ownStatus
	var err error
	for i := range 50 {
		if st, err = o.status(ctx); err == nil || ctx.Err() != nil {
			return st, err
		}
		if _, real := o.d.run.(execRunner); !real || startRun == nil {
			return st, err // rex server start returns once it listens
		}
		time.Sleep(time.Duration(min(i+1, 5)) * 40 * time.Millisecond)
	}
	return st, err
}

// StopAll stops agentyard's own server whatever is in it (its sessions
// are saved, as at any stop), and says whether one ran: one that answers
// is asked to stop, one that runs without answering is ended. Never a
// server agentyard doesn't run for this home.
func (o *Own) StopAll(ctx context.Context) (bool, error) {
	if !o.own {
		return false, nil
	}
	pid := o.lastPID()
	if st, err := o.status(ctx); err == nil {
		if st.PID > 0 {
			pid = st.PID
		}
		if err := o.Stop(ctx, false); err != nil {
			return true, err
		}
		for range 50 { // so its files can go right after (Windows keeps a running program's)
			if pid <= 0 || !o.alive(pid) || ctx.Err() != nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		return true, nil
	}
	defer os.Remove(rexhome.InfoFile(o.home))
	if pid <= 0 || !o.alive(pid) || !o.ours(pid, o.stateDir) {
		return false, nil // none runs
	}
	if err := o.kill(pid); err != nil {
		return true, fmt.Errorf("agentyard's Rex server (pid %d) doesn't answer and couldn't be ended: %w", pid, err)
	}
	return true, nil
}

// lastPID is the pid server.json names (0: none).
func (o *Own) lastPID() int {
	var last struct {
		PID int `json:"pid"`
	}
	b, err := os.ReadFile(rexhome.InfoFile(o.home))
	if err != nil || json.Unmarshal(b, &last) != nil {
		return 0
	}
	return last.PID
}

// clearHung stops a server process of this state dir that runs but hasn't
// answered for Grace (pid from the last start's info file). A pid that's
// gone, or another program's now, is nothing to stop: Rex replaces a stale
// socket itself. Every agent is in that server, so a rex that doesn't run
// itself never has it ended, nor one that it isn't the right version for: the
// rex that started it is asked too.
func (o *Own) clearHung(ctx context.Context) error {
	var last struct {
		PID     int    `json:"pid"`
		Version string `json:"version"`
	}
	b, err := os.ReadFile(rexhome.InfoFile(o.home))
	if err != nil || json.Unmarshal(b, &last) != nil || last.PID <= 0 {
		return nil
	}
	if !o.alive(last.PID) || !o.ours(last.PID, o.stateDir) {
		return nil
	}
	if err := o.works(ctx); err != nil {
		return fmt.Errorf("agentyard's Rex server (pid %d) runs, but the rex that asks it doesn't: %w", last.PID, err)
	}
	o.mu.Lock()
	since := o.downAt
	o.mu.Unlock()
	if since.IsZero() || o.now().Sub(since) < o.grace() {
		return fmt.Errorf("agentyard's Rex server (pid %d) runs but %w at %s yet", last.PID, errWait, o.d.server)
	}
	if o.Program != nil {
		if p := o.Program(last.Version); p != "" {
			its := &Own{d: New(WithServer(o.d.server), WithBinary(p))}
			if _, err := its.status(ctx); err == nil {
				return fmt.Errorf("agentyard's Rex server (pid %d) answers its own version's rex (%s), but not the one in use", last.PID, last.Version)
			}
		}
	}
	if err := o.kill(last.PID); err != nil {
		return fmt.Errorf("agentyard's Rex server (pid %d) hasn't answered for %s and couldn't be stopped: %w", last.PID, o.grace(), err)
	}
	if o.Log != nil {
		o.Log.Warn("stopped agentyard's Rex server: it ran but hadn't answered for "+o.grace().String(), "pid", last.PID)
	}
	return nil
}

func (o *Own) grace() time.Duration {
	if o.Grace > 0 {
		return o.Grace
	}
	return 30 * time.Second
}

func (o *Own) every() time.Duration {
	if o.Every > 0 {
		return o.Every
	}
	return 5 * time.Second
}

func (o *Own) writeInfo(pid int) {
	m := map[string]any{"pid": pid, "addr": o.d.server, "started": o.now().UTC()}
	if o.App != "" {
		m["app"] = o.App
	}
	if v := o.Info().Version; v != "" {
		m["version"] = v
	}
	b, _ := json.Marshal(m)
	_ = sys.WriteAtomic(rexhome.InfoFile(o.home), b, 0o600)
}

// foundApp: a server found running answers to the app its starter wrote
// down, if that start was this pid's (server.json).
func (o *Own) foundApp(pid int) {
	if !o.own {
		return
	}
	var last struct {
		PID int    `json:"pid"`
		App string `json:"app"`
	}
	b, err := os.ReadFile(rexhome.InfoFile(o.home))
	o.mu.Lock()
	defer o.mu.Unlock()
	if err == nil && json.Unmarshal(b, &last) == nil && last.PID == pid {
		o.info.App = last.App
	} else {
		o.info.App = ""
	}
}

type ownStatus struct {
	PID      int       `json:"pid"`
	Instance string    `json:"instance_id"`
	Started  time.Time `json:"started_at"`
	Sessions int       `json:"session_count"`
}

func (o *Own) status(ctx context.Context) (ownStatus, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, statusTimeout, fmt.Errorf("rex didn't answer in %s", statusTimeout))
	defer cancel()
	var st ownStatus
	err := o.d.call(ctx, "server.status", map[string]any{}, &st)
	if why := context.Cause(ctx); err != nil && why != nil {
		err = why
	}
	return st, err
}

func (o *Own) up(st ownStatus) {
	o.d.serverBack() // its subscriptions waiting for it look now
	o.mu.Lock()
	defer o.mu.Unlock()
	o.info.Up, o.info.Error, o.started = true, "", true
	o.info.PID, o.info.Instance, o.info.Started, o.info.Sessions = st.PID, st.Instance, st.Started, st.Sessions
	o.downAt, o.backoff, o.nextTry = time.Time{}, 0, time.Time{}
}

func (o *Own) down(err error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.info.Up, o.info.Error = false, err.Error()
	if o.downAt.IsZero() {
		o.downAt = o.now()
	}
}

// Info is the server as last seen (Run refreshes it).
func (o *Own) Info() rexhome.Info {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.info
}

// Poke has Run check now (the event stream saw the server go).
func (o *Own) Poke() {
	select {
	case o.poke <- struct{}{}:
	default:
	}
}

// Run checks the server until ctx ends: its status for Info, and, for the
// home's own server, a start when it stops answering. Starts that fail
// wait 1 s, then twice as long each time, up to a minute.
func (o *Own) Run(ctx context.Context) {
	if o.Info().Version == "" {
		o.version(ctx)
	}
	t := time.NewTicker(o.every())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-o.poke:
		}
		o.Check(ctx)
	}
}

// Check is one of Run's checks.
func (o *Own) Check(ctx context.Context) {
	st, err := o.status(ctx)
	if err == nil {
		o.up(st)
		return
	}
	if ctx.Err() != nil {
		return
	}
	o.down(err)
	if !o.own {
		return
	}
	o.mu.Lock()
	wait := o.now().Before(o.nextTry)
	o.mu.Unlock()
	if wait {
		return
	}
	if _, err := o.Ensure(ctx); err != nil {
		o.mu.Lock()
		o.backoff = min(max(2*o.backoff, time.Second), time.Minute)
		o.nextTry = o.now().Add(o.backoff)
		o.mu.Unlock()
		if o.Log != nil && !strings.Contains(err.Error(), "doesn't answer at") {
			o.Log.Warn("agentyard's Rex server is down and didn't start", "error", err.Error(), "retry_in", o.backoff.String())
		}
	}
}

// Stop stops the server: with ifIdle, only if it holds no session and no
// other client is connected (Rex's server.stop if_idle).
func (o *Own) Stop(ctx context.Context, ifIdle bool) error {
	pid := o.lastPID()
	err := o.d.call(ctx, "server.stop", map[string]any{"if_idle": ifIdle}, nil)
	var e *Error
	if errors.As(err, &e) && e.Code == "conflict" {
		return ErrInUse
	}
	// Another stop got there first (agentyard down's client and its daemon
	// both stop it): one that no longer answers, and isn't running, is
	// stopped.
	if err != nil && ctx.Err() == nil {
		if _, serr := o.status(ctx); serr != nil && (pid <= 0 || !o.alive(pid)) {
			err = nil
		}
	}
	if err == nil && o.own {
		os.Remove(rexhome.InfoFile(o.home)) // nothing of it runs now
	}
	return err
}

// startTimeout is how long rex server start may take; a daemon that starts
// is waited for a little longer.
var startTimeout = 15 * time.Second

// statusTimeout is how long rex may take to say how its server is, so that
// a rex that hangs keeps no daemon from starting, or ending.
var statusTimeout = 20 * time.Second

// ErrInUse: the server holds sessions or clients, so an idle-only stop
// left it running.
var ErrInUse = errors.New("the Rex server is in use")
