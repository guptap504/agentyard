package broker

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/clock"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

func init() {
	tabPoll = time.Millisecond // real sleeps: keep the tests quick
	vmServerPoll, vmServerRecheck = time.Millisecond, time.Millisecond
	spec.HostRexVersion = func() string { return "1.0.1" }
}

// backendWith is testMesh with extra keys on backend's entry.
func backendWith(keys string) option {
	return withMesh(strings.Replace(testMesh, `description: "Go stdlib`, keys+`, description: "Go stdlib`, 1))
}

// sandboxWindow is what a sandboxed agent's windows start with: the filter
// their output passes on the host.
const sandboxWindow = "agentyard guest window -- "

func isVMShell(argv []string, vm string) bool {
	j := strings.Join(argv, " ")
	return strings.HasPrefix(j, sandboxWindow+"smolvm machine exec -it -u agent -w /workspace") && strings.HasSuffix(j, "--name "+vm+" -- "+strings.Join(spec.LoginShell, " "))
}

// A plain tab a person opens in the agent's session (Rex.app's new tab:
// the Mac shell) is replaced by a VM shell at the same spot; the agent
// doesn't notice.
func TestPlainTabReplaced(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	be := h.up("backend")
	tab, err := h.rex.UserTab("backend", true)
	if err != nil {
		t.Fatal(err)
	}
	h.rex.Attach(be.session, true, tab.ID) // the new tab has the focus
	h.advance(time.Second)
	rs := h.rex.Replacements()
	if len(rs) != 1 || rs[0].Old != tab.ID || !isVMShell(rs[0].Argv, "backend-agent") || !rs[0].Focus || rs[0].Label != "shell" {
		t.Fatalf("replacements = %+v", rs)
	}
	if !slices.Contains(rs[0].Argv, "TZ=Asia/Kolkata") || !slices.Contains(rs[0].Argv, "COLORTERM=truecolor") {
		t.Errorf("env: %q", rs[0].Argv)
	}
	if _, open := h.rex.BlockArgv(tab.ID); open {
		t.Error("the plain tab is still open")
	}
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("backend = %s", st)
	}
	if n := h.launchesOf("backend-agent"); n != 1 {
		t.Errorf("launches = %d", n)
	}
	if len(h.rex.Replacements()) != 1 {
		t.Errorf("the VM shell was replaced too: %+v", h.rex.Replacements())
	}
	e := findStep(log.news(), progress.StepTabs)
	if e == nil || !strings.Contains(e.Msg, "replaced tab") || e.Op != progress.OpTabs || e.Final() {
		t.Errorf("tabs event = %+v", e)
	}
	if es := h.audited("tab_replaced"); len(es) != 1 {
		t.Errorf("audit = %+v", es)
	}
}

// A tab still starting (no program yet) is waited for.
func TestPlainTabSlowStart(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	h.rex.ProcDelay = 5
	tab, _ := h.rex.UserTab("backend", true)
	h.advance(time.Second)
	if rs := h.rex.Replacements(); len(rs) != 1 || rs[0].Old != tab.ID || rs[0].Focus {
		t.Fatalf("replacements = %+v", rs)
	}
}

// A tab running a command of the person's own is left alone, and so is
// every tab with tabs: host.
func TestTabsLeftAlone(t *testing.T) {
	t.Run("own command", func(t *testing.T) {
		h := newHarness(t)
		h.up("backend")
		h.rex.UserTab("backend", false)
		h.advance(time.Second)
		if rs := h.rex.Replacements(); len(rs) != 0 {
			t.Fatalf("replacements = %+v", rs)
		}
	})
	t.Run("tabs: host", func(t *testing.T) {
		h := newHarness(t, backendWith("tabs: host"))
		h.up("backend")
		h.rex.UserTab("backend", true)
		h.advance(time.Second)
		if rs := h.rex.Replacements(); len(rs) != 0 {
			t.Fatalf("replacements = %+v", rs)
		}
	})
	t.Run("shell --host", func(t *testing.T) {
		h := newHarness(t)
		h.up("backend")
		o, err := h.b.OpenWindow("backend", WindowSpec{Host: true})
		if err != nil {
			t.Fatal(err)
		}
		h.advance(time.Second)
		if rs := h.rex.Replacements(); len(rs) != 0 {
			t.Fatalf("replacements = %+v", rs)
		}
		argv, open := h.rex.BlockArgv(o.Block.ID)
		if !open || !slices.Contains(argv, "--cwd") || slices.Contains(argv, "--") || o.Label != "mac" {
			t.Errorf("host shell = %q %+v", argv, o)
		}
	})
}

// With the agent stopped its VM is down, and nothing starts it for a
// tab: the tab stays a Mac shell, with a note saying how to get a VM one.
func TestTabAgentStopped(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	if _, err := h.b.OpenWindow("backend", WindowSpec{Host: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	log.news()
	h.rex.UserTab("backend", true)
	h.advance(time.Second)
	if rs := h.rex.Replacements(); len(rs) != 0 {
		t.Fatalf("replacements = %+v", rs)
	}
	e := findStep(log.news(), progress.StepTabs)
	if e == nil || !strings.Contains(e.Msg, "as a Mac shell") || !strings.Contains(e.Msg, "agentyard shell backend") {
		t.Errorf("event = %+v", e)
	}
	if h.running("backend-agent") {
		t.Error("a tab started the VM")
	}
}

// Rex.app's undoable close: a plain tab closed before it was replaced is
// held (out of every window); its undo sends only window_created, which
// is enough to replace it then.
func TestTabUndo(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	tab, _ := h.rex.UserTab("backend", true)
	h.rex.HideForUndo(tab.ID)
	h.advance(time.Second)
	if rs := h.rex.Replacements(); len(rs) != 0 {
		t.Fatalf("replaced a held block: %+v", rs)
	}
	h.rex.UndoClose(tab.ID)
	h.advance(time.Second)
	if rs := h.rex.Replacements(); len(rs) != 1 || rs[0].Old != tab.ID {
		t.Fatalf("after undo: %+v", rs)
	}
	// An undo of a VM tab's close brings back a VM shell: left alone.
	vm := h.rex.Replacements()[0].New
	h.rex.CloseByUser(vm)
	h.advance(time.Second)
	h.rex.UndoClose(vm)
	h.advance(time.Second)
	if rs := h.rex.Replacements(); len(rs) != 1 {
		t.Fatalf("replaced the undone VM tab: %+v", rs)
	}
}

// Other tabs are never the agent's: closing one isn't a stop, its process
// ending isn't a crash, and a person typing in one isn't at the agent.
func TestOtherTabsNotTheAgent(t *testing.T) {
	h := newHarness(t, backendWith("inbound: ask"))
	h.up("frontend")
	be := h.up("backend")
	sh, err := h.b.OpenWindow("backend", WindowSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if !isVMShell(cmdAfterDashes(t, h.rex, sh.Block.ID), "backend-agent") {
		t.Fatalf("VM shell argv")
	}
	h.rex.Exit(sh.Block.ID) // child_exited, then block_closed
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle || h.launchesOf("backend-agent") != 1 {
		t.Fatalf("after the shell exited: %s, %d launches", st, h.launchesOf("backend-agent"))
	}
	sh2, _ := h.b.OpenWindow("backend", WindowSpec{})
	h.rex.CloseByUser(sh2.Block.ID)
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle || !h.running("backend-agent") {
		t.Fatalf("after the shell was closed: %s, running %v", st, h.running("backend-agent"))
	}
	// The person is in another tab: inbound: ask types the task anyway.
	sh3, _ := h.b.OpenWindow("backend", WindowSpec{Focus: true})
	h.rex.Attach(be.session, true, sh3.Block.ID)
	sendNoWait(h, "frontend", "backend", "do it")
	h.advance(5 * time.Second)
	if len(h.pastes("backend")) != 1 {
		t.Fatal("not typed while the person was in another tab")
	}
}

func cmdAfterDashes(t *testing.T, r *fake.Rex, block string) []string {
	t.Helper()
	argv, _ := r.BlockArgv(block)
	for i, a := range argv {
		if a == "--" {
			return argv[i+1:]
		}
	}
	t.Fatalf("no command in %q", argv)
	return nil
}

// B4 with other tabs: a stop leaves a session with other windows alone.
func TestStopKeepsSessionWithTabs(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("backend")
	if _, err := h.b.OpenWindow("backend", WindowSpec{Host: true}); err != nil {
		t.Fatal(err)
	}
	log.news()
	if err := h.b.Stop("backend"); err != nil {
		t.Fatal(err)
	}
	if d := h.rex.Destroys(); len(d) != 0 {
		t.Fatalf("destroyed %v", d)
	}
	e := findStep(log.news(), progress.StepStopped)
	if e == nil || !strings.Contains(e.Msg, "kept its Rex session backend: 1 other window(s) are still open") {
		t.Errorf("stop event = %+v", e)
	}
}

// A Rex restart brings every tab back as a plain Mac shell: the VM tabs
// become VM shells again, the agent is relaunched.
func TestRexRestartRestoresTabs(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	sh, err := h.b.OpenWindow("backend", WindowSpec{})
	if err != nil {
		t.Fatal(err)
	}
	h.rex.RestartServer()
	h.advance(5 * time.Second)
	rs := h.rex.Replacements()
	if len(rs) != 1 || rs[0].Old != sh.Block.ID || !isVMShell(rs[0].Argv, "backend-agent") {
		t.Fatalf("replacements = %+v", rs)
	}
	if h.launchesOf("backend-agent") < 2 {
		t.Error("the agent wasn't relaunched")
	}
}

// The spec's windows: open with the agent (in the VM, or on the Mac for
// host: true), once.
func TestSpecWindows(t *testing.T) {
	h := newHarness(t, backendWith("windows: { nvim: [nvim, .], sh: {}, mac: { host: true } }"))
	h.up("backend")
	var vmCmds [][]string
	var host []string
	for _, l := range h.rex.Launches() {
		if l.Argv[1] != "window" || slices.Contains(l.Argv, "claude") {
			continue
		}
		label := l.Argv[5]
		if label == "mac" {
			host = l.Argv
			continue
		}
		vmCmds = append(vmCmds, cmdAfterDashes(t, h.rex, l.Block.ID))
	}
	// A host window starts in the project's folder: through sh, or on
	// Windows through agentyard guest launch --cd (spec.HostExec).
	hostForm := !slices.Contains(host, "--") && slices.Contains(host, filepath.Join(h.root, "backend"))
	if len(vmCmds) != 2 || host == nil || !hostForm {
		t.Fatalf("windows: vm %q host %q", vmCmds, host)
	}
	for _, c := range vmCmds {
		j := strings.Join(c, " ")
		// A command runs in the sandbox's login shell, printed first.
		cmd, shell := strings.Join(spec.LoginCommand([]string{"nvim", "."}), " "), strings.Join(spec.LoginShell, " ")
		if !strings.HasPrefix(j, sandboxWindow+"smolvm machine exec -it -u agent -w /workspace") || !(strings.HasSuffix(j, "-- "+cmd) || strings.HasSuffix(j, "-- "+shell)) {
			t.Errorf("vm window %q", j)
		}
	}
	labels, err := h.b.OpenWindows("backend")
	if err != nil {
		t.Fatal(err)
	}
	if labels[0] != "agent" || len(labels) != 4 {
		t.Errorf("labels = %q", labels)
	}
	before := len(h.rex.Launches())
	h.b.OpenWindows("backend")
	if len(h.rex.Launches()) != before {
		t.Error("windows opened twice")
	}
	if len(h.rex.Replacements()) != 0 {
		t.Errorf("replaced a spec window: %+v", h.rex.Replacements())
	}
}

// A VM window needs the agent up.
func TestOpenWindowNeedsAgent(t *testing.T) {
	h := newHarness(t)
	if _, err := h.b.OpenWindow("backend", WindowSpec{}); err == nil || !strings.Contains(err.Error(), "isn't running") {
		t.Fatalf("err = %v", err)
	}
	// A host shell doesn't: it makes the session.
	o, err := h.b.OpenWindow("backend", WindowSpec{Host: true})
	if err != nil || o.Block.ID == "" || !slices.Contains(h.rex.Sessions(), "backend") {
		t.Fatalf("host shell: %+v %v", o, err)
	}
}

func withVMRex() option {
	return func(h *harness, c *Config) {
		h.vmrex = fake.NewRex().StartIDsAt(1000)
		h.vmrex.OnLaunch = h.onLaunch
		h.vmrex.OnWrite = h.onWrite
		c.VMRex = func(server string) driver.Rex {
			if !strings.HasPrefix(server, "unix://"+filepath.Join(h.dir, "rex")+string(filepath.Separator)) {
				h.t.Errorf("VM server = %s", server)
			}
			return h.vmrex
		}
	}
}

// rex: vm: the session and agent window are on the VM's own server, no
// tab is replaced, a host window is refused, and a VM stop (the server
// goes away, no child_exited) is the harness ending; the next start closes
// the cut-off block.
func TestRexVM(t *testing.T) {
	h := newHarness(t, withVMRex(), backendWith("rex: vm, windows: { mac: { host: true }, sh: {} }"))
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.up("frontend")
	be := h.up("backend")
	if !h.vmrex.Has(be.block) || h.rex.Has(be.block) {
		t.Fatalf("the agent block %s isn't on the VM's server: host %q vm %q", be.block, h.rex.Launches(), h.vmrex.Launches())
	}
	if slices.Contains(h.rex.Sessions(), "backend") || !slices.Contains(h.vmrex.Sessions(), "backend") {
		t.Fatalf("sessions: host %q vm %q", h.rex.Sessions(), h.vmrex.Sessions())
	}
	l := h.vmrex.Launches()[0]
	if j := strings.Join(l.Argv, " "); strings.Contains(j, "smolvm") || !strings.Contains(j, "-- /opt/agentyard/") && !strings.Contains(j, "claude") {
		t.Errorf("launch = %q", j)
	}
	// (its create argv, --expose-socket and the rex server workload: spec's TestPlanRexVM)
	// the spec's VM window is a plain tab of the in-VM server; mac is skipped
	var sh []string
	for _, l := range h.vmrex.Launches()[1:] {
		sh = l.Argv
	}
	if sh == nil || slices.Contains(sh, "--") || sh[5] != "sh" || len(h.vmrex.Launches()) != 2 {
		t.Errorf("windows: %q", h.vmrex.Launches())
	}
	if _, err := h.b.OpenWindow("backend", WindowSpec{Host: true}); err == nil {
		t.Error("a host window opened in a rex: vm session")
	}
	h.vmrex.UserTab("backend", true)
	h.advance(time.Second)
	if len(h.vmrex.Replacements()) != 0 {
		t.Error("replaced a tab under rex: vm")
	}
	// The host Rex restarting doesn't touch it.
	h.rex.RestartServer()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Idle {
		t.Fatalf("after a host Rex restart: %s", st)
	}
	// Its VM stops under it: the server goes away.
	cut := be.block
	h.vm.StopMachine("backend-agent")
	h.vmrex.Gone()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("after the VM stopped: %s", st)
	}
	h.vmrex.Back(true)
	h.up("backend")
	if cl := h.vmrex.Closes(); !slices.Contains(cl, cut) {
		t.Errorf("the cut-off block wasn't closed: %q", cl)
	}
	if n := len(h.vmrex.Launches()); n < 3 {
		t.Errorf("not relaunched: %d", n)
	}
}

// rex: vm: the server dying with the VM up is a crash; the next start
// restarts the VM, which runs the server again.
func TestRexVMServerDied(t *testing.T) {
	h := newHarness(t, withVMRex(), backendWith("rex: vm"))
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	h.up("backend")
	h.vmrex.Gone()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("after the server died: %s", st)
	}
	h.vmrex.Back(true)
	calls := len(h.vm.Calls())
	h.up("backend")
	got := strings.Join(h.vm.Calls()[calls:], "; ")
	if !strings.Contains(got, "start backend-agent") {
		t.Errorf("VM calls = %s", got)
	}
}

// The tabs agentyard knows survive a daemon restart.
func TestTabsPersisted(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	o, err := h.b.OpenWindow("backend", WindowSpec{Host: true})
	if err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	h.restartBroker()
	h.b.mu.Lock()
	kind := h.b.agents["backend"].tabs[o.Block.ID]
	h.b.mu.Unlock()
	if kind != tabHost {
		t.Errorf("after a restart: %q", kind)
	}
}

// rex: vm across a daemon restart: the running agent is adopted on its
// VM's server, whose events still reach it (a VM stop is noticed).
func TestRexVMAdopted(t *testing.T) {
	h := newHarness(t, withStore(), withVMRex(), backendWith("rex: vm"))
	s, _ := spec.Resolve(h.mesh, "backend")
	h.tpl.Build(context.Background(), spec.TemplatePlan{Hash: s.TemplateHash()})
	be := h.up("backend")
	h.restartBroker()
	live, _ := h.b.Live(t.Context())
	if l := live["backend"]; l.State != state.Idle {
		t.Fatalf("after a restart: %s (%s), want idle from its status", l.State, l.StateReason)
	}
	h.b.mu.Lock()
	adopted := h.b.agents["backend"].block.ID == be.block
	h.b.mu.Unlock()
	if !adopted {
		t.Fatal("not adopted")
	}
	h.vm.StopMachine("backend-agent")
	h.vmrex.Gone()
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("after its VM stopped: %s", st)
	}
}

// A window that comes or goes in an agent's session, whoever opens or
// closes it, cues the app to list its tabs again (StepTabsChanged, a
// verbose progress event): an agent's agentyard_open_tab and close_tab, a
// person's tabs in Rex.app, an undoable close and its undo. A burst makes
// one cue, and another agent's session sends none.
func TestTabsChangedCue(t *testing.T) {
	var log eventLog
	h := newHarness(t, withEvents(&log))
	h.up("frontend")
	h.up("backend")
	h.advance(time.Second)
	cues := func(agent string) int {
		n := 0
		for _, e := range log.takeAll(agent) {
			if e.Step != progress.StepTabsChanged {
				continue
			}
			if e.Op != progress.OpTabs || !e.Verbose() || e.Spawn() || e.Final() {
				t.Errorf("cue = %+v", e)
			}
			n++
		}
		return n
	}
	cues("frontend")
	cues("backend")
	ctx := context.Background()

	tab, err := h.b.OpenTab(ctx, wire.TabParams{Agent: "backend", Label: "dev", Command: []string{"npm", "run", "dev"}, By: "backend"})
	if err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("open_tab: %d cues", n)
	}
	if n := cues("frontend"); n != 0 {
		t.Errorf("frontend's session didn't change: %d cues", n)
	}

	h.rex.UserTab("backend", false) // two tabs at once: one cue
	own, _ := h.rex.UserTab("backend", false)
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("a person's two tabs: %d cues", n)
	}

	if _, err := h.b.CloseTab(ctx, wire.TabParams{Agent: "backend", Tab: tab.ID, By: "backend"}); err != nil {
		t.Fatal(err)
	}
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("close_tab: %d cues", n)
	}

	h.rex.HideForUndo(own.ID)
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("undoable close: %d cues", n)
	}
	h.rex.UndoClose(own.ID)
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("undo: %d cues", n)
	}
	if n := cues("frontend"); n != 0 {
		t.Errorf("frontend: %d cues", n)
	}

	// Each new subscription cues once: after a Rex restart the agent's new
	// window can come before it, with no event.
	h.b.mu.Lock()
	a := h.b.agents["backend"]
	session := a.watching
	a.watching = ""
	h.b.mu.Unlock()
	h.b.watch(a, session)
	h.advance(time.Second)
	if n := cues("backend"); n != 1 {
		t.Errorf("a new subscription: %d cues", n)
	}
}

// eagerClock runs the next n functions scheduled for now as soon as
// they're scheduled, each in its own goroutine, and gives each a moment
// before AfterFunc returns: the way a busy machine's scheduler may run one
// before its caller's next line. Others wait for Advance.
type eagerClock struct {
	*clock.Fake
	mu sync.Mutex
	n  int
}

func (c *eagerClock) arm(n int) { c.mu.Lock(); c.n = n; c.mu.Unlock() }

func (c *eagerClock) AfterFunc(d time.Duration, f func()) clock.Timer {
	c.mu.Lock()
	eager := d <= 0 && c.n > 0
	if eager {
		c.n--
	}
	c.mu.Unlock()
	if !eager {
		return c.Fake.AfterFunc(d, f)
	}
	done := make(chan struct{})
	go func() { f(); close(done) }()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
	}
	return c.Fake.AfterFunc(1000*time.Hour, func() {})
}

// The spec's windows open even when the start's tab opening runs at once:
// it used to run before the start had recorded the agent's block, found
// no session ("has no Rex session yet"), and opened none (seen on wtt).
func TestSpecWindowsOpenWhenTabsRunFirst(t *testing.T) {
	var mu sync.Mutex
	var notes []string
	ec := &eagerClock{}
	h := newHarness(t, backendWith("windows: { mock: [sleep, infinity] }"), func(h *harness, c *Config) {
		ec.Fake = h.clk
		c.Clock = ec
		c.Progress = progress.SinkFunc(func(e progress.Event) {
			if e.Step == progress.StepTabs {
				mu.Lock()
				notes = append(notes, e.Msg)
				mu.Unlock()
			}
		})
	})
	onLaunch := h.rex.OnLaunch
	h.rex.OnLaunch = func(l fake.Launch) {
		onLaunch(l)
		if slices.Contains(l.Argv, "claude") {
			ec.arm(2) // the session's tab seeding, then the start's tabs
		}
	}
	h.up("backend")
	deadline := time.Now().Add(5 * time.Second)
	for {
		var opened bool
		for _, l := range h.rex.Launches() {
			if l.Argv[1] == "window" && slices.Contains(l.Argv, "mock") {
				opened = true
			}
		}
		if opened {
			break
		}
		if time.Now().After(deadline) {
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("the spec's window never opened; tabs: %q", notes)
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, n := range notes {
		if strings.Contains(n, "no Rex session yet") {
			t.Errorf("tabs: %q", n)
		}
	}
}
