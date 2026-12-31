package broker

// Tabs other than the agent's (PLAN §2 "Every tab in a project's session
// runs in that project's VM", §5 "Tabs run in the VM").
//
// The daemon opens VM tabs itself (agentyard shell, the spec's windows:),
// and under rex: host it replaces a plain tab a person opens in the
// session (Rex's "new tab" or a split, which run a Mac shell) with a VM
// shell at the same spot. Rex 1.0.1 can't change a running block's
// command, so the replacement is a split anchored on the plain block,
// then block.close of it (driver.Rex.ReplaceBlock).
//
// None of these tabs is ever the agent's block: closing one isn't a stop,
// its child_exited isn't a crash, typing in one isn't human-active, and a
// session left with only these is not empty (B4).

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Tab kinds (agent.tabs).
const (
	tabVM   = "vm"   // runs in the VM: agentyard shell, a windows: entry, a replaced tab
	tabHost = "host" // a Mac shell someone asked for (shell --host, host: true), or a tab left as one
	tabOwn  = "own"  // a person's tab running a command of their own: left alone
)

// tabPoll is how often a new tab's process is asked for while it starts,
// and tabPolls how many times.
var (
	tabPoll  = 25 * time.Millisecond
	tabPolls = 80
)

// rexOf is the Rex driver for the agent's session: the VM's own server
// under rex: vm, the other server an older agentyard started it on
// (elsewhere.go), else the daemon's. Callers hold mu.
func (b *Broker) rexOf(a *agent) driver.Rex {
	if a.vmRex != nil {
		return a.vmRex
	}
	if a.otherRex != nil {
		return a.otherRex
	}
	return b.cfg.Rex
}

// agentOfSession is the agent whose session this is: the main one of those
// in it. Callers hold mu.
func (b *Broker) agentOfSession(id string) *agent {
	if id == "" {
		return nil
	}
	for _, a := range b.agentList() {
		if a.watching == id || a.block.SessionID == id {
			if m := b.mainOf(a); m != nil {
				return m
			}
			return a
		}
	}
	return nil
}

// replacesTabs says whether plain tabs in the agent's session become VM
// shells: rex: host with tabs: vm (under rex: vm they're Linux already).
// Never in one of an agent without a folder: they all share the mesh session,
// so a plain tab there has no one VM it belongs to.
func replacesTabs(s *spec.Spec) bool {
	return s != nil && !s.RexInVM() && s.Tabs != config.TabsHost && !s.Folderless()
}

// tabsSettle is how long a "tabs changed" cue waits for more changes: a
// burst (a start's windows, a person's tabs, the orchestrators that share a
// session, each with its own subscription) makes one cue.
var tabsSettle = 50 * time.Millisecond

// tabsChanged cues the app to list the tabs again of every agent whose
// session this is: a window came or went (Rex's window_created and
// window_closed, whoever opened or closed it). It's a progress event
// (StepTabsChanged), so it reaches the app as the agent's other news does,
// over the link for an agent on another machine. Callers hold mu.
func (b *Broker) tabsChanged(session string) {
	if session == "" {
		return
	}
	for _, a := range b.agentList() {
		if (a.watching != session && a.block.SessionID != session) || a.tabsCue != nil {
			continue
		}
		a.tabsCue = b.clk.AfterFunc(tabsSettle, func() {
			b.mu.Lock()
			defer b.mu.Unlock()
			a.tabsCue = nil
			if !b.closed {
				b.note(a.addr, progress.OpTabs, progress.StepTabsChanged, "the tabs in its session changed", nil)
				go b.captureTabs(a) // what to reopen at its next start
			}
		})
	}
}

// onTabEvent handles a session event about a block that isn't the agent's.
// Callers hold mu; the checks run on their own.
func (b *Broker) onTabEvent(a *agent, ev driver.Event) {
	switch ev.Kind {
	case driver.EventBlockCreated:
		if ev.Block == a.block.ID || a.tabs[ev.Block] != "" || !replacesTabs(a.spec) {
			return
		}
		session, block := ev.SessionID, ev.Block
		b.clk.AfterFunc(0, func() { b.checkTab(a, session, block, false) })
	case driver.EventWindowCreated:
		// A window brought back by an undo sends no block_created: look at
		// its blocks (a plain tab closed before it was replaced, then
		// undone).
		if !replacesTabs(a.spec) {
			return
		}
		session, window := ev.SessionID, ev.Window
		b.clk.AfterFunc(0, func() { b.checkWindow(a, session, window) })
	case driver.EventBlockClosed:
		if a.tabs[ev.Block] != "" || a.opened[ev.Block] != "" || a.tabCmd[ev.Block] != "" {
			delete(a.tabs, ev.Block)
			delete(a.opened, ev.Block)
			delete(a.tabCmd, ev.Block)
			b.persistLocked()
		}
	}
}

// checkWindow checks every block of a window that the agent doesn't know.
func (b *Broker) checkWindow(a *agent, session, window string) {
	b.mu.Lock()
	rex := b.rexOf(a)
	b.mu.Unlock()
	wins, err := rex.Layout(b.ctx, session)
	if err != nil {
		return
	}
	for _, w := range wins {
		if w.ID != window {
			continue
		}
		for _, blk := range w.Blocks {
			b.mu.Lock()
			skip := blk == a.block.ID || a.tabs[blk] != ""
			b.mu.Unlock()
			if !skip {
				b.checkTab(a, session, blk, false)
			}
		}
	}
}

// checkTab looks at a block that appeared in the agent's session and, if
// it's a plain tab running the Mac shell, replaces it with a VM shell.
// again says the block is already one of ours (a VM tab that a Rex
// restart turned back into a plain shell). Called without the lock.
func (b *Broker) checkTab(a *agent, session, block string, again bool) {
	b.mu.Lock()
	if b.closed || a.checking[block] || (!again && a.tabs[block] != "") || b.byBlock[block] != nil {
		b.mu.Unlock()
		return
	}
	if a.checking == nil {
		a.checking = map[string]bool{}
	}
	a.checking[block] = true
	rex := b.rexOf(a)
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		delete(a.checking, block)
		b.mu.Unlock()
	}()

	if !again {
		// A window agentyard is opening (the agent's, shell --host, windows:,
		// a replacement) can announce its block before the call that opens
		// it returns: wait for it, then look again.
		for i := 0; ; i++ {
			b.mu.Lock()
			known, opening := a.tabs[block] != "" || b.byBlock[block] != nil, a.opening
			if a.spawning || slices.ContainsFunc(b.crew(a), func(o *agent) bool { return o.spawning }) {
				opening++
			}
			b.mu.Unlock()
			if known {
				return
			}
			if opening == 0 || i >= tabPolls {
				break
			}
			time.Sleep(tabPoll)
		}
		var p driver.Proc
		for i := 0; ; i++ {
			var err error
			p, err = rex.Process(b.ctx, session, block)
			if errors.Is(err, driver.ErrNoBlock) {
				return // closed, or held by an undoable close (window_created brings it back)
			}
			if err != nil {
				b.mu.Lock()
				b.audit(audit.Entry{Kind: "tab_check_failed", Agent: a.addr, Detail: map[string]any{"block": block, "error": err.Error()}})
				b.mu.Unlock()
				return
			}
			if p.Started || i >= tabPolls {
				break
			}
			time.Sleep(tabPoll)
		}
		b.mu.Lock()
		known := a.tabs[block] != "" || b.byBlock[block] != nil
		switch {
		case known:
		case !p.Started:
			// Never started: leave it, and look again if its window comes
			// back.
		case !p.Shell:
			a.tabs[block] = tabOwn // the person's own command: theirs
			b.persistLocked()
		}
		b.mu.Unlock()
		if known || !p.Started || !p.Shell {
			return
		}
	}

	b.mu.Lock()
	here := again && b.startsHere(a)
	if !replacesTabs(a.spec) || b.unisolated(a.spec) && !here { // no VM: a plain tab is the agent's machine already
		b.mu.Unlock()
		return
	}
	if b.blockIn(a).ID == "" && !again {
		// The VM is down with the agent, and agentyard doesn't start one on
		// its own: the tab stays a Mac shell.
		a.tabs[block] = tabHost
		why := "isn't running"
		if a.spawning {
			why = "is still starting"
		}
		b.note(a.addr, progress.OpTabs, progress.StepTabs, fmt.Sprintf("left the new tab (block %s) as a Mac shell: %s's VM %s; agentyard shell %s opens a VM shell", shortID(block), a.addr, why, a.addr), map[string]any{"block": block, "action": "left"})
		b.persistLocked()
		b.mu.Unlock()
		return
	}
	vm, tz, workdir, starts, kind := vmName(a.spec), b.cfg.TZ, a.spec.Workdir(), a.policy().Starts(), tabVM
	if here {
		kind = a.tabs[block]
	}
	var saved *savedTabs
	if again && a.saved != nil {
		cp := *a.saved
		saved = &cp
	}
	a.opening++
	b.mu.Unlock()

	focus := false
	if v, err := rex.View(b.ctx, session); err == nil && v.FocusedBlock == block {
		focus = true
	}
	argv, ran := b.shellExec(a.spec, vm, tz, workdir, nil), ""
	if starts {
		argv = b.startTab(a.spec, vm, tz, "", WindowSpec{})
	}
	if saved != nil {
		// After a Rex restart: the shell it was, where it was (savedtabs.go).
		if t, ok := saved.tabOf(windowOf(rex, b, session, block)); ok {
			w, _ := b.reopenSpec(a.spec, here, t, nil)
			argv, ran = b.tabExec(a.spec, vm, tz, firstOf(w.Dir, workdir), w), t.Command
			if starts {
				argv = b.startTab(a.spec, vm, tz, w.Dir, w)
			}
		}
	}
	start := b.clk.Now()
	nb, err := rex.ReplaceBlock(b.ctx, session, block, argv, "shell", focus)

	b.mu.Lock()
	defer b.mu.Unlock()
	a.opening--
	if again {
		delete(a.tabs, block)
	}
	switch {
	case err == nil || nb.ID != "":
		a.tabs[nb.ID] = kind
		if ran != "" {
			if a.tabCmd == nil {
				a.tabCmd = map[string]string{}
			}
			a.tabCmd[nb.ID] = ran // what it ran stays known, for the next stop
		}
		why := "a plain tab opened in the session runs a Mac shell"
		if again {
			why = "a Rex restart turned the VM tab back into a Mac shell"
		}
		msg := fmt.Sprintf("replaced tab %s with a VM shell in %s (%s)", shortID(block), vm, why)
		if here {
			msg = fmt.Sprintf("started tab %s again, with this agent's start commands (a Rex restart left a plain shell)", shortID(block))
		}
		detail := map[string]any{"block": nb.ID, "replaced": block, "vm": vm, "action": "replaced", "ms": b.clk.Now().Sub(start).Milliseconds()}
		b.note(a.addr, progress.OpTabs, progress.StepTabs, msg, detail)
		b.audit(audit.Entry{Kind: "tab_replaced", Agent: a.addr, Detail: detail})
		if err != nil {
			b.audit(audit.Entry{Kind: "tab_replace_failed", Agent: a.addr, Detail: map[string]any{"block": block, "error": err.Error()}})
		}
	case errors.Is(err, driver.ErrNoBlock):
		// Closed meanwhile, or held by an undoable close.
	default:
		b.note(a.addr, progress.OpTabs, progress.StepTabs, fmt.Sprintf("couldn't replace tab %s with a VM shell: %v (it stays a Mac shell)", shortID(block), err), map[string]any{"block": block, "action": "failed"})
		b.audit(audit.Entry{Kind: "tab_replace_failed", Agent: a.addr, Detail: map[string]any{"block": block, "error": err.Error()}})
	}
	b.persistLocked()
}

// restoreTabs runs after a Rex restart, which brings every block back as a
// plain shell: the agent's VM tabs are replaced with VM shells again, and
// an unisolated agent's with ones that run its start commands, if it has any.
// Called without the lock.
func (b *Broker) restoreTabs(a *agent, session string) {
	b.mu.Lock()
	var vmTabs []string
	if replacesTabs(a.spec) {
		for id, k := range a.tabs {
			if k == tabVM || k == tabHost && b.startsHere(a) {
				vmTabs = append(vmTabs, id)
			}
		}
	}
	b.mu.Unlock()
	for _, id := range vmTabs {
		b.checkTab(a, session, id, true)
	}
}

// startsHere says whether the agent's tabs are this machine's own shells,
// with start commands to run. Callers hold mu.
func (b *Broker) startsHere(a *agent) bool { return a.policy().Starts() && b.unisolated(a.spec) }

// WindowSpec is one window to open in a project's session.
type WindowSpec struct {
	Label string
	// Command is what it runs, empty for a login shell. A person's or an
	// agent's runs in the account's login shell, printed first
	// (spec.LoginCommand); agentyard's own (Raw) runs as it is.
	Command []string
	Raw     bool
	Note    string // what a Raw shell of agentyard's says first, for one that starts otherwise
	Host    bool   // on the Mac, in the project folder
	Focus   bool   // make it the active window
	By      string // the agent that asked for it (agentyard_open_tab), "" for a person
	Dir     string // where it starts: "" the project folder (in a sandbox, its workspace)
}

// Opened is a window agentyard opened.
type Opened struct {
	Label     string
	Block     driver.Block
	Host      bool
	RexServer string // the server it's on: "" for the daemon's own
}

// OpenWindow opens one window in the agent's session: in its VM (smolvm
// exec as agent in /workspace, or a plain tab of the in-VM Rex server
// under rex: vm), or on the Mac in the project folder. A VM window needs
// the agent running; a host window needs only its session, which it
// creates if there is none.
func (b *Broker) OpenWindow(addr string, w WindowSpec) (Opened, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return Opened{}, fmt.Errorf("no local agent %s", addr)
	}
	if m := b.mainOf(a); m != nil && m != a { // the session's tabs are its main agent's
		a, addr = m, m.addr
	}
	blk, rex := b.blockIn(a), b.rexOf(a)
	s := a.spec
	if a.want != nil && blk.ID == "" {
		s = a.want
	}
	server := ""
	if s.RexInVM() {
		server = spec.RexServerAddr(b.cfg.Dir, s.Name)
	}
	vm, tz, starts := vmName(s), b.cfg.TZ, a.policy().Starts()
	b.mu.Unlock()
	if w.Host && s.RexInVM() {
		return Opened{}, fmt.Errorf("%s's Rex session lives in its VM (rex: vm), so a Mac shell can't open in it; open one in your own Rex session (or set rex: host)", addr)
	}
	if !w.Host && blk.ID == "" {
		return Opened{}, fmt.Errorf("%s isn't running, so its VM is down: start it first (agentyard shell and agentyard open do)", addr)
	}
	label := w.Label
	if label == "" {
		switch {
		case len(w.Command) > 0:
			label = filepath.Base(w.Command[0])
		case w.Host:
			label = "mac"
		default:
			label = "shell"
		}
	}
	host := b.unisolated(s)
	var argv []string
	switch {
	case starts && (host || !w.Host): // not a sandboxed agent's on the Mac: they're for where it works
		argv = b.startTab(s, vm, tz, w.Dir, w)
	case w.Host && w.Raw:
		argv = w.Command
	case w.Host:
		argv = spec.HostTab("", w.Command) // no command: Rex's own login shell
	case s.RexInVM() && w.Raw:
		argv = w.Command
	case s.RexInVM():
		argv = spec.LoginCommand(w.Command) // a plain tab of the in-VM server is a VM login shell already
	case host && w.Dir != "" && w.Raw:
		argv = spec.HostExec(w.Dir, w.Command)
	case host && w.Dir != "":
		argv = spec.HostTab(w.Dir, w.Command)
	default:
		argv = b.tabExec(s, vm, tz, firstOf(w.Dir, s.Workdir()), w)
	}
	exists := blk.SessionID != ""
	if !exists {
		var err error
		if _, exists, err = rex.FindSession(b.ctx, s.RexSession()); err != nil {
			return Opened{}, err
		}
	}
	flags := []string{"--json", fmt.Sprintf("--focus=%v", w.Focus)}
	switch {
	case w.Host && w.Dir != "":
		flags = append(flags, "--cwd", w.Dir)
	case (s.RexInVM() || host) && w.Dir != "":
		flags = append(flags, "--cwd", w.Dir) // a folder in the VM, where its server runs, or this machine's
	case w.Host && s.Path != "":
		flags = append(flags, "--cwd", s.Path)
	case w.Host && b.cfg.UserHome != "":
		flags = append(flags, "--cwd", b.cfg.UserHome) // it has no folder: your home
	case !w.Host:
		flags = append(flags, "--cwd", s.Workdir())
	}
	if w.By != "" && len(w.Command) > 0 && !w.Raw {
		flags = append(flags, "--keep-open") // what an agent's command printed stays, to read, until it closes the tab
	}
	if len(argv) > 0 {
		flags = append(append(flags, "--"), argv...)
	}

	b.mu.Lock()
	a.opening++
	b.mu.Unlock()
	var nb driver.Block
	var err error
	if !exists { // a host shell with no session yet: make it
		nb, err = rex.NewSession(b.ctx, append([]string{"rex", "new", s.RexSession(), "--window", label}, flags...))
	} else {
		nb, err = rex.NewWindow(b.ctx, append([]string{"rex", "window", "new", "-s", s.RexSession(), label}, flags...))
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	a.opening--
	if err != nil {
		return Opened{}, err
	}
	kind := tabVM
	if w.Host {
		kind = tabHost
	}
	if a.tabs == nil {
		a.tabs = map[string]string{}
	}
	a.tabs[nb.ID] = kind
	if w.By != "" {
		if a.opened == nil {
			a.opened = map[string]string{}
		}
		a.opened[nb.ID] = w.By
	}
	if len(w.Command) > 0 {
		if a.tabCmd == nil {
			a.tabCmd = map[string]string{}
		}
		a.tabCmd[nb.ID] = strings.Join(w.Command, " ")
	}
	where := "in " + vm + " as agent, in " + firstOf(w.Dir, s.Workdir())
	switch {
	case w.Host:
		where = "on the Mac, in " + config.AbbrevPath(firstOf(w.Dir, s.Path), b.mesh().Home)
	case host:
		where = "on this machine, in " + config.AbbrevPath(firstOf(w.Dir, s.Path), b.mesh().Home)
	}
	b.note(addr, progress.OpTabs, progress.StepTabs, fmt.Sprintf("opened window %s %s (block %s)", label, where, shortID(nb.ID)), map[string]any{"window": label, "block": nb.ID, "host": w.Host, "action": "opened"})
	b.audit(audit.Entry{Kind: "window_opened", Agent: addr, Detail: map[string]any{"window": label, "block": nb.ID, "host": w.Host, "argv": argv, "by": w.By}})
	b.persistLocked()
	return Opened{Label: label, Block: nb, Host: w.Host, RexServer: server}, nil
}

// OpenWindows opens the spec's windows: entries that the agent's session
// lacks (by label), none focused. It returns every window label in the
// session, agent first. Host windows are skipped under rex: vm, with a
// note.
func (b *Broker) OpenWindows(addr string) ([]string, error) {
	b.mu.Lock()
	a := b.agents[addr]
	var wins []config.Window
	if a != nil {
		wins = a.spec.Windows // what it was started with
	}
	b.mu.Unlock()
	return b.openWindows(addr, wins)
}

// openWindows is OpenWindows with the spec windows to open.
func (b *Broker) openWindows(addr string, specWins []config.Window) ([]string, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return nil, fmt.Errorf("no local agent %s", addr)
	}
	s, blk, rex := a.spec, a.block, b.rexOf(a)
	b.mu.Unlock()
	a.winMu.Lock()
	defer a.winMu.Unlock()
	if blk.SessionID == "" {
		return nil, fmt.Errorf("%s has no Rex session yet", addr)
	}
	wins, err := rex.Layout(b.ctx, blk.SessionID)
	if err != nil {
		return nil, err
	}
	var labels []string
	for _, w := range wins {
		labels = append(labels, w.Label)
	}
	var errs []error
	for _, w := range specWins {
		if containsLabel(labels, w.Name) {
			continue
		}
		if w.Host && s.RexInVM() {
			b.mu.Lock()
			b.note(addr, progress.OpTabs, progress.StepTabs, "skipped window "+w.Name+" (host: true): under rex: vm the session lives in the VM, where a Mac shell can't run", map[string]any{"window": w.Name, "action": "skipped"})
			b.mu.Unlock()
			continue
		}
		if _, err := b.OpenWindow(addr, WindowSpec{Label: w.Name, Command: w.Command, Host: w.Host}); err != nil {
			errs = append(errs, fmt.Errorf("window %s: %w", w.Name, err))
			continue
		}
		labels = append(labels, w.Name)
	}
	for i, l := range labels {
		if l == "agent" && i > 0 {
			labels = append(append([]string{"agent"}, labels[:i]...), labels[i+1:]...)
			break
		}
	}
	return labels, errors.Join(errs...)
}

func containsLabel(labels []string, l string) bool {
	return slices.Contains(labels, l)
}

// ---- agentyard_read_tab, _open_tab and _close_tab, for a local agent

// tabSession is the agent's Rex session and the driver for it: its block's,
// or with none (it's stopped) its session's by label, if there is one.
func (b *Broker) tabSession(ctx context.Context, addr string) (*agent, driver.Rex, string, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return nil, nil, "", fmt.Errorf("no local agent %s", addr)
	}
	rex, sid, label := b.rexOf(a), a.block.SessionID, a.spec.RexSession()
	b.mu.Unlock()
	if sid == "" {
		id, ok, err := rex.FindSession(ctx, label)
		if err != nil {
			return nil, nil, "", err
		}
		if !ok {
			return nil, nil, "", toolErr("%s isn't running, so it has no tabs", addr)
		}
		sid = id
	}
	return a, rex, sid, nil
}

// tabs lists the agent's tabs, and the session's windows they are.
func (b *Broker) tabs(ctx context.Context, a *agent, rex driver.Rex, sid string) ([]wire.Tab, []driver.Window, error) {
	wins, err := rex.Layout(ctx, sid)
	if err != nil {
		return nil, nil, err
	}
	b.mu.Lock()
	own, opened, crew := a.block.ID, map[string]string{}, map[string]string{}
	if m := b.mainOf(a); m != nil {
		maps.Copy(opened, m.opened)
	}
	for _, o := range b.crew(a) {
		if o.block.ID != "" {
			crew[o.block.ID] = o.addr
		}
	}
	b.mu.Unlock()
	out := make([]wire.Tab, 0, len(wins))
	for _, w := range wins {
		t := wire.Tab{ID: w.ID, Label: w.Label, Agent: own != "" && slices.Contains(w.Blocks, own)}
		for _, blk := range w.Blocks {
			if by := opened[blk]; by != "" {
				t.OpenedBy = by
			}
			if of := crew[blk]; of != "" {
				t.Of = of
			}
		}
		if len(w.Blocks) == 1 && !t.Agent {
			if p, err := rex.Process(ctx, sid, w.Blocks[0]); err == nil && p.Exited {
				t.Exited = true
			}
		}
		out = append(out, t)
	}
	return out, wins, nil
}

// pickTab is the tab named by id or label, or with none the agent's own.
func pickTab(tabs []wire.Tab, name string) (int, error) {
	for i, t := range tabs {
		if (name == "" && t.Agent) || (name != "" && t.ID == name) {
			return i, nil
		}
	}
	for i, t := range tabs {
		if name != "" && t.Label == name {
			return i, nil
		}
	}
	if name == "" && len(tabs) > 0 {
		return 0, nil
	}
	var names []string
	for _, t := range tabs {
		names = append(names, t.Label+" ("+t.ID+")")
	}
	return 0, toolErr("no tab %q; the tabs: %s", name, listOr(names, "none"))
}

// ReadTab lists an agent's tabs and reads lines of one's output, Scroll
// lines up from its end.
func (b *Broker) ReadTab(ctx context.Context, p wire.TabParams) (wire.TabsResult, error) {
	a, rex, sid, err := b.tabSession(ctx, p.Agent)
	if err != nil {
		return wire.TabsResult{}, err
	}
	tabs, wins, err := b.tabs(ctx, a, rex, sid)
	if err != nil {
		return wire.TabsResult{}, err
	}
	res := wire.TabsResult{Agent: p.Agent, Tabs: tabs, Lines: []string{}}
	if len(tabs) == 0 {
		return res, nil
	}
	i, err := pickTab(tabs, p.Tab)
	if err != nil {
		return wire.TabsResult{}, err
	}
	res.Tab = tabs[i].ID
	blocks := wins[i].Blocks
	if len(blocks) == 0 {
		return res, nil
	}
	blk := blocks[0]
	b.mu.Lock()
	if slices.Contains(blocks, a.block.ID) {
		blk = a.block.ID
	}
	b.mu.Unlock()
	n := p.Lines
	if n <= 0 {
		n = 60
	}
	n = min(n, 400)
	res.Scroll = min(max(p.Scroll, 0), 100000)
	got, earlier, err := rex.Text(ctx, sid, blk, n+res.Scroll)
	if err != nil {
		return wire.TabsResult{}, err
	}
	end := max(0, len(got)-res.Scroll)
	start := max(0, end-n)
	res.Lines = append(res.Lines, got[start:end]...)
	res.Earlier = start > 0 || earlier
	if !earlier {
		res.Total = len(got) // all of it was read
	}
	return res, nil
}

// OpenTab opens a tab in the agent's session: a login shell, or
// p.Command, in its sandbox (as agentyard shell does), not focused.
func (b *Broker) OpenTab(ctx context.Context, p wire.TabParams) (wire.Tab, error) {
	o, err := b.OpenWindow(p.Agent, WindowSpec{Label: p.Label, Command: p.Command, By: p.By})
	if err != nil {
		return wire.Tab{}, err
	}
	t := wire.Tab{ID: o.Block.Window, Label: o.Label, OpenedBy: p.By}
	if t.ID == "" {
		if a, rex, sid, err := b.tabSession(ctx, p.Agent); err == nil {
			if tabs, wins, err := b.tabs(ctx, a, rex, sid); err == nil {
				for i, w := range wins {
					if slices.Contains(w.Blocks, o.Block.ID) {
						t.ID = tabs[i].ID
					}
				}
			}
		}
	}
	return t, nil
}

// CloseTab closes one of the agent's tabs, ending what runs in it: never
// its own (agentyard_stop does that), and for an agent (p.By) only a tab
// an agent opened, so a person's shell or editor is theirs to close.
func (b *Broker) CloseTab(ctx context.Context, p wire.TabParams) (wire.Tab, error) {
	if p.Tab == "" {
		return wire.Tab{}, toolErr("name the tab to close, by its id or label (agentyard_read_tab lists them)")
	}
	a, rex, sid, err := b.tabSession(ctx, p.Agent)
	if err != nil {
		return wire.Tab{}, err
	}
	tabs, wins, err := b.tabs(ctx, a, rex, sid)
	if err != nil {
		return wire.Tab{}, err
	}
	i, err := pickTab(tabs, p.Tab)
	if err != nil {
		return wire.Tab{}, err
	}
	t := tabs[i]
	if t.Agent {
		return wire.Tab{}, toolErr("%s is %s's own tab, where its harness runs: agentyard_stop stops it", t.Label, p.Agent)
	}
	if t.Of != "" {
		return wire.Tab{}, toolErr("%s is %s's own tab, where its harness runs: agentyard_stop stops it", t.Label, t.Of)
	}
	if p.By != "" && t.OpenedBy == "" {
		return wire.Tab{}, toolErr("%s is a tab the user opened (or agentyard did): only they close it. You may close the tabs agentyard_open_tab opened.", t.Label)
	}
	for _, blk := range wins[i].Blocks {
		if err := rex.CloseBlock(ctx, sid, blk); err != nil {
			return wire.Tab{}, err
		}
	}
	b.mu.Lock()
	if m := b.mainOf(a); m != nil {
		a = m
	}
	for _, blk := range wins[i].Blocks {
		delete(a.tabs, blk)
		delete(a.opened, blk)
	}
	b.note(p.Agent, progress.OpTabs, progress.StepTabs, "closed window "+t.Label+by(p.By), map[string]any{"window": t.Label, "action": "closed", "by": p.By})
	b.audit(audit.Entry{Kind: "window_closed", Agent: p.Agent, Detail: map[string]any{"window": t.Label, "id": t.ID, "by": p.By}})
	b.persistLocked()
	b.mu.Unlock()
	return t, nil
}

func by(agent string) string {
	if agent == "" {
		return ""
	}
	return " (asked by " + agent + ")"
}
