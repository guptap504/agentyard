// Package core is agentyard's desktop app without its screen: the mesh as
// it is now, the agents and their windows, tasks, settings, machines,
// files, git, canvas, ports, updates and Mac permissions. It reuses
// internal/cli's and internal/ui's backend, as the CLI does.
//
// Every method here may block (the daemon, ssh, a download), so none may be
// called on the UI goroutine: features call them through desktop/ui/app's
// Do, Load and Go. The exceptions say "from memory".
//
// What happens by itself comes as typed events (events.go).
//
// The structs it returns are shared with other callers: don't change them.
package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/store"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/update"
)

// Sessions is what the app's terminals need of the backend: *cli.GUI, or a
// test's.
type Sessions interface {
	// SetupNeeded: the first daemon start sets this machine up first.
	SetupNeeded() bool
	EnsureDaemon(ctx context.Context) (started bool, err error)
	// DaemonDied: none runs, and the last didn't end by itself or by being
	// asked to.
	DaemonDied() bool
	Open(ctx context.Context, agent string) (cli.Target, error)
	// OpenRunning starts nothing: cli.ErrNotRunning.
	OpenRunning(ctx context.Context, agent string) (cli.Target, error)
	Windows(ctx context.Context, t cli.Target) ([]ui.Window, error)
	// Reach makes the way to another machine again, if it's gone.
	Reach(ctx context.Context, t cli.Target) (cli.Target, error)
	// CheckWay does so when the machine's link went down or came back: one
	// that doesn't answer is ended, with the terminals on it.
	CheckWay(ctx context.Context, t cli.Target) error
	SignInTarget(ctx context.Context, r control.SignInRun) (cli.Target, error)
	// ShellsTarget is where a machine's own shells are.
	ShellsTarget(ctx context.Context, r control.MachineShells) (cli.Target, error)
	CloseWindow(ctx context.Context, t cli.Target, window string) error
	Shell(ctx context.Context, agent string) (string, error)
	Close()
}

// Options make a Core.
type Options struct {
	Backend  ui.Backend
	Sessions Sessions
	System   native.System
	CLIPath  string // the agentyard binary the app drives
	CLIBuild string
	// Version is this app's ("": the one it was built as).
	Version string
	// StateDir is where the app keeps its own choices (prefs.go).
	StateDir string
	// BrowserDir is where the browser pane keeps its tabs, history and
	// sign-ins ("": browser in StateDir).
	BrowserDir string
	// Quit ends the app, once agentyard stopped. It's called off the UI
	// goroutine.
	Quit func()
	// Clock is the time awake.go waits by (nil: the real one).
	Clock Clock
}

// Core is the app. New makes one, Run starts it.
type Core struct {
	opts   Options
	b      ui.Backend
	gui    Sessions
	sys    native.System
	ctx    context.Context
	cancel context.CancelFunc
	next   atomic.Int64
	subs   subscribers
	prefs  prefs
	wake   chan struct{} // the poll and the event stream try again now
	retry  chan struct{}
	front  atomic.Bool

	clock Clock
	every timing
	awake awake

	refreshing sync.Mutex      // one read of the mesh at a time, so events keep their order
	linkUp     map[string]bool // by host, as last read; guarded by refreshing

	mu      sync.Mutex
	targets map[string]cli.Target    // open agents' sessions, by agent
	shells  map[string]MachineShells // the machines' own, by host, as last heard
	looking map[string]bool          // the hosts whose terminals' way is looked at, and whether they're up by now (lookAtWays)
	plans   map[string]ui.AddPlan
	marked  map[[2]string]bool // the files (agent, path) read with a byte order mark
	// The search of a project's files under way (FileSearch), and this
	// app's name for its searches, which the daemon ends one another by.
	search   *context.CancelFunc
	searches string
	snap     Snapshot
	snapKey  string
	states   map[string]state.State // each agent's last state
	unseen   map[string]bool
	held     map[string]bool // tasks already announced as held
	fixing   map[string]bool // tasks from a failed check that isn't settled
	viewing  string          // the agent on screen

	// The daemon's start at launch (autostart): under way, or why it failed.
	daemonStarting bool
	daemonStartErr string
	daemonSetup    string // setup's current step, while it runs first
	// The daemon's start after it died (revive), and when those were.
	reviving  bool
	hadDaemon bool // one has run since the app opened, or since it was given up
	revived   []time.Time
	// stopping is set while StopAgentyard runs: nothing asked for then may
	// start a daemon (an agent still shown as running, say).
	stopping atomic.Bool
	stopWait context.CancelFunc // ends the wait for it (StopWaiting)

	upd     updater
	started chan struct{} // closed when the launch's daemon start is done
}

// timing is how often the app looks (tests change it before Run).
type timing struct {
	pollFront, pollBehind time.Duration // the mesh, with the app in front, and behind
	eventsRetry           time.Duration // subscribing again to the daemon's events
	macPoll               time.Duration // the daemon's answer, while a permission guide shows
	// A project's folder is taken to have changed every watchPoll where
	// nothing can watch it, and a watch is tried again after watchRetry.
	watchPoll, watchRetry time.Duration
}

// New is an app that has read nothing yet: Run starts it.
func New(o Options) *Core {
	ctx, cancel := context.WithCancel(context.Background())
	if o.Quit == nil {
		o.Quit = func() {}
	}
	if o.Version == "" {
		o.Version = cli.Version
	}
	c := &Core{
		opts: o, b: o.Backend, gui: o.Sessions, sys: o.System, ctx: ctx, cancel: cancel,
		targets: map[string]cli.Target{}, shells: map[string]MachineShells{}, looking: map[string]bool{}, linkUp: map[string]bool{}, plans: map[string]ui.AddPlan{},
		states: map[string]state.State{}, unseen: map[string]bool{}, held: map[string]bool{},
		wake: make(chan struct{}, 1), retry: make(chan struct{}, 1), started: make(chan struct{}),
	}
	c.every = timing{time.Second, 3 * time.Second, 2 * time.Second, 2 * time.Second, 2500 * time.Millisecond, time.Minute}
	c.front.Store(true)
	c.prefs.open(o.StateDir)
	c.awake.mode, c.awake.lid = Pref(c, "keep-awake", AwakeOff), Pref(c, "keep-awake-lid", false)
	c.awake.told = c.awake.now()
	if c.clock = o.Clock; c.clock == nil {
		c.clock = realClock{}
	}
	c.upd.info.Current = o.Version
	c.upd.info.Store = o.System != nil && o.System.StoreUpdates()
	return c
}

// NewHost is this machine's app: the agentyard beside it and its home
// ($AGENTYARD_HOME, else ~/.agentyard).
func NewHost(sys native.System, stateDir string, quit func()) (*Core, error) {
	path, err := findCLI()
	if err != nil {
		return nil, err
	}
	if home, err := os.UserHomeDir(); err == nil {
		if path, err = store.Command(path, home); err != nil {
			return nil, err
		}
	}
	build := update.BuildIDOf(path)
	g := cli.NewGUI(cli.HostEnv(path, os.Stdin, os.Stdout, os.Stderr), build)
	return New(Options{Backend: g.Backend(), Sessions: g, System: sys, CLIPath: path, CLIBuild: build,
		StateDir: stateDir, BrowserDir: browserDir(stateDir), Quit: quit}), nil
}

// browserDir is in agentyard's home, with the rest of its data: it stays and
// goes with that, where the app's own folder goes with the app. 0.10.0 had it
// there, so what that kept is moved, but only to the home everyone has: one
// that AGENTYARD_HOME names may be a try. An app with a folder of its own is a
// second copy, which can't share an engine's files.
func browserDir(stateDir string) string {
	old := filepath.Join(stateDir, "browser")
	user, err := os.UserHomeDir()
	if err != nil || os.Getenv("AGENTYARD_APP_DIR") != "" {
		return old
	}
	home := config.Dir(os.Getenv, user)
	if os.Getenv("AGENTYARD_HOME") != "" {
		return filepath.Join(home, "browser")
	}
	return movedTo(home, old)
}

// movedTo is the browser's folder in home, with what old has moved there; old
// if it can't be moved.
func movedTo(home, old string) string {
	dir := filepath.Join(home, "browser")
	if _, err := os.Lstat(dir); err == nil {
		return dir
	}
	if _, err := os.Lstat(old); err != nil {
		return dir
	}
	if os.MkdirAll(home, 0o700) != nil || os.Rename(old, dir) != nil {
		return old
	}
	return dir
}

// findCLI is the agentyard binary the app drives (it starts the daemon with
// it): $AGENTYARD_BIN, else the one shipped beside the app's own binary (in
// the .app, Contents/MacOS), else the repo's bin/ in development, else
// agentyard on PATH.
func findCLI() (string, error) {
	if p := os.Getenv("AGENTYARD_BIN"); p != "" {
		return p, nil
	}
	name := "agentyard"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if exe, err := os.Executable(); err == nil {
		dir := filepath.Dir(exe)
		for _, p := range []string{filepath.Join(dir, name), filepath.Join(dir, "..", "..", "bin", name)} {
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return filepath.Abs(p)
			}
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	return "", errors.New("can't find the agentyard command: install it, or set AGENTYARD_BIN to its path")
}

// Run starts the daemon if none runs, and what pushes the events. It
// returns at once. The system has to be up (mygo.App.WhenReady).
func (c *Core) Run() {
	c.updateStart()
	c.changeAwake(func(*awake) {}) // "always" holds from the start
	off := c.sys.OnWake(func() { c.Wake(); c.awakeAgain() })
	context.AfterFunc(c.ctx, func() { crash.Run(off) })
	crash.Go(c.autostart)
	crash.Go(c.linkCommand)
	go crash.Keep(c.ctx, c.pollSnapshots)
	go crash.Keep(c.ctx, c.followProgress)
}

// Close ends the app's side of everything. It stops no agent and no daemon.
func (c *Core) Close() {
	c.cancel()
	c.closeAwake()
	if c.gui != nil {
		c.gui.Close()
	}
}

// Context ends with the app.
func (c *Core) Context() context.Context { return c.ctx }

// System is the operating system the app runs on.
func (c *Core) System() native.System { return c.sys }

// Wake looks at everything again now: the machine woke up, its network came
// back, or the app came to the front. It returns at once.
func (c *Core) Wake() {
	kick(c.wake)
	kick(c.retry)
}

func kick(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// SetFront says whether the app's window shows and is in front: behind, the
// mesh is read less often, so an app out of sight costs next to nothing. It
// answers from memory.
func (c *Core) SetFront(on bool) {
	if !c.front.Swap(on) && on {
		c.Wake()
	}
}

// Front is what SetFront last said.
func (c *Core) Front() bool { return c.front.Load() }

// autostart starts the daemon when the app opens and none runs, as the CLI
// does for any command that needs one. The daemon starts no agents by
// itself; it takes back the ones still running.
func (c *Core) autostart() {
	defer close(c.started)
	c.mu.Lock()
	c.daemonStarting, c.daemonStartErr = true, ""
	c.mu.Unlock()
	limit := time.Minute
	if c.gui.SetupNeeded() {
		limit = 15 * time.Minute // the first start downloads smolvm and Rex
	}
	ctx, cancel := context.WithTimeout(c.ctx, limit)
	defer cancel()
	// The steps (and a download's bytes, as they arrive) go out as
	// Progress; a new step also in the snapshot.
	ctx = progress.With(ctx, c.setupReporter(func(msg string) {
		c.mu.Lock()
		c.daemonSetup = msg
		c.mu.Unlock()
		c.forceRefresh()
	}))
	err := crash.Do(func() error {
		_, err := c.gui.EnsureDaemon(ctx)
		if err == nil {
			c.matchDaemon(ctx)
		}
		return err
	})
	c.mu.Lock()
	c.daemonStarting, c.daemonSetup = false, ""
	if err != nil && c.ctx.Err() == nil {
		c.daemonStartErr = err.Error()
	}
	c.mu.Unlock()
	c.forceRefresh()
}

// SetupAgent is the Agent of the Progress events of this machine's own
// setup, before the daemon's first start.
const SetupAgent = "setup"

// Info is about the app and the agentyard it drives.
type Info struct {
	Version  string
	CLI      string // the agentyard binary the app drives
	CLIBuild string // its build ID
	OS       string // darwin, linux, windows
}

// Info answers from memory.
func (c *Core) Info() Info {
	return Info{Version: c.opts.Version, CLI: c.opts.CLIPath, CLIBuild: c.opts.CLIBuild, OS: runtime.GOOS}
}

// StateDir is the folder the app keeps its own choices in, "" for none.
func (c *Core) StateDir() string { return c.opts.StateDir }

// BrowserDir is the folder of the browser pane's tabs, history and sign-ins,
// "" for none.
func (c *Core) BrowserDir() string {
	if c.opts.BrowserDir == "" && c.opts.StateDir != "" {
		return filepath.Join(c.opts.StateDir, "browser")
	}
	return c.opts.BrowserDir
}

// OpenURL opens a link in the user's browser: http and https alone, since
// agents write links too.
func (c *Core) OpenURL(raw string) error {
	if !webURL(raw) {
		return errors.New("only an http or https link opens in the browser")
	}
	return c.sys.OpenExternal(raw)
}
