package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/guptap504/agentyard/internal/detect"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/guptap504/agentyard/internal/buildid"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// Service is what the frontend calls. Its methods are bound to TypeScript
// (frontend/bindings); errors reject the call's promise with their text.
//
// It also pushes events: "snapshot" (the mesh changed), "progress" (a
// daemon step), "agent-error", "agent-blocked" and "task-held" (for
// toasts), "term-end" (a terminal's window closed or its program
// exited), and "windows-changed" (an open agent's session gained or lost
// a window, whoever opened or closed it: list its tabs again).
type Service struct {
	app      *application.App
	gui      *cli.GUI
	b        ui.Backend
	cliPath  string
	cliBuild string
	ctx      context.Context
	cancel   context.CancelFunc
	next     atomic.Int64

	mu      sync.Mutex
	targets map[string]cli.Target // open agents' sessions, by agent
	terms   map[string]*term      // open terminals, by ID
	plans   map[string]ui.AddPlan
	snap    Snapshot
	snapKey string                 // snap as JSON, to see changes
	states  map[string]state.State // each agent's last state
	unseen  map[string]bool
	held    map[string]bool // tasks already announced as held
	viewing string          // the agent on screen

	// The daemon's start at launch (autostart): under way, or why it failed.
	daemonStarting bool
	daemonStartErr string
	daemonSetup    string // setup's current step, while it runs first
	// stopping is set while Stop agentyard… runs: nothing the page asks
	// for then may start a daemon (an agent it still shows running, say).
	stopping atomic.Bool

	upd      *updater
	onUpdate func(UpdateInfo)            // the menus follow the updater (set before run)
	tap      func(name string, data any) // sees every event pushed (tests)
	started  chan struct{}               // closed when the launch's daemon start is done
}

func newService() (*Service, error) {
	path, err := findCLI()
	if err != nil {
		return nil, err
	}
	env := cli.HostEnv(path, os.Stdin, os.Stdout, os.Stderr)
	g := cli.NewGUI(env, buildid.Of(path))
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{
		gui: g, b: g.Backend(), cliPath: path, cliBuild: buildid.Of(path), ctx: ctx, cancel: cancel,
		targets: map[string]cli.Target{}, terms: map[string]*term{}, plans: map[string]ui.AddPlan{},
		states: map[string]state.State{}, unseen: map[string]bool{}, held: map[string]bool{},
		upd: newUpdater(), started: make(chan struct{}),
	}, nil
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

func (s *Service) close() {
	s.cancel()
	s.mu.Lock()
	for _, t := range s.terms {
		t.stop()
	}
	s.mu.Unlock()
	s.gui.Close()
}

// run starts the loops that push snapshots and progress.
func (s *Service) run() {
	go s.autostart()
	go s.upd.run(s.ctx, s.started, s.updateChanged)
	go s.pollSnapshots()
	go s.followProgress()
}

// autostart starts the daemon when the app opens and none runs, as the CLI
// does for any command that needs one. The daemon starts no agents by
// itself; it takes back the ones still running.
func (s *Service) autostart() {
	defer close(s.started)
	s.mu.Lock()
	s.daemonStarting, s.daemonStartErr = true, ""
	s.mu.Unlock()
	limit := time.Minute
	if s.gui.SetupNeeded() {
		limit = 15 * time.Minute // the first start downloads smolvm and Rex
	}
	ctx, cancel := context.WithTimeout(s.ctx, limit)
	defer cancel()
	ctx = progress.With(ctx, progress.NewReporter(progress.SinkFunc(func(e progress.Event) {
		// The steps (and a download's bytes, as they arrive) go out as
		// "progress", for the setup bar; a new step also in the snapshot.
		s.emit("progress", eventOf(e))
		if e.Tick() {
			return
		}
		s.mu.Lock()
		s.daemonSetup = e.Msg
		s.mu.Unlock()
		s.forceRefresh()
	}), "setup", progress.OpSetup, nil))
	_, err := s.gui.EnsureDaemon(ctx)
	if err == nil {
		s.afterUpdate(ctx)
	}
	s.mu.Lock()
	s.daemonStarting, s.daemonSetup = false, ""
	if err != nil && s.ctx.Err() == nil {
		s.daemonStartErr = err.Error()
	}
	s.mu.Unlock()
	s.forceRefresh()
}

func (s *Service) emit(name string, data any) {
	if s.app != nil {
		s.app.Event.Emit(name, data)
	}
	if s.tap != nil {
		s.tap(name, data)
	}
}

// Info is about the app and the agentyard it drives.
func (s *Service) Info() Info {
	return Info{Version: cli.Version, CLI: s.cliPath, CLIBuild: s.cliBuild, OS: runtime.GOOS}
}

// ---- the mesh

// Snapshot is the mesh now (also pushed as "snapshot" whenever it changes).
func (s *Service) Snapshot() Snapshot {
	return s.refresh()
}

func (s *Service) pollSnapshots() {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		s.refresh()
		select {
		case <-t.C:
		case <-s.ctx.Done():
			return
		}
	}
}

// refresh reads the mesh, works out what changed since the last read (for
// unseen markers and toasts) and pushes it if anything did.
func (s *Service) refresh() Snapshot {
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	raw := s.b.Snapshot(ctx)
	snap := Snapshot{
		At: raw.At, MeshFile: raw.MeshFile, Home: raw.Home, Warnings: raw.Warnings, Daemon: raw.Daemon,
		DaemonOlder: raw.DaemonOlder, Peers: raw.Peers, Tasks: raw.Tasks, Paused: raw.Paused, Links: raw.Links, Git: raw.Git,
	}
	if raw.Err != nil {
		snap.Error = raw.Err.Error()
	}
	s.mu.Lock()
	snap.DaemonStarting = s.daemonStarting && raw.Daemon == nil
	if snap.DaemonStarting {
		snap.DaemonSetup = s.daemonSetup
	}
	if raw.Daemon == nil {
		snap.DaemonStartError = s.daemonStartErr
	}
	s.mu.Unlock()
	snap.Update = s.upd.snapshot()
	var blocked []string
	type failed struct {
		Agent string `json:"agent"`
		Why   string `json:"why"`
	}
	var errored []failed
	var held []wire.Task
	s.mu.Lock()
	for _, c := range raw.Cards {
		prev, seen := s.states[c.Address]
		s.states[c.Address] = c.State
		if seen && (prev == state.Working || prev == state.Waiting) && c.State == state.Idle && c.Address != s.viewing {
			s.unseen[c.Address] = true // marked in the sidebar; not a notification
		}
		if seen && prev != state.Error && c.State == state.Error {
			why := c.StartError
			if why == "" && c.StateReason != nil {
				why = strings.ReplaceAll(*c.StateReason, "_", " ")
			}
			errored = append(errored, failed{c.Address, why})
		}
		if seen && prev != state.Blocked && c.State == state.Blocked {
			blocked = append(blocked, c.Address)
		}
		if c.State == state.Working {
			s.unseen[c.Address] = false
		}
		snap.Agents = append(snap.Agents, Agent{Card: c, Running: ui.Running(c), Unseen: s.unseen[c.Address], Attention: attention(c)})
	}
	for _, t := range raw.Tasks {
		if t.Held != "" && !s.held[t.TaskID] {
			s.held[t.TaskID] = true
			held = append(held, t)
		}
	}
	b, _ := json.Marshal(snap)
	key := string(b)
	changed := key != s.snapKey
	s.snap, s.snapKey = snap, key
	s.mu.Unlock()
	if changed {
		s.emit("snapshot", snap)
	}
	for _, f := range errored {
		s.emit("agent-error", f)
	}
	for _, a := range blocked {
		s.emit("agent-blocked", a)
	}
	for _, t := range held {
		s.emit("task-held", t)
	}
	return snap
}

// attention is why an agent needs you, or "".
func attention(c registry.Card) string {
	n := 0
	if c.Inbox != nil {
		n = c.Inbox.AwaitingAccept + c.Inbox.AwaitingApproval
	}
	switch {
	case c.State == state.Blocked:
		r := "blocked"
		if c.StateReason != nil {
			r += ": " + *c.StateReason
		}
		return r
	case n == 1:
		return "a task waits for you"
	case n > 1:
		return strconv.Itoa(n) + " tasks wait for you"
	}
	return ""
}

// Viewing says which agent is on screen ("" = none): its unseen marker
// clears, and it doesn't get one while you watch it.
func (s *Service) Viewing(agent string) {
	s.mu.Lock()
	s.viewing = agent
	changed := s.unseen[agent]
	delete(s.unseen, agent)
	s.mu.Unlock()
	if changed {
		go s.forceRefresh()
	}
}

func (s *Service) forceRefresh() {
	s.mu.Lock()
	s.snapKey = ""
	s.mu.Unlock()
	s.refresh()
}

// eventsRetry is how long followProgress waits to subscribe again.
var eventsRetry = 2 * time.Second

// followProgress pushes the daemon's progress events, reconnecting when
// the daemon restarts. The cue that an agent's tabs changed
// (progress.StepTabsChanged, from Rex's window events, or over the link
// for an agent on another machine) goes as "windows-changed" instead, for
// an agent open here; each subscription starts with one for every open
// agent, for what changed while there was none.
func (s *Service) followProgress() {
	for s.ctx.Err() == nil {
		ch, err := s.b.Events(s.ctx)
		if err == nil {
			s.windowsChanged(s.openAgents()...)
			s.tabStateChanged(s.openAgents()...)
			for e := range ch {
				switch e.Step {
				case progress.StepTabsChanged:
					s.windowsChanged(e.Agent)
					continue
				case progress.StepPortsChanged:
					s.tabStateChanged(e.Agent)
					continue
				case progress.StepTabState:
					continue // the daemon reads it and says ports.changed
				}
				s.emit("progress", eventOf(e))
			}
		}
		select {
		case <-time.After(eventsRetry):
		case <-s.ctx.Done():
		}
	}
}

// windowsChanged pushes "windows-changed" for each agent whose session
// is open here.
func (s *Service) windowsChanged(agents ...string) {
	for _, a := range agents {
		s.mu.Lock()
		_, open := s.targets[a]
		s.mu.Unlock()
		if open {
			s.emit("windows-changed", a)
		}
	}
}

// tabStateChanged pushes "tabstate-changed" for each agent whose session
// is open here: its tabs' programs, progress, bells or ports changed.
func (s *Service) tabStateChanged(agents ...string) {
	for _, a := range agents {
		s.mu.Lock()
		_, open := s.targets[a]
		s.mu.Unlock()
		if open {
			s.emit("tabstate-changed", a)
		}
	}
}

// openAgents are the agents whose sessions are open here.
func (s *Service) openAgents() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Sorted(maps.Keys(s.targets))
}

// Log is audit entries after id (0: the latest limit), oldest first.
func (s *Service) Log(after int64, limit int) ([]LogLine, error) {
	lines, err := s.b.Log(s.ctx, after, limit)
	out := make([]LogLine, len(lines))
	for i, l := range lines {
		out[i] = LogLine{ID: l.ID, At: l.At, Kind: l.Kind, Agent: l.Agent, Task: l.Task, Trace: l.Trace, Who: l.Who, What: l.What}
	}
	return out, err
}

// ---- agents

// Start starts agents (none: every resident one), the daemon first if
// need be. It returns each agent's outcome.
// errStopping is what an agent's start, stop, restart or opening answers
// while Stop agentyard… runs (each would start a daemon again).
var errStopping = errors.New("agentyard is stopping")

func (s *Service) Start(agents []string) (map[string]string, error) {
	if s.stopping.Load() {
		return nil, errStopping
	}
	defer s.forceRefresh()
	return s.b.Start(s.ctx, agents)
}

func (s *Service) Stop(agent string) error {
	if s.stopping.Load() {
		return errStopping
	}
	defer s.forceRefresh()
	s.forget(agent)
	return s.b.Stop(s.ctx, agent)
}

func (s *Service) Restart(agent string) error {
	if s.stopping.Load() {
		return errStopping
	}
	defer s.forceRefresh()
	s.forget(agent)
	return s.b.Restart(s.ctx, agent)
}

// StopAgentyard is the app's Stop agentyard…: every local agent with its
// VM or sandbox, the daemon and agentyard's own Rex server (as agentyard
// down), each step a "stopping" event, then the app quits. Agents on other
// machines keep running.
func (s *Service) StopAgentyard() error {
	if !s.stopping.CompareAndSwap(false, true) {
		return errStopping
	}
	s.mu.Lock()
	s.targets = map[string]cli.Target{}
	s.mu.Unlock()
	err := s.b.Down(s.ctx, func(l string) { s.emit("stopping", l) })
	if err != nil {
		s.stopping.Store(false)
		s.forceRefresh()
		return err
	}
	s.emit("stopping", "agentyard stopped")
	if s.app != nil {
		go func() { time.Sleep(700 * time.Millisecond); s.app.Quit() }()
	}
	return nil
}

// RestartDaemon replaces the daemon with this agentyard's build; agents keep
// running.
func (s *Service) RestartDaemon() (string, error) {
	defer s.forceRefresh()
	msg, err := s.b.RestartDaemon(s.ctx)
	if err == nil {
		s.mu.Lock()
		s.daemonStartErr = ""
		s.mu.Unlock()
	}
	return msg, err
}

// Recheck sets this machine up again after an admin step and restarts the
// daemon; the answer says what changed.
func (s *Service) Recheck() (string, error) {
	defer s.forceRefresh()
	return s.b.Recheck(s.ctx)
}

// ---- tasks and emergencies (trace "" = every trace)

func (s *Service) Accept(task string) error  { defer s.forceRefresh(); return s.b.Accept(s.ctx, task) }
func (s *Service) Defer(task string) error   { defer s.forceRefresh(); return s.b.Defer(s.ctx, task) }
func (s *Service) Approve(task string) error { defer s.forceRefresh(); return s.b.Approve(s.ctx, task) }
func (s *Service) Deny(task string) error    { defer s.forceRefresh(); return s.b.Deny(s.ctx, task) }
func (s *Service) Pause(trace string) ([]string, error) {
	defer s.forceRefresh()
	return s.b.Pause(s.ctx, trace)
}
func (s *Service) Resume(trace string) ([]string, error) {
	defer s.forceRefresh()
	return s.b.Resume(s.ctx, trace)
}

// Task is one task in full: its whole message and reply.
func (s *Service) Task(id string) (wire.Task, error) { return s.b.Task(s.ctx, id) }

// ForgetResult is what removing tasks did.
type ForgetResult struct {
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"` // why some stayed
}

// Forget removes finished tasks from Messages (none: every finished one).
func (s *Service) Forget(ids []string) (ForgetResult, error) {
	defer s.forceRefresh()
	removed, kept, err := s.b.Forget(s.ctx, ids)
	return ForgetResult{Removed: removed, Kept: kept}, err
}

// Send gives a running agent a task from you; its reply shows in Messages.
func (s *Service) Send(to, message string) (wire.Task, error) {
	defer s.forceRefresh()
	return s.b.Send(s.ctx, to, message)
}

func (s *Service) Kill(trace string) ([]string, error) {
	defer s.forceRefresh()
	return s.b.Kill(s.ctx, trace)
}

// ---- config

// Toolchains are the ones a folder's files show it uses (go.mod: Go…),
// on a machine ("" = this one).
func (s *Service) Toolchains(host, path string) ([]detect.Found, error) {
	return s.b.Toolchains(s.ctx, host, path)
}

// Dirs are a folder's subfolders on a machine ("" = this one; path "" =
// the home folder), to pick a project folder there.
func (s *Service) Dirs(host, path string) (Dirs, error) {
	d, err := s.b.Dirs(s.ctx, host, path)
	out := Dirs{Path: d.Path, Parent: d.Parent, Git: d.Git, Dirs: []Dir{}}
	for _, x := range d.Dirs {
		out.Dirs = append(out.Dirs, Dir(x))
	}
	return out, err
}

// PickFolder asks for a project folder ("" if cancelled).
func (s *Service) PickFolder() (string, error) {
	return s.app.Dialog.OpenFile().
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		SetTitle("Add a project folder").
		PromptForSingleSelection()
}

// PlanAdd works out what adding a folder writes (detecting its
// toolchain). It writes nothing; Add(plan.token) does.
func (s *Service) PlanAdd(req AddRequest) (AddPlan, error) {
	p, err := s.b.PlanAdd(s.ctx, ui.AddRequest{Host: req.Host, Path: req.Path, Name: req.Name, Harness: req.Harness, Model: req.Model, Peers: req.Peers, Detect: req.Detect, Isolation: req.Isolation, Auth: req.Auth, Python: req.Python, Toolchains: req.Toolchains})
	if err != nil {
		return AddPlan{}, err
	}
	tok := "p" + strconv.FormatInt(s.next.Add(1), 10)
	s.mu.Lock()
	s.plans[tok] = p
	s.mu.Unlock()
	return AddPlan{Token: tok, Dir: p.Dir, Name: p.Name, Found: p.Found, Skipped: p.Skipped,
		Init: p.Init, Egress: p.Egress, YAML: p.YAML, Note: p.Note}, nil
}

// Add writes a planned project into mesh.yaml.
func (s *Service) Add(token string) error {
	s.mu.Lock()
	p, ok := s.plans[token]
	delete(s.plans, token)
	s.mu.Unlock()
	if !ok {
		return errors.New("that plan is gone: work it out again")
	}
	defer s.forceRefresh()
	return s.b.Add(s.ctx, p)
}

// Machine is what a machine offers an agent ("" = this one): isolation
// levels, logins, harnesses and models, for the setup forms.
func (s *Service) Machine(host string) (Machine, error) {
	m, err := s.b.Machine(s.ctx, host)
	return machineOf(m), err
}

// Models asks harness on host ("" = this machine) which models it can use
// now, with the login there: the model picker's last choice.
func (s *Service) Models(host, harness string) ([]Choice, error) {
	ms, err := s.b.Models(s.ctx, host, harness)
	return choicesOf(ms), err
}

// Fallback is what the forms offer while (or if) a machine can't say.
func (s *Service) Fallback() Machine {
	return machineOf(cli.FallbackMachine())
}

// ForwardLogin has agents on a host use this machine's logins where it has
// none of its own, or stops it.
func (s *Service) ForwardLogin(host string, on bool) error {
	return s.b.ForwardLogin(host, on)
}

func (s *Service) GetSettings(agent string) (Settings, error) {
	st, err := s.b.Settings(agent)
	return settingsOf(st), err
}

func (s *Service) SaveSettings(agent string, st Settings) error {
	defer s.forceRefresh()
	return s.b.SaveSettings(agent, st.tui())
}

// Peer lets a and b message each other (oneWay: only a → b).
func (s *Service) Peer(a, b string, oneWay bool) error {
	defer s.forceRefresh()
	return s.b.Peer(a, b, oneWay)
}

func (s *Service) Unpeer(a, b string, oneWay bool) error {
	defer s.forceRefresh()
	return s.b.Unpeer(a, b, oneWay)
}

// Remove takes the project out of the mesh (its agent stopped first).
// MacPermissions is what macOS lets agents without isolation here do,
// and the app it judges them by (nil off macOS).
func (s *Service) MacPermissions() (*MacPermissions, error) {
	st, err := s.b.MacPermissions(s.ctx)
	if st == nil || err != nil {
		return nil, err
	}
	return &MacPermissions{App: st.App, Name: st.Name, AdHoc: st.AdHoc, Rex: st.Rex, Checked: st.Checked,
		Accessibility: st.Accessibility, ScreenRecording: st.ScreenRecording, Error: st.Error}, nil
}

// SSHStatus is host's ("" this machine's) SSH agent and its keys, and
// whether hosts have known host keys: for an agent's SSH setting.
func (s *Service) SSHStatus(host string, hosts []string) (*SSHStatus, error) {
	st, err := s.b.SSHStatus(s.ctx, host, hosts)
	if st == nil || err != nil {
		return nil, err
	}
	out := &SSHStatus{Agent: st.Agent, Error: st.Error, Keys: []SSHKey{}, Known: st.Known}
	for _, k := range st.Keys {
		out.Keys = append(out.Keys, SSHKey{Fingerprint: k.Fingerprint, Type: k.Type, Comment: k.Comment})
	}
	return out, nil
}

// RevealInFinder selects path in a Finder window (macOS), so it can be
// dragged into a System Settings list.
func (s *Service) RevealInFinder(path string) error {
	if runtime.GOOS != "darwin" || !filepath.IsAbs(path) {
		return fmt.Errorf("can't show %q in Finder", path)
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return proc.Command("open", "-R", path).Run()
}

// OpenPrivacySettings opens System Settings at the permission's list.
func (s *Service) OpenPrivacySettings(perm string) error {
	pane := map[string]string{"screen-recording": "Privacy_ScreenCapture", "accessibility": "Privacy_Accessibility"}[perm]
	if pane == "" {
		return fmt.Errorf("no permission %q", perm)
	}
	return application.Get().Browser.OpenURL("x-apple.systempreferences:com.apple.preference.security?" + pane)
}

// TitleBarDoubleClick does what macOS's "Double-click a window's title
// bar to" setting says, for a double-click on the page's top bar (the
// window's own title bar is hidden). Wails acts on Maximize and Minimize
// only, so Fill, the default on newer macOS, did nothing: Fill and Zoom
// both zoom the window here.
func (s *Service) TitleBarDoubleClick(ctx context.Context) {
	w, _ := ctx.Value(application.WindowKey).(application.Window) // the window clicked, focused or not
	if w == nil || w.IsFullscreen() {
		return
	}
	switch titleBarAction() {
	case "Minimize":
		w.Minimise()
	case "None":
	default: // Fill, Maximize (Zoom), or never set
		w.ToggleMaximise()
	}
}

// TitleBar is the room the window's own buttons take at the top of the
// page now (titlebar.go). The page asks when it loads and when its size
// changes (its zoom does that); "titlebar" brings it when the window
// goes into or out of full screen and the like.
func (s *Service) TitleBar(ctx context.Context) TitleBar {
	w, _ := ctx.Value(application.WindowKey).(application.Window)
	return titleBarOf(w)
}

// titleBarAction is the setting: Fill, Maximize, Minimize, None or "".
func titleBarAction() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := proc.Command("defaults", "read", "-g", "AppleActionOnDoubleClick").Output()
	if err != nil {
		return "" // never set: macOS's default
	}
	return strings.TrimSpace(string(out))
}

// AddOrchestrator adds an orchestrator and starts it.
func (s *Service) AddOrchestrator(req OrchestratorRequest) error {
	defer s.forceRefresh()
	return s.b.AddOrchestrator(s.ctx, ui.OrchestratorRequest{
		Name: req.Name, Description: req.Description, Coordinates: req.Coordinates,
		Harness: req.Harness, Model: req.Model, Isolation: req.Isolation,
	})
}

func (s *Service) Remove(agent string) error {
	defer s.forceRefresh()
	s.forget(agent)
	return s.b.Remove(s.ctx, agent)
}

// ---- terminals

// Open opens an agent's session, starting the agent if it's stopped (its
// "progress" events say how that goes), and lists its windows.
func (s *Service) Open(agent string) (Target, error) {
	if s.stopping.Load() {
		return Target{}, errStopping
	}
	ctx, cancel := context.WithTimeout(s.ctx, 15*time.Minute)
	defer cancel()
	t, err := s.gui.Open(ctx, agent)
	if err != nil {
		return Target{}, err
	}
	s.mu.Lock()
	s.targets[agent] = t
	s.mu.Unlock()
	go s.forceRefresh()
	return Target{Agent: t.Agent, Windows: windowsOf(t.Windows, t.Agent), Started: t.Started}, nil
}

// CloseWindow closes one of an open agent's windows (not the agent's own).
func (s *Service) CloseWindow(agent, window string) error {
	t, err := s.target(agent)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	return s.gui.CloseWindow(ctx, t, window)
}

// Windows lists an open agent's windows again.
func (s *Service) Windows(agent string) ([]Window, error) {
	t, err := s.target(agent)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	ws, err := s.gui.Windows(ctx, t)
	if err != nil {
		return nil, err
	}
	return windowsOf(ws, t.Agent), nil
}

// windowsOf lists the windows as tabs, the agent's own first: a restart
// gives the agent a new window, which Rex puts last.
func windowsOf(ws []ui.Window, agentWin string) []Window {
	out := make([]Window, 0, len(ws))
	for _, w := range ws {
		win := Window{ID: w.ID, Label: w.Label, Active: w.Active, Agent: w.ID == agentWin}
		if win.Agent {
			out = append([]Window{win}, out...)
		} else {
			out = append(out, win)
		}
	}
	return out
}

// NewShell opens a shell in the agent's VM and returns its window.
func (s *Service) NewShell(agent string) (Window, error) {
	if s.stopping.Load() {
		return Window{}, errStopping
	}
	ctx, cancel := context.WithTimeout(s.ctx, time.Minute)
	defer cancel()
	id, err := s.gui.Shell(ctx, agent)
	if err != nil {
		return Window{}, err
	}
	ws, err := s.Windows(agent)
	if err == nil {
		for _, w := range ws {
			if w.ID == id {
				return w, nil
			}
		}
	}
	return Window{ID: id, Label: "shell"}, nil
}

func (s *Service) target(agent string) (cli.Target, error) {
	s.mu.Lock()
	t, ok := s.targets[agent]
	s.mu.Unlock()
	if !ok {
		return t, fmt.Errorf("%s isn't open", agent)
	}
	return t, nil
}

// forget drops an agent's session (it's stopping): its terminals end by
// themselves when the windows close.
func (s *Service) forget(agent string) {
	s.mu.Lock()
	delete(s.targets, agent)
	s.mu.Unlock()
}

// OpenTerm attaches to one of an open agent's windows and returns the
// terminal's ID. Its output flows on the "term" stream once the frontend
// sends {"id": …} on it, and the frontend's input flows back the same way.
// light says the frontend draws it in the light colors: Rex answers
// programs' color queries from those then.
// ThemeTerms gives every open terminal's Rex the colors it's drawn in now,
// light or dark, so programs that ask (bat, delta, neovim) get the new
// ones after the app's theme changes (lib/theme.ts).
func (s *Service) ThemeTerms(light bool) {
	th := termTheme
	if light {
		th = termThemeLight
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.terms {
		t.setTheme(th)
	}
}

func (s *Service) OpenTerm(agent, window string, cols, rows int, light bool) (string, error) {
	tg, err := s.target(agent)
	if err != nil {
		return "", err
	}
	id := "t" + strconv.FormatInt(s.next.Add(1), 10)
	theme := termTheme
	if light {
		theme = termThemeLight
	}
	t := newTerm(id, agent, window, cols, rows, theme, s.emit)
	if window == tg.Agent {
		// The agent's own window: your keys there tell the daemon you're
		// at it (no screen is read).
		t.typing = rexattach.NewTyping(func(ended bool) {
			ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
			defer cancel()
			s.b.Keys(ctx, agent, ended)
		}, 0)
	}
	s.mu.Lock()
	s.terms[id] = t
	s.mu.Unlock()
	t.start(tg)
	return id, nil
}

func (s *Service) term(id string) *term {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terms[id]
}

// Resize sets a terminal's size (only the one on screen should: the window
// in Rex has one size, and the last to set it wins), with a cell's size in
// pixels (0 if unknown), which Rex gives programs that ask for it.
func (s *Service) Resize(id string, cols, rows, cellW, cellH int) {
	if t := s.term(id); t != nil && cols > 0 && rows > 0 {
		t.resize(cols, rows, max(cellW, 0), max(cellH, 0))
	}
}

// Shown says whether a terminal is on screen. Only the one on screen
// holds its window, so an agent whose terminal is kept alive off screen
// isn't taken for one you're at: its tasks go in (inbound auto/ask).
func (s *Service) Shown(id string, on bool) {
	if t := s.term(id); t != nil {
		t.shown(on)
	}
}

// CloseTerm detaches a terminal; the window keeps running in Rex.
func (s *Service) CloseTerm(id string) {
	s.mu.Lock()
	t := s.terms[id]
	delete(s.terms, id)
	s.mu.Unlock()
	if t != nil {
		t.stop()
	}
}

// streamHandler serves the "term" stream: the first frame names the
// terminal; then output flows to the frontend and input back.
func (s *Service) streamHandler(c *application.StreamConn) {
	defer c.Close()
	var hello struct {
		ID string `json:"id"`
	}
	if err := c.ReceiveJSON(&hello); err != nil {
		return
	}
	t := s.term(hello.ID)
	if t == nil {
		return
	}
	select {
	case t.conn <- c:
	default:
		return // a second stream for one terminal
	}
	for {
		b, err := c.Receive()
		if err != nil {
			return
		}
		t.input(b)
	}
}

// ---- machines

// Hosts are the other machines in mesh.yaml.
func (s *Service) Hosts() ([]Host, error) {
	hs, err := s.b.Hosts()
	out := []Host{}
	for _, h := range hs {
		out = append(out, Host{Name: h.Name, Target: h.Target, SSHArgs: nonNil(h.SSHArgs), ForwardLogin: h.ForwardLogin, Agents: nonNil(h.Agents)})
	}
	return out, err
}

// SSHTargets are the Host aliases in ~/.ssh/config, to choose from.
func (s *Service) SSHTargets() []SSHTarget {
	out := []SSHTarget{}
	for _, t := range s.b.SSHTargets() {
		out = append(out, SSHTarget{Alias: t.Alias, Host: t.Host})
	}
	return out
}

// AddHost sets up another machine over ssh, as the user there, and adds
// it to mesh.yaml (agentyard host add); again for one that's there updates
// it. Each step goes out as a "host-progress" event as it happens.
// Cancelling the call stops it.
func (s *Service) AddHost(ctx context.Context, name, target string, sshArgs []string) (Machine, error) {
	m, err := s.b.AddHost(ctx, ui.HostRequest{Name: name, Target: target, SSHArgs: sshArgs}, func(e progress.Event) {
		s.emit("host-progress", eventOf(e))
	})
	s.forceRefresh()
	return machineOf(m), err
}

// RemoveHost takes a machine out of mesh.yaml, with what names its agents
// here, and returns those places. Nothing changes on the machine: one with a
// space of ours, which would go with it, isn't removed here, as this app's
// question doesn't say so.
func (s *Service) RemoveHost(ctx context.Context, name string) ([]string, error) {
	hosts, err := s.b.Hosts()
	if err != nil {
		return nil, err
	}
	for _, h := range hosts {
		if h.Name == name && h.Space != "" {
			return nil, fmt.Errorf("everything of yours on %s goes with it: remove it with agentyard host remove %s, which says what that is", name, name)
		}
	}
	refs, err := s.b.RemoveHost(ctx, name, false, nil)
	s.forceRefresh()
	return nonNil(refs), err
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
