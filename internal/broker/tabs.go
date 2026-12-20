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
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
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
// under rex: vm, else the daemon's. Callers hold mu.
func (b *Broker) rexOf(a *agent) driver.Rex {
	if a.vmRex != nil {
		return a.vmRex
	}
	return b.cfg.Rex
}

// agentOfSession is the agent whose session this is. Callers hold mu.
func (b *Broker) agentOfSession(id string) *agent {
	if id == "" {
		return nil
	}
	for _, a := range b.agentList() {
		if a.watching == id || a.block.SessionID == id {
			return a
		}
	}
	return nil
}

// replacesTabs says whether plain tabs in the agent's session become VM
// shells: rex: host with tabs: vm (under rex: vm they're Linux already).
// Never in an orchestrator's: every orchestrator shares the mesh session,
// so a plain tab there has no one VM it belongs to.
func replacesTabs(s *spec.Spec) bool {
	return s != nil && !s.RexInVM() && s.Tabs != config.TabsHost && s.Kind != spec.KindOrchestrator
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
		if a.tabs[ev.Block] != "" {
			delete(a.tabs, ev.Block)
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
	if b.closed || a.checking[block] || (!again && a.tabs[block] != "") || block == a.block.ID {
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
			known, opening := a.tabs[block] != "" || block == a.block.ID, a.opening
			if a.spawning {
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
		known := a.tabs[block] != "" || block == a.block.ID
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
	if !replacesTabs(a.spec) || b.unisolated(a.spec) { // no VM: a plain tab is the agent's machine already
		b.mu.Unlock()
		return
	}
	if a.block.ID == "" && !again {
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
	vm, tz, workdir := vmName(a.spec), b.cfg.TZ, a.spec.Workdir()
	a.opening++
	b.mu.Unlock()

	focus := false
	if v, err := rex.View(b.ctx, session); err == nil && v.FocusedBlock == block {
		focus = true
	}
	start := b.clk.Now()
	nb, err := rex.ReplaceBlock(b.ctx, session, block, b.shellExec(a.spec, vm, tz, workdir, nil), "shell", focus)

	b.mu.Lock()
	defer b.mu.Unlock()
	a.opening--
	if again {
		delete(a.tabs, block)
	}
	switch {
	case err == nil || nb.ID != "":
		a.tabs[nb.ID] = tabVM
		why := "a plain tab opened in the session runs a Mac shell"
		if again {
			why = "a Rex restart turned the VM tab back into a Mac shell"
		}
		detail := map[string]any{"block": nb.ID, "replaced": block, "vm": vm, "action": "replaced", "ms": b.clk.Now().Sub(start).Milliseconds()}
		b.note(a.addr, progress.OpTabs, progress.StepTabs, fmt.Sprintf("replaced tab %s with a VM shell in %s (%s)", shortID(block), vm, why), detail)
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
// plain shell: the agent's VM tabs are replaced with VM shells again.
// Called without the lock.
func (b *Broker) restoreTabs(a *agent, session string) {
	b.mu.Lock()
	var vmTabs []string
	if replacesTabs(a.spec) {
		for id, k := range a.tabs {
			if k == tabVM {
				vmTabs = append(vmTabs, id)
			}
		}
	}
	b.mu.Unlock()
	for _, id := range vmTabs {
		b.checkTab(a, session, id, true)
	}
}

// WindowSpec is one window to open in a project's session.
type WindowSpec struct {
	Label   string
	Command []string // empty: a login shell
	Host    bool     // on the Mac, in the project folder
	Focus   bool     // make it the active window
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
	s := a.spec
	if a.want != nil && a.block.ID == "" {
		s = a.want
	}
	blk, rex := a.block, b.rexOf(a)
	server := ""
	if s.RexInVM() {
		server = spec.RexServerAddr(b.cfg.Dir, s.Name)
	}
	vm, tz := vmName(s), b.cfg.TZ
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
	var argv []string
	switch {
	case w.Host:
		argv = w.Command
	case s.RexInVM():
		argv = w.Command // a plain tab of the in-VM server is a VM login shell already
	default:
		argv = b.shellExec(s, vm, tz, s.Workdir(), w.Command)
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
	case w.Host && s.Path != "":
		flags = append(flags, "--cwd", s.Path)
	case w.Host && b.cfg.UserHome != "":
		flags = append(flags, "--cwd", b.cfg.UserHome) // an orchestrator has no folder: your home
	case !w.Host:
		flags = append(flags, "--cwd", s.Workdir())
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
	where := "in " + vm + " as agent, in " + s.Workdir()
	if w.Host {
		where = "on the Mac, in " + config.AbbrevPath(s.Path, b.mesh().Home)
	}
	b.note(addr, progress.OpTabs, progress.StepTabs, fmt.Sprintf("opened window %s %s (block %s)", label, where, shortID(nb.ID)), map[string]any{"window": label, "block": nb.ID, "host": w.Host, "action": "opened"})
	b.audit(audit.Entry{Kind: "window_opened", Agent: addr, Detail: map[string]any{"window": label, "block": nb.ID, "host": w.Host, "argv": argv}})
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
	for _, w := range s.Windows {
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
	for _, x := range labels {
		if x == l {
			return true
		}
	}
	return false
}
