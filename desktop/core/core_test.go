package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

var _ Sessions = (*cli.GUI)(nil)

type rig struct {
	*Core
	daemon *coretest.Fake
	sys    *nativetest.Fake
	mu     sync.Mutex
	got    []Event
}

// start is an app on a fake daemon and system; it isn't running yet.
func start(t *testing.T, change ...func(*Options)) *rig {
	t.Helper()
	r := &rig{daemon: coretest.New(), sys: &nativetest.Fake{}}
	o := Options{Backend: r.daemon, Sessions: r.daemon, System: r.sys, CLIPath: "agentyard", CLIBuild: "app", Version: "1.0.0"}
	for _, f := range change {
		f(&o)
	}
	r.Core = New(o)
	r.Subscribe(func(e Event) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.got = append(r.got, e)
	})
	t.Cleanup(r.Close)
	return r
}

func events[E Event](r *rig) []E {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []E
	for _, e := range r.got {
		if e, ok := e.(E); ok {
			out = append(out, e)
		}
	}
	return out
}

func wait(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited for " + what)
		}
	}
}

// While StopAgentyard runs, what's asked of an agent (one may still show as
// running) is refused: each would start a daemon again.
func TestNothingStartsADaemonWhileStopping(t *testing.T) {
	quit := make(chan struct{})
	r := start(t, func(o *Options) { o.Quit = func() { close(quit) } })
	release := r.daemon.Hold("Down")
	done := make(chan error, 1)
	go func() { done <- r.StopAgentyard() }()
	wait(t, "down", func() bool { return r.daemon.Called("Down") })
	for what, err := range map[string]error{
		"open":        second(r.Open("web")),
		"shell":       second(r.NewShell("web")),
		"start":       second(r.Start()),
		"stop":        r.Stop("web"),
		"restart":     r.Restart("web"),
		"second stop": r.StopAgentyard(),
	} {
		if !errors.Is(err, ErrStopping) {
			t.Errorf("%s: %v", what, err)
		}
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := r.daemon.Calls(); len(got) != 1 {
		t.Errorf("reached the daemon while it stopped: %q", got)
	}
	if l := events[Stopping](r); len(l) < 3 || l[len(l)-1].Line != "agentyard stopped" {
		t.Errorf("lines %v", l)
	}
	<-quit
}

func second[T any](_ T, err error) error { return err }

// A failed stop leaves the app usable.
func TestStopAgentyardFails(t *testing.T) {
	r := start(t)
	r.daemon.Fail("Down", errors.New("no"))
	if r.StopAgentyard() == nil {
		t.Fatal("no error")
	}
	if _, err := r.Open("web"); err != nil {
		t.Fatal(err)
	}
}

func cues(r *rig) (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.got {
		switch e := e.(type) {
		case WindowsChanged:
			out = append(out, "windows "+e.Agent)
		case TabStateChanged:
			out = append(out, "tabs "+e.Agent)
		case Progress:
			out = append(out, "progress "+e.Step)
		}
	}
	return out
}

// The daemon's cues that tabs or ports changed go out as such, only for an
// agent open here and never as progress; a new subscription (the daemon
// restarted) sends one of each for every open agent.
func TestCues(t *testing.T) {
	r := start(t)
	r.every.eventsRetry = time.Millisecond
	for _, a := range []string{"web", "api"} {
		if _, err := r.Open(a); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() { r.followProgress(); close(done) }()
	wait(t, "a subscription", func() bool { return r.daemon.Listeners() == 1 })
	for _, e := range []progress.Event{
		{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabsChanged},
		{Agent: "docs", Op: progress.OpTabs, Step: progress.StepTabsChanged},
		{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabState},
		{Agent: "web", Op: progress.OpPorts, Step: progress.StepPortsChanged},
		{Agent: "docs", Op: progress.OpPorts, Step: progress.StepPortsChanged},
		{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabs},
	} {
		r.daemon.Push(e)
	}
	want := []string{"windows api", "windows web", "tabs api", "tabs web", "windows web", "tabs web", "progress tabs"}
	wait(t, "the cues", func() bool { return len(cues(r)) >= len(want) })
	if got := cues(r); !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	r.Close()
	<-done
}

// The checks of what an agent had others do fail for good: that's told once,
// by the last of what it was told, and never what was so at the start.
func TestChecksFailed(t *testing.T) {
	r := start(t)
	set := func(checks ...string) {
		r.daemon.Update(func(m *coretest.Mesh) {
			for i, c := range checks {
				id := fmt.Sprintf("t-%d", 90+i)
				at := slices.IndexFunc(m.Snap.Tasks, func(x wire.Task) bool { return x.TaskID == id })
				if at < 0 {
					at = len(m.Snap.Tasks)
					m.Snap.Tasks = append(m.Snap.Tasks, wire.Task{TaskID: id, From: wire.CheckSender, To: "web", Status: "completed", Created: fmt.Sprintf("2026-12-28T10:0%d:00Z", i)})
				}
				m.Snap.Tasks[at].Check, m.Snap.Tasks[at].CheckNote = c, "web: npm test failed (exit 1)"
			}
		})
		r.Snapshot()
	}
	set("failed")
	set("failed", "fixing")
	set("failed", "fixing", "fixing")
	if e := events[ChecksFailed](r); len(e) != 0 {
		t.Fatalf("told %v", e)
	}
	set("failed", "failed", "failed")
	set("failed", "failed", "failed")
	if e := events[ChecksFailed](r); len(e) != 1 || e[0] != (ChecksFailed{"web", "t-92", "web: npm test failed (exit 1)"}) {
		t.Errorf("told %v", e)
	}
	set("failed", "failed", "failed", "fixing")
	set("failed", "failed", "failed", "passed")
	if e := events[ChecksFailed](r); len(e) != 1 {
		t.Errorf("told %v", e)
	}
}

func TestSnapshotEvents(t *testing.T) {
	r := start(t)
	r.Snapshot()
	if n := len(events[SnapshotChanged](r)); n != 1 {
		t.Fatalf("%d snapshots pushed", n)
	}
	if h := events[TaskHeld](r); len(h) != 2 {
		t.Errorf("held %v", h) // the sample's two, once
	}
	r.Snapshot()
	if n := len(events[SnapshotChanged](r)); n != 1 {
		t.Error("an unchanged mesh was pushed again")
	}
	if len(events[AgentBlocked](r))+len(events[AgentFailed](r)) != 0 {
		t.Error("what was so at the start isn't news")
	}
	r.daemon.SetState("web", state.Blocked, "question")
	r.daemon.SetState("docs", state.Error, "start_timeout")
	s := r.Snapshot()
	if b := events[AgentBlocked](r); len(b) != 1 || b[0].Agent != "web" {
		t.Errorf("blocked %v", b)
	}
	if f := events[AgentFailed](r); len(f) != 1 || f[0] != (AgentFailed{"docs", "start timeout"}) {
		t.Errorf("failed %v", f)
	}
	if a := s.Agent("web").Attention; a != "blocked: question" {
		t.Errorf("attention %q", a)
	}
	if len(events[TaskHeld](r)) != 2 {
		t.Error("a held task was announced twice")
	}
}

// An agent that finishes while you look elsewhere is marked until you look.
func TestUnseen(t *testing.T) {
	r := start(t)
	r.Snapshot()
	r.Viewing("docs")
	r.daemon.SetState("web", state.Idle, "")
	if s := r.Snapshot(); !s.Agent("web").Unseen {
		t.Fatal("web isn't marked")
	}
	r.Viewing("web")
	if s := r.Now(); s.Agent("web").Unseen {
		t.Error("web is still marked while you look at it")
	}
	r.daemon.SetState("web", state.Working, "")
	r.Snapshot()
	r.daemon.SetState("web", state.Idle, "")
	if s := r.Snapshot(); s.Agent("web").Unseen {
		t.Error("marked though you watched")
	}
}

func TestSubscribe(t *testing.T) {
	r := start(t)
	n := 0
	off := On(r.Core, func(TaskHeld) { n++ })
	r.emit(TaskHeld{})
	r.emit(Stopping{})
	off()
	r.emit(TaskHeld{})
	if n != 1 {
		t.Errorf("heard %d", n)
	}
}

func TestURLs(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://localhost:5173": true, "http://127.0.0.1:8080/x": true, "http://[::1]:3000": true,
		"http://10.0.0.5:5173": false, "file:///etc/passwd": false, "http://localhost": false,
		"http://me@localhost:80": false, "javascript:alert(1)": false,
	} {
		if loopbackURL(raw) != ok {
			t.Errorf("port %s: %v", raw, !ok)
		}
	}
	r := start(t)
	for raw, ok := range map[string]bool{
		"https://example.com/x": true, "http://example.com": true, "https:///x": false, "file:///etc/passwd": false,
		"x-apple.systempreferences:x": false, "javascript:alert(1)": false, "mailto:a@example.com": false, "/tmp/x": false, "": false,
	} {
		if err := r.OpenURL(raw); (err == nil) != ok {
			t.Errorf("link %q: %v", raw, err)
		}
	}
	if len(r.sys.Opened()) != 2 {
		t.Errorf("opened %q", r.sys.Opened())
	}
}

func TestOpenAndAttach(t *testing.T) {
	r := start(t)
	if _, err := r.Attach("web", "w-web"); err == nil {
		t.Error("attached to an agent that isn't open")
	}
	o, err := r.Open("web")
	if err != nil || len(o.Windows) != 2 || !o.Windows[0].Agent {
		t.Fatalf("%+v %v", o, err)
	}
	own, _ := r.Attach("web", o.Agent)
	sh, _ := r.Attach("web", "sh-web")
	if !own.Own || own.Typing == nil || sh.Own || sh.Typing != nil {
		t.Errorf("own %+v shell %+v", own, sh)
	}
	if own.Asks || sh.Asks {
		t.Error("it takes work, and its window is said to ask something")
	}
	r.daemon.SetState("web", state.Starting, "") // as when it shows whether it trusts the folder
	if at, _ := r.Attach("web", o.Agent); !at.Asks {
		t.Error("what was typed before would answer what its harness asks first")
	} else {
		at.Typing.Close()
	}
	if at, _ := r.Attach("web", "sh-web"); at.Asks {
		t.Error("its shell asks nothing")
	}
	own.Typing.Close()
	w, err := r.NewShell("web")
	if err != nil || w.ID == "" {
		t.Fatal(err)
	}
	if err := r.CloseWindow("web", w.ID); err != nil {
		t.Error(err)
	}
	if err := r.Stop("web"); err != nil {
		t.Error(err)
	}
	if _, err := r.Windows("web"); err == nil {
		t.Error("a stopped agent is still open")
	}
}

func TestPrefs(t *testing.T) {
	dir := t.TempDir()
	r := start(t, func(o *Options) { o.StateDir = dir })
	if Pref(r.Core, "sidebar", true) != true {
		t.Error("the default")
	}
	SetPref(r.Core, "sidebar", false)
	r.SetTheme("dark")
	r.SetTheme("pink")
	wait(t, "the file", func() bool {
		again := start(t, func(o *Options) { o.StateDir = dir })
		return !Pref(again.Core, "sidebar", true) && again.Theme() == "dark"
	})
}

// ---- updates and the daemon

func daemon(r *rig, build string, older bool) {
	r.daemon.Update(func(m *coretest.Mesh) {
		d := *m.Snap.Daemon
		d.Build = build
		m.Snap.Daemon, m.Snap.DaemonOlder = &d, older
	})
}

func run(t *testing.T, r *rig) {
	t.Helper()
	r.Run()
	<-r.started
}

func restarts(r *rig) (n int) {
	for _, c := range r.daemon.Calls() {
		if c == "RestartDaemon" {
			n++
		}
	}
	return n
}

// The first start of a new version replaces the older daemon, once, and says
// so once; the next start of the same version leaves another's daemon alone.
func TestFirstStartOfAVersion(t *testing.T) {
	dir := t.TempDir()
	v := func(v string) *rig {
		r := start(t, func(o *Options) { o.StateDir, o.Version = dir, v })
		daemon(r, "other", true)
		run(t, r)
		return r
	}
	r := v("1.0.0") // the first of all: the daemon may be the earlier app's
	if restarts(r) != 1 || r.Update().Updated != "" {
		t.Errorf("first: %d restarts, %+v", restarts(r), r.Update())
	}
	saved(t, dir, "1.0.0")
	r = v("1.1.0")
	if restarts(r) != 1 || r.Update().Updated != "1.0.0" {
		t.Errorf("updated: %d restarts, %+v", restarts(r), r.Update())
	}
	r.DismissUpdateNote()
	if r.Update().Updated != "" {
		t.Error("the note stays")
	}
	saved(t, dir, "1.1.0")
	r = v("1.1.0")
	if restarts(r) != 0 || r.Update().Updated != "" {
		t.Errorf("again: %d restarts, %+v", restarts(r), r.Update())
	}
	if !r.Snapshot().DaemonOlder {
		t.Error("the snapshot doesn't say the daemon is another build")
	}
}

// saved waits for the last version to be on disk.
func saved(t *testing.T, dir, v string) {
	t.Helper()
	wait(t, "the last version kept", func() bool {
		return Pref(New(Options{StateDir: dir}), lastVersion, "") == v
	})
}

// After an update that was undone, the newer version's daemon is replaced
// with the app's own, and a failure shows.
func TestUndoneUpdate(t *testing.T) {
	r := start(t)
	SetPref(r.Core, lastVersion, "1.0.0")
	r.sys.Undone = "1.1.0"
	daemon(r, "newer", true)
	r.daemon.Fail("RestartDaemon", errors.New("it won't go"))
	run(t, r)
	if u := r.Update(); restarts(r) != 1 || u.RolledBack != "1.1.0" || u.Updated != "" {
		t.Errorf("%d restarts, %+v", restarts(r), u)
	}
}

// Once an update has put the next version's agentyard in place, a daemon
// that stops comes back as the next version's, under this app. It's kept,
// the app asks for its own restart, and nothing restarts the daemon again.
func TestInstalledNotRelaunched(t *testing.T) {
	defer func(f func(string) string) { buildOf = f }(buildOf)
	buildOf = func(string) string { return "next" }
	r := start(t)
	SetPref(r.Core, lastVersion, "1.0.0")
	daemon(r, "app", false)
	run(t, r)
	r.sys.InstallUpdate()
	wait(t, "installed", func() bool { return r.Now().Update.Installed })
	if s := r.Snapshot(); s.Relaunch || s.DaemonOlder {
		t.Errorf("the app's own daemon still runs: %v %v", s.Relaunch, s.DaemonOlder)
	}
	// The daemon stopped, and an agent's start brought up the next one's.
	daemon(r, "next", true)
	s := r.Snapshot()
	if !s.Relaunch || s.DaemonOlder {
		t.Errorf("relaunch %v, daemon older %v", s.Relaunch, s.DaemonOlder)
	}
	if _, err := r.RestartDaemon(); !errors.Is(err, ErrRelaunch) {
		t.Errorf("restart: %v", err)
	}
	if _, err := r.Open("web"); err != nil {
		t.Error("the app no longer works:", err)
	}
	if restarts(r) != 0 {
		t.Error("the daemon was restarted")
	}
	// The app restarts as the next version: its own daemon runs already.
	n := start(t, func(o *Options) { o.Version, o.CLIBuild = "1.1.0", "next" })
	SetPref(n.Core, lastVersion, "1.0.0")
	daemon(n, "next", false)
	run(t, n)
	if restarts(n) != 0 {
		t.Error("the next version restarted its own daemon")
	}
}

// A second start says so once another version's files are in place, as
// after opening a newer AppImage while the app runs.
func TestStartedAgain(t *testing.T) {
	defer func(f func(string) string) { buildOf = f }(buildOf)
	build := ""
	buildOf = func(string) string { return build }
	r := start(t)
	run(t, r)
	for _, build = range []string{"", "app"} {
		if r.StartedAgain(); r.Now().Update.Installed {
			t.Errorf("build %q: installed", build)
		}
	}
	build = "next"
	if r.StartedAgain(); !r.Now().Update.Installed {
		t.Error("not installed")
	}
}

// Where the update waits until the app quits (macOS), nothing changes but
// that it's installed.
func TestInstalledStaged(t *testing.T) {
	defer func(f func(string) string) { buildOf = f }(buildOf)
	buildOf = func(string) string { return "app" }
	r := start(t)
	run(t, r)
	r.sys.InstallUpdate()
	wait(t, "installed", func() bool { return r.Now().Update.Installed })
	if _, err := r.RestartDaemon(); err != nil {
		t.Error(err)
	}
}

func TestUpdaterState(t *testing.T) {
	r := start(t)
	run(t, r)
	r.sys.FindUpdate("1.2.0", time.Now())
	if u := r.Update(); u.Available != "1.2.0" || !u.AutoCheck || u.AutoDownload {
		t.Errorf("%+v", u)
	}
	r.SetAutoUpdate(false, true)
	if u := r.Update(); u.AutoCheck || !u.AutoDownload {
		t.Errorf("%+v", u)
	}
}

// ---- macOS permissions

func TestGuideMac(t *testing.T) {
	ctx := context.Background()

	// The daemon's answer ends the guide, which is for the agents' app.
	r := start(t)
	r.every.macPoll = time.Millisecond
	var app, name string
	r.sys.Guide = func(ctx context.Context, p native.Permission, a, n string) (bool, error) {
		app, name = a, n
		r.daemon.Update(func(m *coretest.Mesh) { m.Mac.ScreenRecording = true })
		<-ctx.Done()
		return false, ctx.Err()
	}
	g, err := r.GuideMac(ctx, native.ScreenRecording)
	if err != nil || !g.Granted || app != "/Applications/Example Terminal.app" || name != "Example Terminal" {
		t.Errorf("%+v %v for %q %q", g, err, app, name)
	}

	// Granted already: no guide.
	r.sys.Guide = func(context.Context, native.Permission, string, string) (bool, error) {
		t.Error("a guide for what's granted")
		return false, nil
	}
	if g, err := r.GuideMac(ctx, native.Accessibility); err != nil || !g.Granted {
		t.Errorf("%+v %v", g, err)
	}

	// This app has it, the agents' doesn't: by hand.
	r = start(t)
	r.sys.Guide = func(context.Context, native.Permission, string, string) (bool, error) { return true, nil }
	g, err = r.GuideMac(ctx, native.ScreenRecording)
	if err != nil || g.Granted || !g.Manual || !slices.Equal(r.sys.Settings, []native.Permission{native.ScreenRecording}) {
		t.Errorf("%+v %v, pages %v", g, err, r.sys.Settings)
	}

	// The user closed it.
	r.sys.Guide = func(context.Context, native.Permission, string, string) (bool, error) { return false, nil }
	if g, err := r.GuideMac(ctx, native.ScreenRecording); err != nil || g.Granted || g.Manual {
		t.Errorf("%+v %v", g, err)
	}

	// No app known, and not a Mac.
	r.daemon.Update(func(m *coretest.Mesh) { m.Mac.App = "" })
	if _, err := r.GuideMac(ctx, native.ScreenRecording); !errors.Is(err, ErrNoApp) {
		t.Error(err)
	}
	r.daemon.Update(func(m *coretest.Mesh) { m.Mac = nil })
	if _, err := r.GuideMac(ctx, native.ScreenRecording); !errors.Is(err, errors.ErrUnsupported) {
		t.Error(err)
	}
}

// ---- watching a project

type counter struct {
	mu sync.Mutex
	n  int
}

func (c *counter) add()     { c.mu.Lock(); c.n++; c.mu.Unlock() }
func (c *counter) get() int { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

func TestWatchProject(t *testing.T) {
	r := start(t)
	r.Snapshot()
	var c counter
	stop := r.WatchProject("web", "", c.add)
	wait(t, "the first call", func() bool { return c.get() == 1 })
	r.sys.FolderChanged()
	if c.get() != 2 {
		t.Error("a change in the folder wasn't said")
	}
	stop()
	r.sys.FolderChanged() // before the watch has ended
	if c.get() != 2 {
		t.Error("a change was said after the stop")
	}

	// On another machine: never this machine's folder, even one that's here.
	var far counter
	defer r.WatchProject("infra@devbox", "", far.add)()
	wait(t, "a poll", func() bool { return far.get() == 1 })
	if len(r.sys.Watched()) != 1 {
		t.Errorf("watched %q", r.sys.Watched())
	}
	r.WatchProject("lead", "", func() { t.Error("an orchestrator has no project") })()

	// Its repo's HEAD and index are elsewhere: polled beside the watch.
	repo := t.TempDir()
	in := filepath.Join(repo, "pkg", "web")
	tree := filepath.Join(t.TempDir(), "tree")
	none := t.TempDir()
	for _, d := range []string{in, tree, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(tree, ".git"), []byte("gitdir: elsewhere\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]bool{repo: false, none: false, in: true, tree: true} {
		if got := gitElsewhere(dir); got != want {
			t.Errorf("git elsewhere for %s: %v", dir, got)
		}
	}
	r = start(t)
	r.every.watchPoll = time.Millisecond
	r.daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if m.Snap.Cards[i].Address == "web" {
				m.Snap.Cards[i].Path = &in
			}
		}
	})
	r.Snapshot()
	var e counter
	stop = r.WatchProject("web", "", e.add)
	wait(t, "polls beside the watch", func() bool { return e.get() > 5 && len(r.sys.Watched()) == 1 })
	stop()

	// It can't be watched: polled, and the watch tried again.
	r = start(t)
	r.every.watchPoll, r.every.watchRetry = time.Millisecond, 5*time.Millisecond
	r.Snapshot()
	r.sys.WatchErr = errors.New("too many files")
	var p counter
	stop = r.WatchProject("web", "", p.add)
	wait(t, "polls and new tries", func() bool { return p.get() > 3 && len(r.sys.Watched()) > 2 })
	stop()
}

// Setting this machine up again tells its steps, as the daemon's first start
// does.
func TestRecheckTellsItsSteps(t *testing.T) {
	r := start(t)
	said, err := r.Recheck()
	if err != nil || said != "Nothing changed." {
		t.Fatalf("%q, %v", said, err)
	}
	wait(t, "the steps", func() bool {
		n := 0
		for _, e := range events[Progress](r) {
			if e.Agent == SetupAgent && e.Step == "smolvm" {
				n++
			}
		}
		return n == 2
	})
}

// A mesh that can't be read for a while (a typo in mesh.yaml, a daemon that
// doesn't answer) takes no agent off the screen, and isn't news of any.
func TestSnapshotFailsForAWhile(t *testing.T) {
	r := start(t)
	before := r.Snapshot()
	r.daemon.Fail("Snapshot", errors.New("mesh.yaml:1: no"))
	s := r.Snapshot()
	if s.Error != "mesh.yaml:1: no" || len(s.Agents) != len(before.Agents) || s.Daemon == nil {
		t.Errorf("%d agents, daemon %v, error %q", len(s.Agents), s.Daemon, s.Error)
	}
	r.daemon.Fail("Snapshot", nil)
	if s = r.Snapshot(); s.Error != "" || len(s.Agents) != len(before.Agents) {
		t.Errorf("after: %d agents, error %q", len(s.Agents), s.Error)
	}
	if n := len(events[AgentFailed](r)) + len(events[AgentBlocked](r)); n != 0 {
		t.Errorf("%d notifications", n)
	}
}

// A daemon that died is started again, with the agents left on screen; one
// that keeps dying is let be, and said.
func TestDaemonDies(t *testing.T) {
	r := start(t)
	before := r.Snapshot()
	for i := range 3 {
		release := r.daemon.Hold("EnsureDaemon")
		r.daemon.Die()
		if s := r.Snapshot(); !s.DaemonStarting || s.Daemon != nil || len(s.Agents) != len(before.Agents) || s.Agents[0].State != before.Agents[0].State {
			t.Errorf("death %d: %+v", i, s)
		}
		release()
		wait(t, "the daemon", func() bool { return r.Now().Daemon != nil })
	}
	r.daemon.Die()
	if s := r.Snapshot(); s.DaemonStarting || s.DaemonStartError == "" {
		t.Errorf("the fourth: %+v", s)
	}
}

// One that's looked at just as it ends, which isn't dead yet, is started
// again too.
func TestDaemonSeenDying(t *testing.T) {
	r := start(t)
	r.Snapshot()
	r.daemon.Gone(true)
	if s := r.Snapshot(); s.Daemon != nil {
		t.Fatalf("%+v", s.Daemon)
	}
	r.daemon.Die()
	wait(t, "the daemon", func() bool { return r.Snapshot().Daemon != nil })
}

// A byte order mark isn't in the text, and stays the file's.
func TestByteOrderMark(t *testing.T) {
	r := start(t)
	r.daemon.Update(func(m *coretest.Mesh) {
		m.Files = map[string]map[string]string{"web": {"a.cs": "\ufeffone\r\n", "b.txt": "\ufeffx"}}
	})
	f, err := r.FileRead("web", "", "a.cs")
	if err != nil || f.Content != "one\r\n" {
		t.Fatalf("read %q, %v", f.Content, err)
	}
	if w, err := r.FileWrite("web", "a.cs", "zero\r\none\r\n", &f.Stat); err != nil || w.Conflict {
		t.Fatalf("%+v, %v", w, err)
	}
	r.daemon.Update(func(m *coretest.Mesh) {
		if got := m.Files["web"]["a.cs"]; got != "\ufeffzero\r\none\r\n" {
			t.Errorf("wrote %q", got)
		}
		m.Files["web"]["a.cs"] = "none"
	})
	// Another program took it out.
	f, _ = r.FileRead("web", "", "a.cs")
	r.FileWrite("web", "a.cs", "none now", &f.Stat)
	r.daemon.Update(func(m *coretest.Mesh) {
		if got := m.Files["web"]["a.cs"]; got != "none now" {
			t.Errorf("wrote %q", got)
		}
	})
}

// The terminals on another machine have a connection of their own: it's looked
// at when the machine's link goes down and when it's back, and only then.
func TestTerminalsWayIsLookedAt(t *testing.T) {
	r := start(t)
	up := func(on bool) {
		r.daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Links {
				m.Snap.Links[i].Up = on
			}
		})
		r.refresh(false)
	}
	looks := func() int {
		n := 0
		for _, c := range r.daemon.Calls() {
			if strings.HasPrefix(c, "CheckWay") {
				n++
			}
		}
		return n
	}
	up(true)
	up(false) // no terminal is open there
	up(true)
	back := func() int { return len(events[HostBack](r)) }
	if _, err := r.Open("infra@devbox"); err != nil {
		t.Fatal(err)
	}
	if n := looks(); n != 0 {
		t.Fatalf("%d looks before anything is open there", n)
	}
	done := func() bool { r.Core.mu.Lock(); defer r.Core.mu.Unlock(); return len(r.Core.looking) == 0 }
	up(false)
	wait(t, "a look as it goes down", func() bool { return looks() == 1 && done() })
	if back() != 0 {
		t.Error("back as it goes down")
	}
	up(false)
	up(true)
	wait(t, "a look as it's back", func() bool { return looks() == 2 && done() && back() == 1 })
	up(true)
	time.Sleep(20 * time.Millisecond)
	if n := looks(); n != 2 {
		t.Errorf("%d looks", n)
	}
	// It's back while the look for its going down still waits for it: that
	// isn't missed.
	release := r.daemon.Hold("CheckWay")
	up(false)
	wait(t, "a look that hangs", func() bool { return looks() == 3 })
	up(true)
	release()
	wait(t, "another look, and back", func() bool { return looks() == 4 && done() && back() == 2 })
}

func TestInstallBrowser(t *testing.T) {
	r := start(t)
	if _, _, ok := r.BrowserInstalled(); ok {
		t.Error("it's there before it's installed")
	}
	r.daemon.Update(func(m *coretest.Mesh) { m.BrowserSteps = []string{"downloading the browser"} })
	r.daemon.Fail("InstallBrowser", errors.New("no room"))
	if err := r.InstallBrowser(context.Background(), nil); err == nil || err.Error() != "no room" {
		t.Error(err)
	}
	r.daemon.Fail("InstallBrowser", nil)
	release := r.daemon.Hold("InstallBrowser")
	ctx, cancel := context.WithCancel(context.Background())
	var said []string
	if err := r.InstallBrowser(ctx, func(s string) { said = append(said, s); cancel() }); !errors.Is(err, context.Canceled) || len(said) != 1 {
		t.Errorf("cancelled: %v, said %q", err, said)
	}
	release()
	if err := r.InstallBrowser(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if dir, v, ok := r.BrowserInstalled(); !ok || v == "" || filepath.Base(dir) != v {
		t.Errorf("%q %q %v", dir, v, ok)
	}
}
