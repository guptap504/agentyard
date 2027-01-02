// Package app is what the app's features share: its state as signals, what
// moves it, calls to core off the main thread, and the points where a
// feature plugs in (Feature). The shell draws it; features import app, kit,
// keys, icon and core, and never each other or the shell.
//
// Everything here belongs to the main thread, but for Post.
package app

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/bugs"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// How wide the sidebar is unless the user changed it, and how narrow and how
// wide it gets; a line is beside it. What's beside that keeps besideSidebar,
// which the editor and the browser need for their two parts.
const (
	SidebarUsual, SidebarMin, SidebarMax float32 = 256, 224, 480

	besideSidebar = 500
)

// Options is what an App is made with.
type Options struct {
	Core *core.Core
	Keys keys.Map // this platform's unless set (tests)
	// Terminal makes a window's terminal.
	Terminal func(TerminalOptions) Terminal
	// Web makes a page in a web view (NewWeb).
	Web func(WebOptions) (Web, error)
	// Engine shows the web in the browser pane; nil has none.
	Engine Engine
	// Wake asks the main thread to run App.Drain, from any goroutine.
	Wake func()
	// ToFront shows the main window in front, making it again if it was
	// closed.
	ToFront func()
	// Quit quits the app; agents keep running.
	Quit func()
	// Bugs is where panics are written down; nil keeps none.
	Bugs *bugs.Log
	// Recovery keeps the editors' unsaved text; nil keeps none.
	Recovery *recovery.Store
	// OnBroken hears of each part that shows its fallback, for tests.
	OnBroken func(part string, p *ui.PanicError)
}

// App is the app's state and what features do with it. Read a signal with
// Get in a binding (a func, a Dynamic, an Effect) and Peek elsewhere; change
// them through the methods, but for the requests, which any feature sets.
type App struct {
	awaited map[string]bool // agents given a browser profile that the list hasn't yet (profiles.go)

	Core *core.Core
	Sys  native.System
	Keys keys.Map
	opts Options

	// Snap is the mesh as last read. Loaded is false until the first.
	Snap   *ui.Signal[core.Snapshot]
	Loaded *ui.Signal[bool]
	// Progress is the daemon's latest steps, oldest first.
	Progress *ui.Signal[[]progress.Event]
	View     *ui.Signal[View]
	agents   *ui.Signal[map[string]Open] // the state of each agent's tabs, by its address
	last     View                        // the view before (Back)
	setting  Kind                        // the settings' section that was open last
	// Task is a task for Messages to show, which sets it back to "".
	Task *ui.Signal[string]
	// NewResults is how many results the user hasn't looked at; the feature
	// of that name says.
	NewResults func() int
	// NextUp is what's scheduled next; the feature of that name says.
	NextUp func() []Note
	Recent *ui.Signal[[]string] // the agents the user was at last, the last first

	Dark     *ui.Signal[bool]    // the window is dark
	Theme    *ui.Signal[string]  // system, light or dark
	TermDark *ui.Signal[bool]    // the terminal stays dark in a light window
	TermSize *ui.Signal[float32] // every terminal's text size (ZoomTerm)
	// Term is the terminal on screen, nil on a pane, a page or another view.
	Term    *ui.Signal[*Term]
	Sidebar *ui.Signal[bool] // the sidebar shows
	// SidebarWidth is the one the user chose; SidebarAt is what it has.
	SidebarWidth *ui.Signal[float32]
	Folded       *ui.Signal[map[string]bool] // the agents whose subagents are folded away there; Fold sets it
	Awake        *ui.Signal[core.AwakeChanged]
	Update       *ui.Signal[core.UpdateInfo] // the self-updater, sooner than the snapshot has it
	Launcher     *ui.Signal[LauncherPrefs]
	// Recording: the settings record the launcher's shortcut, so nothing
	// may hold it. LauncherError is why it couldn't be taken.
	Recording     *ui.Signal[bool]
	LauncherError *ui.Signal[string]

	// Requests: setting one opens a dialog or sheet of the feature named,
	// which sets it back as it closes. This is how features reach each
	// other.
	AddProject     *ui.Signal[*AddProject]      // add
	AddMachine     *ui.Signal[*AddMachine]      // machines
	HostSheet      *ui.Signal[string]           // machines: a machine's details, by its name or ThisComputer
	RemoveMachine  *ui.Signal[string]           // machines: asks before it removes one, by its name
	AgentSettings  *ui.Signal[*AgentSettings]   // agent: also a subagent's, by its address
	MoreAgents     *ui.Signal[*MoreAgents]      // to add another coding agent, from a form
	AddSubagent    *ui.Signal[string]           // agent: the agent that a subagent is added to
	Schedule       *ui.Signal[*Schedule]        // scheduled: a scheduled task, to make or change
	RepoSpec       *ui.Signal[*RepoAsk]         // agent: what a project asks for before it starts; Ask and Look set it
	SignIn         *ui.Signal[*SignIn]          // agent: a login that's missing; Ask, SignInTo and SignInFor set it
	OpenFile       *ui.Signal[*OpenFile]        // editor: a file to show in an agent's editor
	OpenPage       *ui.Signal[*OpenPage]        // browser: an address to open in an agent's browser; Browse sets it
	StopAgentyard  *ui.Signal[bool]             // system
	DeleteData     *ui.Signal[bool]             // system: that stop deletes agentyard's data too
	Shortcuts      *ui.Signal[bool]             // system
	ImportSettings *ui.Signal[*Import]          // settings: a backup of them, before it's imported; PickBackup sets it
	Report         *ui.Signal[*ReportAsk]       // problem: a report of one; ReportProblem sets it
	Palette        *ui.Signal[bool]             // the shell
	Switcher       *ui.Signal[bool]             // the shell
	Files          *ui.Signal[bool]             // the shell: the files of the agent on screen, by name
	FindInFiles    *ui.Signal[bool]             // the shell: a text in those files
	Branches       *ui.Signal[bool]             // editor: the branches and worktrees of the agent on screen, to look at one
	places         *ui.Signal[map[string]Place] // what's looked at, by agent

	// Setup is this computer being set up again (CheckAgain): one at a time,
	// whichever form asked, and it goes on when that closes. SetUp is what
	// the last one changed, after which what a machine offers is read again.
	Setup *Call
	SetUp *ui.Signal[SetUp]

	// Recovered opens what the last run of the app left unsaved.
	Recovered *ui.Signal[bool]
	Recovery  *recovery.Store

	Features []Feature
	// ToView gives what the view on screen has for it (a terminal, a pane)
	// the keyboard, unless a dialog is open. The shell sets it.
	ToView func()
	// ToControls gives the keyboard to the window's own buttons, from a view
	// that keeps Tab (a terminal, an editor), and back to the view from
	// there. The shell sets it.
	ToControls func()

	ctx     *ui.Context // the main window's; nil while it's closed
	pages   []*OnPage   // what takes the keys on a page (Take)
	toasts  []ui.Toast  // waiting for one
	mu      sync.Mutex
	queue   []func()
	pending atomic.Int64
	seconds map[string]Second
	seq     map[string]int  // each agent's latest list of windows asked for
	due     map[string]bool // its windows or tab states are to be read again soon

	bugs catching // bugs.go

	askNext  []*RepoAsk // questions behind RepoSpec's
	signNext []*SignIn  // and behind SignIn's
	noLogin  string     // the harness whose missing login the user last cancelled at
	waiting  []*waiting // what toasts' buttons do once no dialog is open

	asking, mayQuit bool // MayQuit's: its question is open; it was answered with yes
	offs            []func()
}

// AddProject opens the add dialog on a machine ("" this one).
type AddProject struct {
	Host string
	Pick bool   // with the system's folder picker over it, here
	Kind string // what it starts at: KindProject (as ""), KindScratch or KindLead
}

// What an agent is, as its card's Kind says.
const (
	KindProject = string(spec.KindProject)
	KindScratch = string(spec.KindScratch)
	KindLead    = string(spec.KindOrchestrator)
)

// ThisComputer is this computer in App.HostSheet: no machine can be named so.
const ThisComputer = "this computer"

// MoreAgents opens what there is to add of the coding agents. Then gets the
// name of the one the user added.
type MoreAgents struct{ Then func(name string) }

// AddMachine opens the add-a-machine dialog with what to fill in. Update:
// set up again a machine that's there.
type AddMachine struct {
	Name, Target string
	SSHArgs      []string
	Update       bool
	Space        string // with Update: another folder there to use (core.OtherSpace)
}

// AgentSettings opens an agent's settings; Port, unless 0, is added to its
// ports there, for the user to save or not.
type AgentSettings struct {
	Agent string
	Port  int
}

// SetUp is the outcome of App.CheckAgain: how many have ended well, and what
// the last one said it changed.
type SetUp struct {
	Times int
	Said  string
}

// CheckAgain sets this computer up again, as after an administrator ran a
// command, and restarts the daemon. It may take minutes (it downloads what's
// missing); its steps are in Progress, with core.SetupAgent.
func (a *App) CheckAgain() {
	said := ""
	a.Setup.Run(func() (err error) { said, err = a.Core.Recheck(); return err }, func() {
		a.SetUp.Set(SetUp{a.SetUp.Peek().Times + 1, said})
	})
}

// OpenFile opens a file of an agent's project in its editor, at a line (from
// 1, 0 none). Path is relative to the project's folder, with forward slashes.
// Col is where in the line the caret goes and Len what's selected from there,
// in bytes: a text that was found. In is where, if not in the folder.
type OpenFile struct {
	Agent, Path string
	Line        int
	Col, Len    int
	In          Place
}

// LauncherPrefs is the launcher's shortcut, the one key the app takes in
// other apps too.
type LauncherPrefs struct {
	On   bool
	Keys string // "Alt+Shift+Space"
}

// SetLauncher keeps them; the launcher follows the signal.
func (a *App) SetLauncher(p LauncherPrefs) {
	core.SetPref(a.Core, "launcher", p)
	a.Launcher.Set(p)
}

func always[T any](v T) *ui.Signal[T] { return ui.NewSignalFunc(v, nil) }

// New makes the app's state on a core. Start follows it; Close stops that.
func New(o Options) *App {
	c := o.Core
	if o.Keys == (keys.Map{}) {
		o.Keys = keys.Here
	}
	a := &App{
		Core: c, Sys: c.System(), Keys: o.Keys, opts: o,
		Snap: always(c.Now()), Loaded: ui.NewSignal(false), Progress: always[[]progress.Event](nil),
		View: ui.NewSignal(View{Kind: Home}), agents: always(map[string]Open{}), Task: ui.NewSignal(""),
		NewResults: func() int { return 0 }, Recent: always(core.Pref[[]string](c, recentPref, nil)), Dark: ui.NewSignal(false), Theme: ui.NewSignal(""), TermDark: ui.NewSignal(false), TermSize: ui.NewSignal(TermSize), Term: ui.NewSignal[*Term](nil), OpenFile: ui.NewSignal[*OpenFile](nil), OpenPage: ui.NewSignal[*OpenPage](nil),
		Sidebar: ui.NewSignal(true), SidebarWidth: ui.NewSignal(SidebarUsual), Awake: ui.NewSignal(core.AwakeChanged{Mode: c.KeepAwakeMode(), Reason: c.Awake(), Closed: c.KeepAwakeClosed()}),
		Recording: ui.NewSignal(false), LauncherError: ui.NewSignal(""), Update: ui.NewSignal(c.Update()), Launcher: ui.NewSignal(LauncherPrefs{}),
		AddProject: ui.NewSignal[*AddProject](nil), AddMachine: ui.NewSignal[*AddMachine](nil),
		HostSheet: ui.NewSignal(""), RemoveMachine: ui.NewSignal(""), AgentSettings: ui.NewSignal[*AgentSettings](nil), MoreAgents: ui.NewSignal[*MoreAgents](nil), AddSubagent: ui.NewSignal(""), Schedule: ui.NewSignal[*Schedule](nil), Folded: always(core.Pref(c, foldedPref, map[string]bool{})), RepoSpec: ui.NewSignal[*RepoAsk](nil), SignIn: ui.NewSignal[*SignIn](nil), StopAgentyard: ui.NewSignal(false), DeleteData: ui.NewSignal(false),
		Shortcuts: ui.NewSignal(false), ImportSettings: ui.NewSignal[*Import](nil), Report: ui.NewSignal[*ReportAsk](nil), Palette: ui.NewSignal(false), Switcher: ui.NewSignal(false), Files: ui.NewSignal(false), FindInFiles: ui.NewSignal(false), Branches: ui.NewSignal(false), places: always(map[string]Place{}),
		ToView: func() {}, ToControls: func() {}, seconds: map[string]Second{}, seq: map[string]int{}, due: map[string]bool{},
	}
	a.readPrefs()
	a.Recovered, a.Recovery = ui.NewSignal(false), o.Recovery
	if a.Recovery == nil {
		a.Recovery = recovery.Open("")
	}
	if a.bugs = (catching{log: o.Bugs, told: map[string]time.Time{}}); o.Bugs == nil {
		a.bugs.log = bugs.Open("", c.Info().Version)
	}
	a.Setup, a.SetUp = a.NewCall(), ui.NewSignal(SetUp{})
	for agent, panes := range core.Pref(c, "panes", map[string][]Pane{}) {
		a.agents.Peek()[agent] = Open{Panes: panes}
	}
	return a
}

// readPrefs takes the user's choices as they're kept, at first and after an
// import.
func (a *App) readPrefs() {
	c := a.Core
	a.Theme.Set(c.Theme())
	a.TermDark.Set(core.Pref(c, "terminal-dark", false))
	a.TermSize.Set(min(MaxTermSize, max(MinTermSize, core.Pref(c, "terminal-size", TermSize))))
	a.Sidebar.Set(core.Pref(c, "sidebar", true))
	a.SidebarWidth.Set(min(SidebarMax, max(SidebarMin, core.Pref(c, "sidebar-width", SidebarUsual))))
	a.Launcher.Set(core.Pref(c, "launcher", LauncherPrefs{On: true, Keys: "Alt+Shift+Space"}))
}

// Import is a backup of settings that was read, and what importing it would
// do.
type Import struct {
	From *core.Backup
	Plan core.ImportPlan
}

// PickBackup asks for a backup's file, and then whether to import it.
func (a *App) PickBackup() {
	over := kit.TopDialog()
	Go(a, func() (*Import, error) {
		files, err := a.Sys.PickFiles("A backup of agentyard's settings", "", false)
		if err != nil || len(files) == 0 {
			return nil, err
		}
		b, p, err := a.Core.OpenBackup(files[0])
		return &Import{b, p}, err
	}, func(i *Import, err error) {
		if err != nil {
			a.Fail("Importing settings", err)
		} else if i != nil {
			a.CloseToast("act:Importing settings")
			a.question(over, "import", "A backup to import", func() {
				a.ImportSettings.Set(i)
			}, func() {})
		}
	})
}

// Start follows core's events and starts the features. Core's Run may come
// before or after.
func (a *App) Start() {
	On(a, func(e core.SnapshotChanged) { a.took(e.Snapshot) })
	On(a, func(e core.Progress) { a.step(e.Event) })
	On(a, func(e core.WindowsChanged) { a.soon("windows ", e.Agent, a.relist) })
	On(a, func(e core.TabStateChanged) { a.soon("tabs ", e.Agent, a.readTabs) })
	On(a, func(e core.AwakeChanged) { a.Awake.Set(e) })
	On(a, func(e core.UpdateChanged) { a.Update.Set(e.Update) })
	On(a, func(core.PrefsChanged) { a.readPrefs() })
	for _, f := range a.Features {
		if f.Start != nil {
			f.Start()
		}
	}
}

// Close stops following core.
func (a *App) Close() {
	if q := a.SignIn.Peek(); q != nil {
		q.close() // the daemon ends a sign-in that nobody follows
	}
	for _, off := range a.offs {
		off()
	}
	a.offs = nil
}

// On has fn get core's events of a type, on the main thread, until the app
// closes. Call it in a feature's constructor or Start.
func On[E core.Event](a *App, fn func(E)) {
	a.offs = append(a.offs, core.On(a.Core, func(e E) { a.Post(func() { fn(e) }) }))
}

// ---- reading

// Agent is an agent as last seen, or nil. It follows the snapshot.
func (a *App) Agent(address string) *core.Agent {
	s := a.Snap.Get()
	return s.Agent(address)
}

// PeekAgent is Agent outside a binding.
func (a *App) PeekAgent(address string) *core.Agent {
	s := a.Snap.Peek()
	return s.Agent(address)
}

// OfAgent is a binding's value read from an agent, zero while there's no
// such agent: ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { … })).
func OfAgent[T any](a *App, address string, fn func(*core.Agent) T) func() T {
	return func() T {
		if x := a.Agent(address); x != nil {
			return fn(x)
		}
		var zero T
		return zero
	}
}

// Tabs is the state of an agent's tabs. It follows it.
func (a *App) Tabs(agent string) Open { return a.agents.Get()[agent] }

// PeekTabs is Tabs outside a binding.
func (a *App) PeekTabs(agent string) Open { return a.agents.Peek()[agent] }

// Held are the tasks waiting for the user.
func Held(s core.Snapshot) []wire.Task {
	return slices.DeleteFunc(slices.Clone(s.Tasks), func(t wire.Task) bool { return t.Held == "" })
}

// ---- the main thread

// Post runs fn on the main thread soon, in the order posted. Any goroutine
// may call it.
func (a *App) Post(fn func()) {
	a.mu.Lock()
	a.queue = append(a.queue, fn)
	first := len(a.queue) == 1
	a.mu.Unlock()
	if first && a.opts.Wake != nil {
		a.opts.Wake()
	}
}

// Drain runs what was posted. The main package's Wake and the tests call it
// on the main thread.
func (a *App) Drain() {
	for {
		a.mu.Lock()
		q := a.queue
		a.queue = nil
		a.mu.Unlock()
		if len(q) == 0 {
			return
		}
		for _, fn := range q {
			ui.Catch(fn) // the others go on
		}
	}
}

// Pending is how many calls are under way or posted, for tests.
func (a *App) Pending() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return int(a.pending.Load()) + len(a.queue)
}

// Attach gives the app its window's context, and nil as the window closes.
// The shell calls it.
func (a *App) Attach(c *ui.Context) {
	a.ctx = c
	for _, w := range a.waiting { // its toast went with the window
		a.Post(w.drop)
	}
	a.waiting = nil
	if ts := a.toasts; c != nil && len(ts) > 0 {
		a.toasts = nil
		a.Post(func() { // not as its view is made
			for _, t := range ts {
				a.Toast(t)
			}
		})
	}
}

// Window is the main window's context (its clipboard, clock and
// announcements), nil while it's closed.
func (a *App) Window() *ui.Context { return a.ctx }

// TakeFocus gives what a view just made the keyboard, once: after the frame
// that shows it, and under a dialog once that has closed, which would lose
// what's typed in it. (AutoFocus takes it from a dialog, and AfterFrame alone
// takes it back from where the user put it.) take is false while there's
// nothing to give it to, and still once there won't be. Call it in a view.
func (a *App) TakeFocus(still, take func() bool) {
	done := false
	ui.AfterFrame(func() {
		switch {
		case done:
		case !still():
			done = true
		case a.ctx != nil && !a.ctx.FocusInOverlay() && !a.dialogOpen():
			done = take()
		}
	})
}

// Quit quits the app; agents keep running.
func (a *App) Quit() { a.opts.Quit() }
