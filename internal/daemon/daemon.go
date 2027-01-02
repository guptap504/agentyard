// Package daemon is `agentyard daemon`: one per host, in the foreground. It
// wires the broker to the real drivers (smolvm, Rex, the template builder,
// the harnesses), serves the agent sockets and the control
// socket, keeps the reused host logins' token files fresh, and holds a pid
// lock in the agentyard home.
//
// Shutting the daemon down leaves every agent running: agentyard never
// stops an agent on its own (§2). Only `agentyard stop`, `down` or closing
// the agent's window does.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/chat"
	"github.com/guptap504/agentyard/internal/clean"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/creds"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/driver/gvisor"
	hostdrv "github.com/guptap504/agentyard/internal/driver/host"
	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/driver/smolvm"
	"github.com/guptap504/agentyard/internal/guest"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/harness/luaharness"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/macperm"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/render"
	"github.com/guptap504/agentyard/internal/rexhome"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/swapproxy"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/update"
	"github.com/guptap504/agentyard/internal/versions"
	"github.com/guptap504/agentyard/internal/wire"
)

// EnvRexServer names a Rex server (rex -S) to use instead of the home's
// own (rexhome), when no flag does.
const EnvRexServer = rexhome.EnvServer

// Options configure a daemon.
type Options struct {
	Dir       string // the agentyard home
	UserHome  string
	RexServer string // rex -S address instead of the home's own server (rexhome)
	TZ        string
	Getenv    func(string) string
	// UserEnv is the user's environment as harness logins are found in
	// it (a key their login shell exports); nil: their login shell's, read
	// at most once a minute, for the real daemon (o.Drivers nil; on Windows
	// what's stored for new programs, creds.NewProgramEnv), else Getenv.
	UserEnv func(string) string
	Log     io.Writer
	// LogTTY says Log is a terminal (`agentyard daemon` in the
	// foreground): readable text, coloured if LogColor. Otherwise the log
	// is JSON Lines. $AGENTYARD_LOG_LEVEL=debug adds template build output.
	LogTTY   bool
	LogColor bool
	// GuestBinary is the linux/arm64 agentyard mounted into every VM. ""
	// looks for linux-arm64/agentyard beside this executable, or in the
	// app bundle's Resources (guestBeside).
	GuestBinary string
	// Version is agentyard's, for the A2A agent cards.
	Version string

	// Drivers, if set, replace smolvm, Rex, the template builder and the
	// harness adapters (tests run two daemons on fakes this way). The host
	// logins are then never read or refreshed.
	Drivers *Drivers
	// CheckLogins has a daemon on Drivers look for each agent's login before
	// it starts, as the real one does.
	CheckLogins bool
	// Run runs the host commands that read logins, such as macOS's security
	// (nil: creds.HostRunner).
	Run creds.Runner
	// Broker sets the broker's timings (zero: its defaults).
	Broker broker.Options
	// Link tunes the links to other hosts (link.go; zero: the defaults).
	Link LinkOptions
	// Started, if set, is called once the daemon serves (tests drive its
	// broker through it).
	Started func(*Daemon)
	// Manage, if set, answers what the machine that dials in over ssh (this
	// machine's own user, as for open and shell) asks to manage agents
	// here: add a project, list folders, remove one. It's the CLI's code,
	// which the daemon can't import.
	Manage func(ctx context.Context, method string, params json.RawMessage) (any, error)
	// Admin makes the changes orchestrators ask for (broker.Admin).
	Admin broker.Admin
}

// PIDFile holds the running daemon's pid, under an flock.
func PIDFile(dir string) string { return filepath.Join(dir, "agentyardd.pid") }

// stoppedFile is there after agentyard down: someone stopped agentyard, so
// nothing but them starts it again. A daemon's start takes it away.
func stoppedFile(dir string) string { return filepath.Join(dir, "agentyardd.stopped") }

// WasStopped reports whether the last daemon was stopped on purpose
// (agentyard down, or the app's Stop agentyard), and none started since.
func WasStopped(dir string) bool {
	_, err := os.Lstat(stoppedFile(dir))
	return err == nil
}

// AllStopped is WasStopped, with every agent known to be stopped too.
func AllStopped(dir string) bool {
	b, err := os.ReadFile(stoppedFile(dir))
	return err == nil && string(b) == allStopped
}

// NeverRan says that no daemon has run in dir: there is nothing to stop.
func NeverRan(dir string) bool {
	for _, f := range []string{AuditFile(dir), PIDFile(dir)} { // a daemon's first files
		if _, err := os.Lstat(f); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

const allStopped = "agentyard down: every agent stopped\n"

// LogFile is where an autostarted daemon logs.
func LogFile(dir string) string { return filepath.Join(dir, "agentyardd.log") }

// AuditFile is the audit and state database.
func AuditFile(dir string) string { return filepath.Join(dir, "audit.db") }

// Daemon is a running daemon: control.Daemon plus control.Lifecycle.
type Daemon struct {
	*broker.Broker
	browse  browseHub  // agents' browsers (browse.go)
	rex     driver.Rex // the Rex server agents run on (its own, or a test's)
	rexAddr string     // its address
	rexSup  *rex.Own   // keeps it running (nil with test drivers)
	rexMu   sync.Mutex // one change of the linked rex at a time
	// defaultRex is your default server's address, once asked (agents an
	// older agentyard started there: broker.Elsewhere).
	defaultRex atomic.Pointer[string]
	o          Options
	log        *slog.Logger
	hub        *progress.Hub
	started    time.Time
	searches   searches // of projects' files (FileSearch)
	quit       context.CancelFunc
	ctx        context.Context // the daemon's; ends at shutdown

	versions *versions.Manager // of harnesses (nil with test drivers, and before setup)
	browser  sync.Mutex        // held while the browser is installed (browser.go)

	adBlocker sync.Mutex              // held while its ad blocker is
	storeErr  *atomic.Pointer[string] // why the log and the tasks can't be written now (nil: they can)

	mu            sync.Mutex
	logins        map[string]time.Time // per harness: the projected host login's expiry
	loginVia      string               // the machine the default harness's is forwarded from; mu
	notice        string               // every harness's notice, joined
	notices       map[string]string    // per harness: the login notice (§11 decision 6)
	lastErr       string
	swap          *swapproxy.Proxy
	macApp        string        // the app macOS judges agents by (macperm.App at start)
	keyCopies     chan struct{} // keepKeyCopies is to look
	unused        chan struct{} // keepForwarded is to look
	fwd           forwarding
	refill        sync.Mutex              // refillKeys
	listing       sync.Mutex              // followAgents
	tellingAgents sync.Mutex              // tellAgents
	saidAgents    sync.Map                // host → hostAgents
	own           map[string]creds.Source // per harness: this machine's own login, which it forwards (never a forwarded one)
	srcs          map[string]creds.Source // own, then a forwarded one: what agents reuse
	srcMu         sync.Mutex              // guards the two, which are asked for with ownLogin and source
	madeOf        map[string]harness.Adapter
	makeLogins    func(name string, h *harness.HostLogin) (own creds.Source, srcs map[string]creds.Source)
	hostEnv       *creds.Host
	loginCheck    *creds.HostLoginCheck
	signins       signIns
	shells        shells          // this machine's own (shells.go)
	hostLogin     loginCache      // hostLogins, for a while
	unisolated    bool            // no sandbox: agents run on the host as the user (setup.SandboxNone)
	refreshing    map[string]bool // per harness: its login refresh loop runs
	startRefresh  func(harness string)

	// mesh.yaml as last loaded (reload.go).
	meshMu     sync.Mutex
	meshStamp  fileStamp
	meshBad    bool // the file meshStamp is of doesn't parse
	meshErr    string
	meshGone   time.Time // when it was first seen missing or empty
	meshLoaded time.Time
	refreshed  time.Time // the last Broker.Refresh (repo specs)

	downAll atomic.Bool // agentyard down stopped every agent

	a2a atomic.Pointer[a2aState] // the A2A HTTP endpoint (a2a.go)

	links atomic.Pointer[link.Manager] // the links to other hosts (link.go)
	chats atomic.Pointer[chat.Service] // the user's chats with their agents (chat.go)

	pm *portsMgr // agents' ports and this machine's forwards (ports.go); under mu

	// vmTool gets the smolvm in use ready (nil: no microVMs here), one call
	// at a time with vmTooling.
	vmTool    func(ctx context.Context, rep *progress.Reporter) (string, error)
	vmTooling sync.Mutex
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
	lg := newLogger(o.Log, logOptions{TTY: o.LogTTY, Color: o.LogColor, Level: parseLogLevel(o.Getenv(EnvLogLevel))})
	// A plugin's function that can't say what went wrong (a status, a brief)
	// gives nothing; why is here.
	luaharness.SetReport(func(harness, function string, err error) {
		lg.Warn("the plugin of "+harness+" failed", "function", function, "error", err.Error())
	})
	hub := &progress.Hub{Log: lg}
	if err := config.SpaceOpen(o.Dir); err != nil {
		return fmt.Errorf("%s: %w", o.Dir, err)
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockPID(o.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	_ = os.Remove(stoppedFile(o.Dir))

	if o.Drivers == nil {
		versions.Load(o.Dir) // what mesh.yaml and the plans name
	}
	meshFile := config.MeshFile(o.Dir)
	stamp, _, _ := stampOf(meshFile)
	mesh, err := config.LoadMesh(meshFile, o.UserHome)
	if err != nil {
		return err
	}
	for _, w := range mesh.Warnings {
		lg.Warn("mesh.yaml: " + w)
	}
	if _, err := spec.ResolveAll(mesh); err != nil {
		return err
	}
	// smolvm and Rex, as the user: usually done by whatever started us
	// (cli.withSetup); a daemon started another way does it here.
	if o.Drivers == nil && setup.Needed(o.Dir) {
		rep := progress.NewReporter(progress.SinkFunc(func(e progress.Event) { progress.LogEvent(lg, e) }), "setup", progress.OpSetup, nil)
		if _, err := setup.Ensure(ctx, setup.Options{Home: o.Dir, User: o.UserHome}, rep); err != nil {
			return fmt.Errorf("setting up this machine: %w", err)
		}
	}
	setup.UsePath(o.Dir)
	if err := installGuest(o); err != nil {
		return fmt.Errorf("guest binary: %w", err)
	}

	db, aside, err := audit.OpenOrSetAside(AuditFile(o.Dir))
	if err != nil {
		return err
	}
	defer db.Close()
	if aside != "" {
		lg.Error("the log and the tasks were in a damaged database: set it aside and began a new one", "damaged", aside)
	}
	q := audit.NewQueue(db)
	var storeErr atomic.Pointer[string]
	q.OnError(func(err error) {
		if err != nil {
			why := err.Error()
			storeErr.Store(&why)
			lg.Error("can't write the log and the tasks' state: trying again until it goes", "error", err.Error())
		} else {
			storeErr.Store(nil)
			lg.Info("writing the log and the tasks' state again")
		}
	})
	defer q.Close()

	vm := smolvm.New(o.Dir)
	if p := setup.ToolPath(o.Dir, "smolvm"); p != "" {
		spec.SetSmolvmBin(p)
	}
	var d *Daemon
	// The free-space preflight before builds and creates; its message says
	// what agentyard clean would free on the current mesh.
	check := clean.DiskCheck(o.Dir, o.UserHome, smolvm.CacheDir(), func() *config.Mesh { return d.Broker.Mesh() }, vm)
	vm.Disk = check
	// The Rex server: the home's own, unless one is named (rexhome).
	rexAddr := rexhome.Server(o.Dir, o.RexServer)
	rexDrv := rex.New(rex.WithServer(rexAddr))
	var sup *rex.Own
	if o.Drivers == nil {
		sup = rexDrv.Own(o.Dir)
		sup.Log = lg
	}
	// Each harness's own login on this machine (its Keychain item on
	// macOS, its login file elsewhere), then, when it has none, that of a
	// machine you work on that dials this one and allows it
	// (hosts.<this>.forward_login there; forward.go).
	userEnv := o.UserEnv
	agentEnv := userEnv // what an unisolated agent gets of it
	if userEnv == nil {
		userEnv = o.Getenv
		if o.Drivers == nil {
			userEnv = creds.LoginShellEnv(func(ctx context.Context) (map[string]string, error) { return loginShellEnv(ctx, o.UserHome) }, time.Minute)
			if creds.StoredVariable != nil {
				agentEnv, userEnv = o.Getenv, creds.NewProgramEnv(o.Getenv, creds.StoredVariable) // no login shell: it gets this process's
			}
		}
		if agentEnv == nil {
			agentEnv = userEnv
		}
	}
	if o.Run == nil {
		o.Run = creds.HostRunner
	}
	host := &creds.Host{OS: runtime.GOOS, HomeDir: o.UserHome, Env: userEnv, Run: o.Run}
	// A harness's default auth may depend on a fresh host login (reuse
	// when it is, else login).
	var loginCheck *creds.HostLoginCheck
	if o.Drivers == nil {
		check := &creds.HostLoginCheck{Source: func(name string) creds.Source { return d.source(name) }, Home: o.Dir}
		loginCheck = check
		spec.SetHostLogin(check.Fresh)
		// What each host login is (a sign-in or a key, and where it was
		// found), so a plan gives the agent the matching placeholder.
		spec.SetHostMeta(check.Meta)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	macApp := macperm.App()
	if macApp != "" && runtime.GOOS == "darwin" {
		// What it starts (the Rex server, agents, an `agentyard up` in
		// one) answers to the same app, and may not find it by its parents.
		os.Setenv(macperm.EnvApp, macApp)
	}
	if sup != nil {
		sup.App = macApp
	}
	d = &Daemon{keyCopies: make(chan struct{}, 1), unused: make(chan struct{}, 1), storeErr: &storeErr, macApp: macApp, own: map[string]creds.Source{}, srcs: map[string]creds.Source{}, hostEnv: host, loginCheck: loginCheck, o: o, log: lg, hub: hub, started: time.Now(), quit: cancel, ctx: ctx, meshStamp: stamp, meshLoaded: time.Now()}
	d.makeLogins = func(name string, h *harness.HostLogin) (creds.Source, map[string]creds.Source) {
		own := creds.OwnOn(h, o.Getenv, o.Run, host)
		return own, creds.SourcesIn(o.Dir, map[string]creds.Source{name: own}, func(a harness.Adapter) creds.Source { return d.forwarded(a) })
	}
	for _, name := range harness.Names() {
		d.source(name)
	}
	// The one writer of every harness's config (its adapter merges).
	writer := &render.Renderer{VM: vm, Home: o.Dir, Creds: &creds.Projector{Home: o.Dir, Source: d.source, Ask: d.askKey}}
	// What a VM's harness asks of a host it can't reach (guestanswers.go).
	answers := NewGuestAnswers(ctx, lg, nil, func(vm string) (string, string, bool) {
		if d.Broker == nil {
			return "", "", false
		}
		return d.Broker.AnsweredCredential(vm)
	})
	answers.Unopened = func(vm string) []string {
		if d.Broker == nil {
			return nil
		}
		return d.Broker.UnopenedHosts(vm)
	}
	templates := map[string]*template.Builder{spec.IsolationVM: {VM: vm, Disk: check, Memory: sys.MemoryNow}}
	bcfg := broker.Config{
		Dir: o.Dir, Mesh: mesh, TZ: o.TZ, Options: o.Broker,
		// Each running VM gets a ports relay (what listens in it, and
		// forwards into it).
		VM: &smolvm.Ports{CLI: vm, Log: lg, Ctx: ctx, Answers: answers}, Rex: rexDrv, Templates: templates[spec.IsolationVM],
		// rex: vm: each such agent's own Rex server, in its VM.
		VMRex:   func(server string) driver.Rex { return rex.New(rex.WithServer(server)) },
		Harness: writer,
		Audit:   q, Store: q, Progress: hub, Admin: o.Admin, CheckFar: d.checkFar, Browse: d.doBrowse, Far: d.farAccounts,
		Reload: d.ReloadConfig, LowMemory: lowMemory, Tools: guest.ToolNames,
		// Every spawn resolves from mesh.yaml as it is now.
		Resolve: func(addr string) (*spec.Spec, error) {
			d.ReloadConfig()
			return spec.Resolve(d.Broker.Mesh(), addr)
		},
	}
	// Agents with isolation: none, and every agent on a machine with no
	// sandbox (setup's SandboxNone), run on the host as the user; every
	// start of one says so.
	if exe, err := os.Executable(); err == nil {
		bcfg.HostExe = exe
		if spec.HostLauncher != exe { // once: tests run several daemons in a process
			spec.HostLauncher = exe
		}
	}
	bcfg.UserHome, bcfg.HostUser = o.UserHome, setupUser()
	// A harness whose host keeps one login per account (provider): the
	// plan picks the agent's from their non-secret fields.
	bcfg.HostLogins = creds.KnownLoginsFrom(o.Dir, d.source)
	// An unisolated agent's harness uses the account's own login when it has
	// one (on macOS, its Keychain item, assumed); otherwise the daemon's
	// reused or forwarded one goes in through the swap proxy.
	bcfg.OwnLogin = func(name string) bool {
		a, ok := harness.Get(name)
		if !ok || a.Auth().Host == nil || config.SpaceID(o.Dir) != "" {
			return false // in a space the account's own is its owner's
		}
		h := a.Auth().Host
		// A credential the user's login shell exports for the harness
		// never reaches an unisolated agent as it is (its launch keeps
		// those variables): the daemon reuses it through the swap proxy.
		for _, k := range h.BackendKeys {
			if v := agentEnv(k); v != "" && v != "0" && v != "false" {
				return true // a backend it signs in to itself (a cloud provider)
			}
		}
		for _, k := range h.EnvKeys {
			if userEnv(k) != "" {
				return false
			}
		}
		if runtime.GOOS == "darwin" && h.Keychain.Service != "" {
			return !d.usesForwarded(name)
		}
		_, err := os.Stat(filepath.Join(o.UserHome, filepath.FromSlash(h.File)))
		return err == nil
	}
	if o.Drivers == nil || o.CheckLogins {
		bcfg.Login, bcfg.AtSignIn = d.Login, d.AtSignIn
	}
	if loginCheck != nil {
		bcfg.LoginAgain = loginCheck.Forget
	}
	bcfg.HostHarness = hostdrv.Harness{
		Creds:     &creds.Projector{Home: o.Dir, Source: d.source, Ask: d.askKey},
		Config:    &render.Renderer{Home: o.Dir}, // its credentials are filled first, by Creds
		Swap:      d.swapProxy,
		LoginUsed: func(h string) { d.ensureRefreshFor(h, true) },
	}
	if man, ok := setup.Load(o.Dir); o.Drivers == nil && ok && man.Sandbox == setup.SandboxNone {
		bcfg.Isolation = spec.IsolationNone
		bcfg.HostWhy = man.SandboxWhy
		if man.AdminStep() != nil {
			bcfg.HostWhy += "; an admin step would isolate them: agentyard setup --check"
		}
		d.unisolated = true
		lg.Warn("no sandbox on this machine: agents run as " + bcfg.HostUser + ", without isolation (" + man.SandboxWhy + ")")
	}
	if _, ok := setup.Load(o.Dir); o.Drivers == nil && ok {
		// Sandboxed agents bring their own harness; an unisolated one gets
		// this account's, installed on its first start (setup installs
		// only the default harness on a machine with no sandbox).
		bcfg.HostTool = func(ctx context.Context, name string, rep *progress.Reporter) (string, error) {
			a, ok := harness.Get(name)
			if !ok || !harness.Runs(a, spec.IsolationNone) {
				return "", nil
			}
			t, err := setup.EnsureHostHarness(ctx, setup.Options{Home: o.Dir, User: o.UserHome}, rep, name)
			if err != nil {
				return "", err
			}
			return t.Version, nil
		}
	}
	if man, ok := setup.Load(o.Dir); o.Drivers == nil && ok && man.Sandbox == setup.SandboxSmolvm {
		// smolvm comes with an agent's first start in a microVM, not with
		// setup: one install at a time, then this process and the Rex
		// windows it opens use it.
		bcfg.VMTool = func(ctx context.Context, rep *progress.Reporter) (string, error) {
			d.vmTooling.Lock()
			defer d.vmTooling.Unlock()
			t, err := setup.EnsureSmolvm(ctx, setup.Options{Home: o.Dir, User: o.UserHome}, rep)
			if err != nil {
				return "", fmt.Errorf("setting up smolvm: %w", err)
			}
			setup.UsePath(o.Dir)
			spec.SetSmolvmBin(t.Path)
			return t.Version, nil
		}
		d.vmTool = bcfg.VMTool
	}
	if man, ok := setup.Load(o.Dir); o.Drivers == nil && ok && man.Sandbox == setup.SandboxGVisor {
		bcfg.Isolation = spec.IsolationGVisor
		lg.Info("agents run in rootless gVisor sandboxes (" + man.SandboxWhy + ")")
	}
	egress := func(ctx context.Context) (relay.Egress, error) {
		if _, err := d.swapProxy(ctx); err != nil {
			return nil, err
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.swap, nil
	}
	sandboxHarness := container.Harness{Home: o.Dir, Config: writer,
		Swap:      func(ctx context.Context) (container.Swapper, error) { return d.swapProxy(ctx) },
		LoginUsed: func(h string) { d.ensureRefreshFor(h, true) }}
	// isolation: devcontainer, when setup found an engine (P17).
	var ctr *container.CLI
	if man, ok := setup.Load(o.Dir); o.Drivers == nil && ok && man.Container != nil && man.Container.Engine != "" {
		c := man.Container
		ctr = &container.CLI{Home: o.Dir, Engine: c.Engine, Node: c.Node, Script: c.CLI, Log: lg, Ctx: ctx, Egress: egress}
		bcfg.Container = ctr
		templates[spec.IsolationContainer] = &template.Builder{VM: ctr, Disk: check}
		bcfg.ContainerTemplates = templates[spec.IsolationContainer]
		bcfg.ContainerHarness = sandboxHarness
		bcfg.ContainerEnv = container.EnvOf(c)
		bcfg.ContainerTool = func(ctx context.Context, rep *progress.Reporter) ([]broker.Tool, error) {
			t, err := setup.EnsureDevcontainer(ctx, setup.Options{Home: o.Dir, User: o.UserHome}, rep)
			if err != nil {
				return nil, fmt.Errorf("setting up the devcontainer CLI: %w", err)
			}
			ctr.Use(t.Node, t.Script)
			tools := []broker.Tool{{Name: setup.Devcontainer, Version: t.Version}}
			if t.NodeVersion != "" {
				tools = append(tools, broker.Tool{Name: setup.Node, Version: t.NodeVersion})
			}
			return tools, nil
		}
	}
	// isolation: gvisor, when setup installed it and a sandbox runs (P16).
	var gv *gvisor.CLI
	if man, ok := setup.Load(o.Dir); o.Drivers == nil && ok && man.GVisor != nil && man.GVisor.Runsc != "" {
		ge := man.GVisor.Env()
		gv = &gvisor.CLI{Home: o.Dir, Env: ge, Log: lg, Ctx: ctx, Egress: egress}
		bcfg.GVisor = gv
		templates[spec.IsolationGVisor] = &template.Builder{VM: gv, Disk: check}
		bcfg.GVisorTemplates = templates[spec.IsolationGVisor]
		bcfg.ContainerHarness = sandboxHarness
		bcfg.GVisorEnv = ge
		bcfg.GVisorTool = func(ctx context.Context, rep *progress.Reporter) error {
			return setup.EnsureGVisor(ctx, setup.Options{Home: o.Dir, User: o.UserHome}, rep)
		}
	}
	if _, ok := setup.Load(o.Dir); o.Drivers == nil && ok {
		d.versions = d.newVersions(func() clean.Inputs {
			var ctrs []clean.Containers
			if ctr != nil {
				ctrs = append(ctrs, ctr.ForClean())
			}
			if gv != nil {
				ctrs = append(ctrs, gv.ForClean())
			}
			return d.cleanInputs(vm, smolvm.CacheDir(), ctrs)
		}, ctr)
		bcfg.Versions = d.versions
	}
	// Agents an older agentyard started on another server (your default
	// one, which it used) are followed there until they stop.
	if o.Drivers == nil {
		unrecorded := "" // records from before its own server: your default server
		if o.RexServer != "" {
			unrecorded = rexAddr // told which server to use, as older daemons likely were
		}
		bcfg.Servers = &broker.Servers{Own: rexAddr, Named: o.RexServer != "", Unrecorded: unrecorded, Dial: func(addr string) driver.Rex {
			if addr == "" {
				return rex.New() // your default server: never started, only followed
			}
			return rex.New(rex.WithServer(addr))
		}}
	}
	o.Drivers.apply(&bcfg)
	d.rex, d.rexAddr, d.rexSup = bcfg.Rex, rexAddr, sup // the one it runs agents on, for rexEndpoint
	b, err := broker.New(bcfg)
	if err != nil {
		return err
	}
	d.Broker = b

	// Agent sockets first, so guests replaying spooled hooks find them.
	if err := b.ListenAgents(ctx); err != nil {
		return err
	}
	// Rex first: the broker subscribes to it. None running (a reboot, the
	// first start) isn't an error: start it, and keep it running.
	if sup != nil {
		if sup.Supervised() && d.versions != nil {
			d.keepRex(ctx, sup)
		}
		if _, err := sup.Ensure(ctx); err != nil {
			return err
		}
		go sup.Run(ctx)
		defer d.stopRexAfterDown() // after the broker closes (defers run last first)
	} else if started, err := driver.StartRex(ctx, bcfg.Rex); err != nil {
		return err
	} else if started {
		lg.Info("started the Rex server: none was running", "rex", rexAddr)
	}
	if err := b.Start(); err != nil {
		return err
	}
	if el := b.Elsewhere(); len(el) > 0 {
		lg.Warn(elsewhereText(el))
	}
	if ctr != nil {
		go ctr.RestoreRelays(ctx) // the dev containers that kept running
	}
	if gv != nil {
		go gv.RestoreRelays(ctx) // the gVisor sandboxes that kept running
	}
	defer b.Close()
	stopLog := b.Subscribe(d.logChange)
	defer stopLog()
	defer b.Subscribe(func(string, registry.Live) { d.lookAtKeyCopies() })()
	go d.keepKeyCopies(ctx)
	go d.keepForwarded(ctx)

	sock := control.SocketPath(o.Dir)
	ln, err := listen.Unix(sock) // ours: we hold the pid lock
	if err != nil {
		return fmt.Errorf("control socket: %w", err)
	}
	defer os.Remove(sock)
	go control.Serve(ctx, ln, d)
	defer d.startLinks(ctx, db)() // hosts: in mesh.yaml (link.go)
	if o.Started != nil {
		o.Started(d)
	}
	defer d.startChats(ctx)() // the user's chats with their agents (chat.go)
	defer d.startA2A(ctx)()   // a2a: in mesh.yaml (a2a.go)
	defer d.startPorts(ctx)() // agents' ports and the forwards to them (ports.go)

	d.mu.Lock()
	d.startRefresh = func(name string) {
		if a, ok := creds.AdapterOf(name); ok && d.source(name) != nil {
			go d.refresh(ctx, creds.RefresherNamed(name, d.source(name), o.Dir), a, name)
		}
	}
	d.mu.Unlock()
	if o.Drivers == nil {
		d.ensureLogins(d.local())
	}
	for _, c := range creds.ForwardedCopies(o.Dir) {
		d.ensureRefreshFor(c.Harness, true)
	}
	// Agents that kept running through a restart (the daemon adopts them)
	// may hold placeholders: the proxy that swaps them in must be up now,
	// on its port from before, not at the next agent's start. Without it
	// their harness reaches nothing (an unisolated agent's HTTPS_PROXY).
	if ids := swapproxy.Saved(filepath.Join(o.Dir, "runtime", "swap")); len(ids) > 0 {
		if _, err := d.swapProxy(ctx); err != nil {
			lg.Warn("the credential swap proxy didn't start: agents still running from before can't reach their APIs until one starts", "error", err.Error())
		}
		for _, a := range harness.All() {
			if a.Auth().Host != nil && creds.HoldsLogin(ids, o.Dir, a) {
				d.ensureRefreshFor(a.Info().Name, true) // a forwarded or reused login, kept fresh for them
			}
			if of := creds.OfMachine(a.Info().Name); a.Auth().Host != nil && creds.HoldsNamed(ids, o.Dir, of) {
				d.ensureRefreshFor(of, true)
			}
		}
	}
	go d.watchMesh(ctx)
	if d.versions != nil {
		go d.versions.Run(ctx)
		go func() { d.keepBrowser(ctx); d.keepAdBlocker(ctx) }()
		go d.keepOwnTools(ctx)
		go d.keepFresh(ctx, templates)
	}
	crash.Go(func() { d.findShells(ctx) })
	if o.Drivers == nil || o.CheckLogins {
		go d.oldSignIns(ctx)
		go d.watchLogins(ctx)
	}
	lg.Info("running", "pid", os.Getpid(), "home", o.Dir, "rex", rexAddr, "agents", len(d.local()))
	<-ctx.Done()
	lg.Info(d.shutdownMsg())
	return nil
}

// shutdownMsg says what the daemon leaves behind (B5): after down, nothing
// runs; otherwise the agents that keep running, by name.
func (d *Daemon) shutdownMsg() string {
	if d.downAll.Load() {
		return "shutting down after agentyard down: every agent is stopped"
	}
	live, _ := d.Live(context.Background())
	var running []string
	for addr, l := range live {
		if l.State != state.Stopped && !strings.Contains(addr, "@") { // another host's agents aren't ours to mention

			running = append(running, addr)
		}
	}
	if len(running) == 0 {
		return "shutting down; no agents were running"
	}
	slices.Sort(running)
	return fmt.Sprintf("shutting down; %d agent(s) keep running (%s): the next daemon adopts them", len(running), strings.Join(running, ", "))
}

// ensureLogins starts the refresh loop of each host login that local
// agents use.
func (d *Daemon) ensureLogins(specs []*spec.Spec) {
	for _, name := range needsLogin(specs, d.o.Dir) {
		d.ensureRefreshFor(name, false)
	}
}

// ensureRefreshFor starts a harness's refresh loop once. On a machine
// with no sandbox, for a harness that runs there, it starts only when an
// agent uses the daemon's login (host: true): an account's own harness
// keeps its login itself.
func (d *Daemon) ensureRefreshFor(name string, host bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	a, ok := creds.AdapterOf(name)
	if !ok || d.refreshing[name] || d.startRefresh == nil || (d.unisolated && !host && harness.Runs(a, spec.IsolationNone)) {
		return
	}
	if d.refreshing == nil {
		d.refreshing = map[string]bool{}
	}
	d.refreshing[name] = true
	d.startRefresh(name)
}

// elsewhereText says which agents still run on another Rex server than
// agentyard's own, once at start (and in agentyard status).
func elsewhereText(el map[string]string) string {
	names := slices.Sorted(maps.Keys(el))
	where := "your default Rex server"
	for _, a := range names {
		if el[a] != "" {
			where = "another Rex server than agentyard's own"
		}
	}
	if len(names) == 1 {
		return fmt.Sprintf("%s still runs on %s, where an older agentyard started it: it's followed there until it stops, and its next start is on agentyard's own Rex server", names[0], where)
	}
	return fmt.Sprintf("%s still run on %s, where an older agentyard started them: they're followed there until they stop, and each one's next start is on agentyard's own Rex server", strings.Join(names, ", "), where)
}

// stopRexAfterDown stops agentyard's own Rex server after agentyard down,
// if nothing is left in it (no session, no other client). A daemon that
// stops for any other reason (daemon restart, an update, the app
// quitting) leaves it running, with every agent in it.
func (d *Daemon) stopRexAfterDown() {
	if !d.downAll.Load() || d.rexSup == nil || !d.rexSup.Supervised() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var err error
	for range 10 { // the broker's event streams take a moment to close
		if err = d.rexSup.Stop(ctx, true); err == nil || !errors.Is(err, rex.ErrInUse) {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	switch {
	case err == nil:
		d.log.Info("stopped agentyard's Rex server: agentyard down left nothing in it")
	case errors.Is(err, rex.ErrInUse):
		d.log.Info("kept agentyard's Rex server running: sessions or clients are still in it")
	default:
		d.log.Warn("couldn't stop agentyard's Rex server", "error", err.Error())
	}
}

// RexInfo is the Rex server agents run on, as last seen, with the agents
// still on another one.
func (d *Daemon) RexInfo() *rexhome.Info {
	var in rexhome.Info
	if d.rexSup != nil {
		in = d.rexSup.Info()
	} else {
		in = rexhome.Info{Addr: d.rexAddr, Up: true}
	}
	if d.Broker != nil {
		in.Elsewhere = d.Broker.Elsewhere()
		for a, addr := range in.Elsewhere {
			if addr == "" { // your default server: say where it is
				ctx, cancel := context.WithTimeout(d.ctx, 5*time.Second)
				in.DefaultServer = d.defaultServer(ctx)
				cancel()
				in.Elsewhere[a] = in.DefaultServer
			}
		}
	}
	return &in
}

// sessionServer is the address of the Rex server the agent's session is
// on: another server it's still followed on (your default one's address,
// asked once), else the daemon's.
func (d *Daemon) sessionServer(ctx context.Context, agent string) string {
	addr, other := d.Broker.ServerOf(agent)
	if !other {
		return d.rexAddr
	}
	if addr != "" {
		return addr
	}
	return d.defaultServer(ctx)
}

// defaultServer is your default Rex server's address (asked once; "" if
// it can't say).
func (d *Daemon) defaultServer(ctx context.Context) string {
	if p := d.defaultRex.Load(); p != nil {
		return *p
	}
	ep, err := rex.New().Endpoint(ctx)
	if err != nil {
		return ""
	}
	d.defaultRex.Store(&ep)
	return ep
}

// Held reports whether a daemon holds dir's pid lock: one runs there,
// answering, or not yet (it's starting) or no more (it's exiting).
func Held(dir string) bool {
	f, err := os.OpenFile(PIDFile(dir), os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if sys.TryLock(f) != nil {
		return true
	}
	_ = sys.Unlock(f)
	return false
}

// lockWait is how long a daemon tries for its lock: Held takes it for an
// instant to see whether it's free, and one that was killed has it until it's
// quite gone.
const lockWait = 500 * time.Millisecond

// lockPID takes the pid file's flock, so one daemon runs per home.
func lockPID(dir string) (func(), error) {
	f, err := os.OpenFile(PIDFile(dir), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	err = sys.TryLock(f)
	for end := time.Now().Add(lockWait); err != nil && time.Now().Before(end); err = sys.TryLock(f) {
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		b, _ := os.ReadFile(PIDFile(dir))
		f.Close()
		return nil, fmt.Errorf("an agentyard daemon is already running for %s (pid %s)", dir, string(b))
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(fmt.Sprint(os.Getpid())), 0)
	return func() {
		if os.Remove(PIDFile(dir)) == nil {
			f.Close() // releases the lock
			return
		}
		// Windows deletes no open file: close it (releasing the lock),
		// then delete it unless another daemon has written its pid.
		f.Close()
		if b, err := os.ReadFile(PIDFile(dir)); err == nil && string(b) == fmt.Sprint(os.Getpid()) {
			os.Remove(PIDFile(dir))
		}
	}, nil
}

// guestBeside is where the guest binary is for the agentyard at exe:
// linux-arm64/agentyard beside it (bin/ of a build), or in the app bundle's
// Resources when exe is the CLI inside agentyard.app (Contents/MacOS: only
// Mach-O code may live there, or the bundle's signature breaks).
func guestBeside(exe string) string {
	dir := filepath.Dir(exe)
	sub := "linux-" + runtime.GOARCH // VMs run the host's own architecture
	p := filepath.Join(dir, sub, "agentyard")
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if filepath.Base(dir) == "MacOS" {
		return filepath.Join(filepath.Dir(dir), "Resources", sub, "agentyard")
	}
	if runtime.GOOS == "linux" {
		return exe // a Linux host's agentyard is the static build its VMs run
	}
	return p
}

// installGuest copies the linux/arm64 guest binary to <home>/guest, the
// dir every VM mounts read-only at /opt/agentyard, when it differs.
func installGuest(o Options) error {
	src := o.GuestBinary
	if src == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if exe, err = filepath.EvalSymlinks(exe); err != nil { // macOS gives a link's path
			return err
		}
		src = guestBeside(exe)
	}
	want, err := os.ReadFile(src)
	if err != nil {
		return fmt.Errorf("%w (build it with make guest; the packaged app ships it)", err)
	}
	dst := filepath.Join(o.Dir, "guest", "agentyard")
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

// needsLogin is every harness whose host login a local agent uses (its
// auth mode, explicit or its default, is one of Host.RefreshFor).
func needsLogin(specs []*spec.Spec, home string) []string {
	var out []string
	for _, s := range specs {
		a, ok := harness.Get(s.Harness)
		if !s.Local() || !ok || a.Auth().Host == nil || slices.Contains(out, s.LoginName()) {
			continue
		}
		if slices.Contains(a.Auth().Host.RefreshFor, s.EffectiveAuth(home, nil)) {
			out = append(out, s.LoginName())
		}
	}
	return out
}

// refresh keeps harness's projected token fresh (§6) and, when nothing
// has refreshed the host login, asks the user to run the host harness
// once (§11 decision 6). It never refreshes the host login itself.
// name is the login's among srcs.
func (d *Daemon) refresh(ctx context.Context, r *creds.Refresher, a harness.Adapter, name string) {
	woken := false
	for {
		if now, ok := creds.AdapterOf(name); ok && now != a { // its plugin may be a newer one
			a, r = now, creds.RefresherNamed(name, d.source(name), d.o.Dir)
		}
		if !d.usesLogin(name) { // its forwarded copy went with its last agent
			select {
			case <-ctx.Done():
				return
			case <-d.kick(name):
			case <-time.After(time.Minute):
			}
			continue
		}
		if woken && d.forwards() {
			d.regain(ctx, a, r.Source)
		}
		now := *r
		now.Reread = woken && d.hasForwarded(name) // it may be another one now
		now.Spare = func(account string) bool { return !d.Broker.Needs(name, account) }
		st, err := now.Check(ctx)
		notice := ""
		switch {
		case st.Via != "" && errors.Is(err, creds.ErrNoLogin):
			// Its computer is signed out: agents here go on with what they
			// have until that ends.
			d.log.Info("no new login from "+st.Via, "harness", name, "error", err.Error())
			if err = nil; !st.Expires.IsZero() {
				notice = creds.NoticeVia(a, st, time.Now())
			}
		case err != nil:
			d.log.Warn("credentials check failed", "harness", name, "error", err.Error())
		default:
			notice = creds.Notice(a, st)
		}
		d.mu.Lock()
		if d.notices == nil {
			d.notices = map[string]string{}
		}
		changed := notice != d.notices[name]
		d.notices[name] = notice
		var all []string
		for _, h := range harness.Names() {
			for _, h := range []string{h, creds.OfMachine(h)} {
				if n := d.notices[h]; n != "" {
					all = append(all, n)
				}
			}
		}
		d.notice = strings.Join(all, "; ")
		combined := d.notice
		if d.logins == nil {
			d.logins = map[string]time.Time{}
		}
		d.logins[name] = st.Expires
		if name == harness.DefaultName() {
			d.loginVia = st.Via
		}
		if err != nil {
			d.lastErr = err.Error()
		} else {
			d.lastErr = ""
		}
		d.mu.Unlock()
		ended := ""
		if st.Via != "" && a.Auth().Host.Accounts == nil && !st.Expires.IsZero() && !st.Expires.After(time.Now()) {
			ended = st.Via
		}
		d.Broker.SetLoginEnded(name, ended)
		if changed {
			if notice != "" {
				d.log.Warn("notice: " + notice)
			}
			d.SetNotice(combined)
		}
		t := time.NewTimer(r.Next(st, err))
		woken = false
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-d.kick(name):
			t.Stop()
			woken = true
		}
	}
}

// logChange logs every live change at debug level (the state events in
// the hub log the interesting ones at info).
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
	d.log.Debug("live "+string(l.State), attrs...)
}

// SubscribeEvents streams the agents' progress events (none named: every
// agent's) until cancel (control.Progress).
func (d *Daemon) SubscribeEvents(agents []string) (<-chan progress.Event, func()) {
	if d.hub == nil {
		d.hub = &progress.Hub{}
	}
	return d.hub.Subscribe(agents)
}

// SubscribeEventsReplay is SubscribeEvents, starting with the hub's
// remembered events that r selects (control.Replayer).
func (d *Daemon) SubscribeEventsReplay(agents []string, r progress.Replay) (<-chan progress.Event, func()) {
	if d.hub == nil {
		d.hub = &progress.Hub{}
	}
	return d.hub.SubscribeReplay(agents, r)
}

// --- control.Lifecycle ---

var (
	_ control.Lifecycle = (*Daemon)(nil)
	_ control.Replayer  = (*Daemon)(nil)
	_ control.Resetter  = (*Daemon)(nil)
	_ control.Reloader  = (*Daemon)(nil)
)

// local is every agent of the current mesh this daemon runs (removed ones
// that still run aren't in it).
func (d *Daemon) local() []*spec.Spec {
	var out []*spec.Spec
	for _, addr := range d.Agents() {
		if s, removed := d.Broker.Spec(addr); s != nil && !removed {
			out = append(out, s)
		}
	}
	return out
}

func (d *Daemon) specOf(addr string) (*spec.Spec, error) {
	s, removed := d.Broker.Spec(addr)
	switch {
	case s != nil && !removed:
		return s, nil
	case s != nil:
		return nil, fmt.Errorf("%s was removed from %s; it runs until you stop it (agentyard stop %s)", addr, d.Mesh().File, addr)
	}
	var names []string
	for _, s := range d.local() {
		names = append(names, s.Address())
	}
	msg := fmt.Sprintf("no local agent %q in %s", addr, d.Mesh().File)
	if len(names) > 0 {
		msg += " (agents: " + strings.Join(names, ", ") + ")"
	}
	if e := d.meshError(); e != "" {
		msg += "; the last edit of mesh.yaml didn't load, so the daemon runs the version before it: " + e
	}
	return nil, errors.New(msg)
}

// Info describes the daemon (agentyard status).
func (d *Daemon) Info() control.DaemonInfo {
	d.meshMu.Lock()
	meshErr, loaded := d.meshErr, d.meshLoaded
	d.meshMu.Unlock()
	ofMesh := meshErr != ""
	if d.Broker != nil {
		errs := d.SpecErrors()
		for _, addr := range slices.Sorted(maps.Keys(errs)) {
			if meshErr != "" {
				meshErr += "; "
			}
			meshErr += addr + ": " + errs[addr] + " (it runs on its last good spec)"
		}
	}
	rexInfo := d.RexInfo()
	d.mu.Lock()
	defer d.mu.Unlock()
	return control.DaemonInfo{PID: os.Getpid(), StoreError: d.storeError(), Started: d.started, Rex: d.rexAddr, RexServer: rexInfo, Login: d.logins[harness.DefaultName()], LoginVia: d.loginVia, Logins: d.otherLogins(), Reused: d.reused(), Notice: d.notice, LastError: d.lastErr, MeshError: meshErr, RepoError: meshErr != "" && !ofMesh, MeshLoaded: loaded, A2A: d.a2aInfo(), Build: update.BuildID()}
}

func (d *Daemon) storeError() string {
	if d.storeErr == nil {
		return ""
	}
	if why := d.storeErr.Load(); why != nil {
		return *why
	}
	return ""
}

// ResetAgent forgets the agent's tasks before `agentyard reset` wipes its
// state (control.Resetter). It must be stopped.
func (d *Daemon) ResetAgent(ctx context.Context, agent string) (control.ResetResult, error) {
	if !d.Has(agent) {
		_, err := d.specOf(agent)
		return control.ResetResult{}, err
	}
	failed, cancelled, dropped, err := d.Broker.Reset(agent)
	if err != nil {
		return control.ResetResult{}, err
	}
	d.log.Info("reset", "agent", agent, "failed", failed, "cancelled", cancelled, "dropped", dropped)
	return control.ResetResult{Failed: orEmpty(failed), Cancelled: orEmpty(cancelled), Dropped: orEmpty(dropped)}, nil
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// stateOf is an agent's state, for up and open: stopped is for them to start.
func (d *Daemon) stateOf(ctx context.Context, addr string) state.State {
	if d.Broker.Stopping(addr) {
		return state.Stopped // as good as: it's started again once that's over
	}
	live, _ := d.Live(ctx)
	if l := live[addr]; l.State == state.Error && l.StateReason.StartFailed() {
		return state.Stopped // its start failed and nothing runs it: up and open try again
	}
	return live[addr].State
}

// Up starts agents: the named ones, or every resident one.
func (d *Daemon) Up(ctx context.Context, agents []string) (map[string]string, error) {
	out := map[string]string{}
	// Another host's agents: its daemon starts them, a request per host.
	byHost := map[string][]string{}
	var here []string
	for _, a := range agents {
		if host, name, ok := d.remoteAgent(a); ok {
			byHost[host] = append(byHost[host], name)
		} else {
			here = append(here, a)
		}
	}
	for host, names := range byHost {
		var res control.AgentsResult
		for _, n := range names {
			d.Broker.TakeAgentAsk(n + "@" + host)
		}
		// Whoever asks, no start approves its repo spec (upRemote).
		if err := d.control(ctx, host, "up", control.AgentsParams{Agents: names, By: control.ByAgent}, &res); err != nil {
			for _, n := range names {
				err = ofAgent(err, host, n)
			}
			return out, err
		}
		for n, v := range res.Agents {
			out[n+"@"+host] = broker.OnHost(v, n, host)
		}
	}
	if len(agents) > 0 && len(here) == 0 {
		return out, nil
	}
	agents = here
	if len(agents) == 0 {
		for _, s := range d.local() {
			if s.Lifecycle == "resident" {
				agents = append(agents, s.Address())
			}
		}
	}
	for _, a := range agents {
		if _, err := d.specOf(a); err != nil {
			return out, err
		}
		if st := d.stateOf(ctx, a); st != state.Stopped {
			live, _ := d.Live(ctx)
			out[a] = alreadyUp(a, st, live[a])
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

// alreadyUp is what up answers for an agent that runs: its state, and for
// one that takes no task as it is, why and what to do.
func alreadyUp(agent string, st state.State, l registry.Live) string {
	msg := "already " + string(st)
	why := strings.TrimRight(l.StartError, ". ")
	switch {
	case st == state.Error && l.StateReason == state.ReasonStartTimeout:
		msg += ": its harness is running, but hasn't said that it's ready"
		if why != "" {
			msg += "; its window shows: " + why
		}
		return msg + ". agentyard open " + agent + " shows it; agentyard restart " + agent + " starts it again"
	case st == state.Error:
		msg += ": its last turn failed"
		if why != "" {
			msg += ": " + why
		}
		return msg + ". It takes tasks again a minute after that; agentyard open " + agent + " shows it"
	case st == state.Blocked && (l.StateReason == state.ReasonSignIn || l.StateReason == state.ReasonLoginRefused):
		return msg + ": it waits for you to sign in: agentyard open " + agent
	case st == state.Blocked:
		return msg + ": it waits for your answer: agentyard open " + agent
	}
	return msg
}

// Down stops every local agent (removed ones still running too), then the
// daemon.
func (d *Daemon) Down(ctx context.Context) (map[string]string, error) {
	out := map[string]string{}
	// First, as what follows may take long, and be cut short.
	mark := func(s string) {
		if err := os.WriteFile(stoppedFile(d.o.Dir), []byte(s), 0o600); err != nil {
			d.log.Warn("can't note that agentyard was stopped", "error", err.Error())
		}
	}
	mark("agentyard down\n")
	live, _ := d.Live(ctx)
	for _, addr := range d.Agents() {
		if live[addr].State == state.Stopped {
			out[addr] = "stopped already"
		} else {
			out[addr] = "stopped"
		}
	}
	err := d.Broker.Down()
	if err == nil {
		d.downAll.Store(true)
		mark(allStopped)
	}
	d.log.Info("down", "agents", out)
	go func() { time.Sleep(200 * time.Millisecond); d.quit() }() // after the answer
	return out, err
}

// Stop stops one agent, a removed one still running too.
func (d *Daemon) Stop(ctx context.Context, agent string) error {
	of, only := config.IsOnlyFirst(agent) // a subagent's first instance, not the others
	if host, name, ok := d.remoteAgent(of); ok {
		if only {
			name = config.OnlyFirst(name)
		}
		return d.controlAgent(ctx, host, name, "stop", control.AgentParams{Agent: name}, &struct{}{})
	}
	if !d.Has(of) {
		_, err := d.specOf(of)
		return err
	}
	d.log.Info("stop requested", "agent", agent)
	return d.Broker.Stop(agent)
}

func (d *Daemon) Restart(ctx context.Context, agent string) error {
	if host, name, ok := d.remoteAgent(agent); ok {
		d.Broker.TakeAgentAsk(agent)
		p := control.AgentParams{Agent: name, By: control.ByAgent} // whoever asks, no restart approves its repo spec (upRemote)
		return d.controlAgent(ctx, host, name, "restart", p, &struct{}{})
	}
	if _, err := d.specOf(agent); err != nil {
		return err
	}
	d.log.Info("restart requested", "agent", agent)
	return d.Broker.Restart(agent)
}

func (d *Daemon) Shutdown() {
	go func() { time.Sleep(200 * time.Millisecond); d.quit() }()
}

// Shell opens a shell, or p.Command, in the project's session: in its VM
// (starting the agent first, as open does), or with p.Host on the Mac in
// the project folder (no agent needed). The new window has the focus.
func (d *Daemon) Shell(ctx context.Context, p control.ShellParams) (control.ShellResult, error) {
	if host, name, ok := d.remoteAgent(p.Agent); ok {
		return d.shellRemote(ctx, host, name, p) // its host's daemon opens it there (link.go)
	}
	s, err := d.specOf(p.Agent)
	if err != nil {
		return control.ShellResult{}, err
	}
	var res control.ShellResult
	if p.Host {
		if s.RexInVM() {
			return res, fmt.Errorf("%s's Rex session lives in its VM (rex: vm), so a Mac shell can't open in it; open one in your own Rex session, or set rex: host", p.Agent)
		}
		res.Session = s.RexSession()
	} else {
		if res.OpenResult, err = d.Open(ctx, p.Agent); err != nil {
			return res, err
		}
	}
	o, err := d.Broker.OpenWindow(p.Agent, broker.WindowSpec{Command: p.Command, Host: p.Host, Focus: !p.NoFocus})
	if err != nil {
		return res, err
	}
	d.log.Info("shell: opened", "agent", p.Agent, "window", o.Label, "block", o.Block.ID, "host", p.Host)
	res.SessionID, res.RexServer = o.Block.SessionID, o.RexServer
	if res.RexServer == "" {
		res.RexServer = d.sessionServer(ctx, p.Agent)
	}
	res.Window, res.WindowID, res.Block, res.Host = o.Label, o.Block.Window, o.Block.ID, o.Host
	return res, nil
}

// Terminals are what one of this machine's agents has open besides its
// harness; with p.Close it's stopped and they're closed. One the daemon
// doesn't know has none.
func (d *Daemon) Terminals(ctx context.Context, p control.TerminalsParams) (wire.Terminals, error) {
	if !p.Close {
		return d.Broker.Terminals(ctx, p.Agent)
	}
	if !d.Has(p.Agent) {
		return wire.Terminals{}, nil
	}
	d.log.Info("stop requested, for its removal", "agent", p.Agent)
	return d.Broker.StopAndClose(ctx, p.Agent)
}

// Tabs reads, opens or closes one of an agent's tabs: here, or for an
// agent on a linked host, by asking that host's daemon. Opening one in a
// stopped agent starts it, as agentyard shell does.
func (d *Daemon) Tabs(ctx context.Context, p control.TabsParams) (any, error) {
	if host, name, ok := d.remoteAgent(p.Agent); ok {
		addr := p.Agent
		p.Agent = name
		if p.Action == control.TabRead {
			var r wire.TabsResult
			err := d.tabsRemote(ctx, host, p, &r)
			r.Agent = addr
			return r, err
		}
		var t wire.Tab
		err := d.tabsRemote(ctx, host, p, &t)
		return t, err
	}
	if _, err := d.specOf(p.Agent); err != nil {
		return nil, err
	}
	switch p.Action {
	case control.TabRead:
		return d.Broker.ReadTab(ctx, p.TabParams)
	case control.TabOpen:
		open := func() error { _, err := d.Open(ctx, p.Agent); return err }
		if p.By != "" { // an agent's tab: a start it makes is the agent's
			open = func() error {
				return d.Broker.AsAgent(p.Agent, func() error { _, err := d.Open(ctx, p.Agent); return err })
			}
		}
		if err := open(); err != nil {
			return nil, err
		}
		return d.Broker.OpenTab(ctx, p.TabParams)
	case control.TabClose:
		return d.Broker.CloseTab(ctx, p.TabParams)
	}
	return nil, fmt.Errorf("unknown tab action %q", p.Action)
}

// Open starts the agent if it's stopped, waits for its Rex block, and adds
// the spec's other windows that the session lacks. A start that fails
// fails the open (it is retried in the background).
func (d *Daemon) Open(ctx context.Context, agent string) (control.OpenResult, error) {
	return d.open(ctx, agent, true)
}

// OpenRunning is Open for whoever only follows an agent, as an app's page
// does by itself: one that's stopped stays stopped (OpenResult.NotRunning).
func (d *Daemon) OpenRunning(ctx context.Context, agent string) (control.OpenResult, error) {
	return d.open(ctx, agent, false)
}

// openLimit is how long an open waits for a start, not counting the building
// of a template.
var openLimit = 5 * time.Minute

func (d *Daemon) open(ctx context.Context, agent string, start bool) (control.OpenResult, error) {
	if host, name, ok := d.remoteAgent(agent); ok {
		return d.openRemote(ctx, host, name, start) // its host's daemon opens it there (link.go)
	}
	s, err := d.specOf(agent)
	if err != nil {
		return control.OpenResult{}, err
	}
	started := false
	if !start && d.stateOf(ctx, agent) == state.Stopped {
		return control.OpenResult{NotRunning: true}, nil
	}
	n0, starting, _ := d.SpawnAttempt(agent)
	if starting && !d.Broker.Stopping(agent) {
		n0-- // a start under way is the one it waits for, whoever asked for it
	}
	d.Broker.Touch(agent, "open") // a person asked for it: idle_timeout no longer stops it
	if start && d.stateOf(ctx, agent) == state.Stopped {
		if err := d.Broker.UpFor(agent, progress.OpOpen); err != nil {
			return control.OpenResult{}, err
		}
		d.log.Info("open: starting it", "agent", agent)
		started = true
	}
	deadline := time.Now().Add(openLimit)
	for {
		if d.stateOf(ctx, agent) == state.Building {
			// A template takes as long as the machine and its network need, and
			// shows its steps meanwhile; the limit is for what comes after it.
			deadline = time.Now().Add(openLimit)
		}
		if blk, ok := d.AgentBlock(agent); ok && blk.ID != "" {
			// The spec's windows: the ones the session lacks.
			wins, err := d.Broker.OpenWindows(agent)
			if err != nil && len(wins) == 0 {
				return control.OpenResult{}, err
			}
			if err != nil {
				d.log.Warn("open: windows", "agent", agent, "err", err)
			}
			res := control.OpenResult{Session: s.RexSession(), SessionID: blk.SessionID, Windows: wins, AgentWindow: blk.Window, Started: started}
			if s.RexInVM() {
				res.RexServer = spec.RexServerAddr(d.o.Dir, s.Name)
			} else {
				res.RexServer = d.sessionServer(ctx, agent)
			}
			return res, nil
		}
		if n, spawning, failure := d.SpawnAttempt(agent); start && n > n0 && !spawning && failure != "" {
			return control.OpenResult{}, fmt.Errorf("%s: %s (%s)", agent, failure, d.RetryText(agent))
		}
		if !start && d.stateOf(ctx, agent) == state.Stopped {
			return control.OpenResult{NotRunning: true}, nil
		}
		if time.Now().After(deadline) {
			return control.OpenResult{}, fmt.Errorf("%s didn't start within %.0f minutes; see agentyard log --agent %s", agent, openLimit.Minutes(), agent)
		}
		select {
		case <-ctx.Done():
			return control.OpenResult{}, ctx.Err()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

// setupUser is this account's name, for the line that says unisolated
// agents run as it.
func setupUser() string {
	if u, err := user.Current(); err == nil && u.Username != "" {
		return u.Username
	}
	return "this user"
}

// reused says which host logins agents reuse, for each harness with a
// refresh loop that keeps several (creds.Reused). Callers hold mu.
func (d *Daemon) reused() map[string][]string {
	var out map[string][]string
	for name := range d.logins {
		a, ok := harness.Get(name)
		if !ok {
			continue
		}
		if ls := creds.Reused(d.o.Dir, a, time.Now()); len(ls) > 0 {
			if out == nil {
				out = map[string][]string{}
			}
			out[name] = ls
		}
	}
	return out
}

// otherLogins are the projected logins' expiries but the default
// harness's (nil if none). Callers hold mu.
func (d *Daemon) otherLogins() map[string]time.Time {
	var out map[string]time.Time
	for name, t := range d.logins {
		if name != harness.DefaultName() && !t.IsZero() {
			if out == nil {
				out = map[string]time.Time{}
			}
			out[name] = t
		}
	}
	return out
}

// providers and providerDial send what's for a model provider to a test's
// stand-in: set only in the end-to-end tests' build (e2e.go), nil otherwise.
var (
	providers    func(*swapproxy.Options)
	providerDial swapproxy.DialFunc
)

// swapProxy is the credential swap proxy for unisolated agents, started
// on first use and kept while the daemon runs.
func (d *Daemon) swapProxy(context.Context) (hostdrv.Swapper, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.swap != nil {
		return d.swap, nil
	}
	o := swapproxy.Options{Dir: filepath.Join(d.o.Dir, "runtime", "swap"), Hosts: spec.SwapHosts(), Log: d.log,
		UnopenedUser: harness.UnopenedUser, Unopened: spec.UnopenedHosts()}
	if providers != nil {
		providers(&o)
	}
	p, err := swapproxy.Start(d.ctx, o)
	if err != nil {
		return nil, err
	}
	if err := ServeAnswers(p, d.o.Dir, nil); err != nil {
		return nil, err
	}
	d.swap = p
	return p, nil
}

// ServeAnswers has the swap proxy answer what each harness asks it to
// (harness.Auth.Answers), for requests carrying a placeholder of that
// harness's own credentials (its host login or an agent's API key, by
// their files' names). client (nil: a direct one) is how the answers
// reach the harness's service.
func ServeAnswers(p *swapproxy.Proxy, home string, client *http.Client) error {
	if client == nil {
		client = directClient()
	}
	for _, a := range harness.All() {
		auth := a.Auth()
		if len(auth.Answers) == 0 {
			continue
		}
		login := ""
		if auth.Host != nil {
			login = filepath.Base(creds.StoreOf(home, a).Token)
		}
		takes := func(id string) bool {
			return (login != "" && (id == login || id == creds.MachineID(login))) || (auth.KeyFile != "" && strings.HasSuffix(id, auth.KeyFile))
		}
		for _, ans := range auth.Answers {
			serve := ans.Serve
			if err := p.ServeAnswer(ans.Host, ans.Path, takes, func(w http.ResponseWriter, r *http.Request, secret []byte) { serve(w, r, secret, client) }); err != nil {
				return fmt.Errorf("%s: %w", a.Info().Label, err)
			}
		}
	}
	return nil
}

// subagentMemory is what a computer needs free for one more subagent: what a
// coding agent takes, and as much again for everything else.
const subagentMemory = 1 << 30

func lowMemory() bool {
	if m, ok := sys.MemoryNow(); ok {
		return m.Free < subagentMemory
	}
	return sys.MemoryShort()
}
