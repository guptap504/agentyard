package broker

// What the app shows on an agent's tabs besides their labels (PLAN §5
// "Tab state"): the program in front of each, its OSC 9;4 progress, its
// bells and the ports its programs listen on, from Rex's process_changed,
// progress_report, bell and ports_changed; and the ports the agent's
// sandbox listens on, from its relay (driver.SandboxPorts), which Rex
// can't see: a VM tab's programs run under smolvm's exec, not the tab's
// pty.
//
// None of it is a notification: a change is one verbose cue
// (StepTabState) per burst, which reaches the app as tabs.changed does,
// over the link for an agent on another machine, and the app reads the
// state again (TabState).

import (
	"context"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// tabInfo is what Rex said about one block of a session.
type tabInfo struct {
	program  string           // in front, when it isn't the block's own
	progress *driver.Progress // nil: none shows
	bells    int
	ports    []driver.ListenPort
	sandbox  bool // the session is on the agent's VM's own Rex (rex: vm)
}

func (t *tabInfo) empty() bool {
	return t.program == "" && t.progress == nil && t.bells == 0 && len(t.ports) == 0
}

// stateSettle is how long a tab state cue waits for more: a progress bar
// sends many reports, and Rex sends a port's open and the program in
// front close together.
var stateSettle = 250 * time.Millisecond

// isTabState says whether ev is about a tab's state.
func isTabState(k driver.EventKind) bool {
	return k == driver.EventPorts || k == driver.EventProcess || k == driver.EventProgress || k == driver.EventBell
}

// onTabState records one tab state event. Callers hold mu.
func (b *Broker) onTabState(ev driver.Event) {
	if ev.SessionID == "" || ev.Block == "" {
		return
	}
	if b.tabInfo == nil {
		b.tabInfo = map[string]map[string]*tabInfo{}
	}
	m := b.tabInfo[ev.SessionID]
	if m == nil {
		m = map[string]*tabInfo{}
		b.tabInfo[ev.SessionID] = m
	}
	t := m[ev.Block]
	if t == nil {
		t = &tabInfo{}
		if a := b.agentOfSession(ev.SessionID); a != nil && a.vmRex != nil {
			t.sandbox = true
		}
		m[ev.Block] = t
	}
	switch ev.Kind {
	case driver.EventPorts:
		if ev.Ports == nil {
			return
		}
		if slices.Equal(t.ports, ev.Ports.Ports) {
			return
		}
		t.ports = slices.Clone(ev.Ports.Ports)
	case driver.EventProcess:
		prog := ev.Foreground
		if ev.ForegroundSelf {
			prog = ""
		}
		if prog == t.program {
			return
		}
		t.program = prog
	case driver.EventProgress:
		var p *driver.Progress
		if ev.Progress.State != "remove" {
			pr := ev.Progress
			p = &pr
		}
		if (p == nil) == (t.progress == nil) && (p == nil || *p == *t.progress) {
			return
		}
		t.progress = p
	case driver.EventBell:
		t.bells++
	}
	b.tabStateChanged(ev.SessionID)
}

// dropTab forgets a closed block's state. Callers hold mu.
func (b *Broker) dropTab(session, block string) {
	m := b.tabInfo[session]
	if t := m[block]; t != nil {
		delete(m, block)
		if !t.empty() {
			b.tabStateChanged(session)
		}
	}
}

// dropSession forgets a session's tab state (it was destroyed, or its
// server restarted). Callers hold mu.
func (b *Broker) dropSession(session string) {
	if m, ok := b.tabInfo[session]; ok {
		delete(b.tabInfo, session)
		delete(b.tabSeeded, session)
		if len(m) > 0 {
			b.tabStateChanged(session)
		}
	}
}

// tabStateChanged cues the app to read the tab state again of every agent
// whose session this is (orchestrators share one). Callers hold mu.
func (b *Broker) tabStateChanged(session string) {
	for _, a := range b.agentList() {
		if a.watching == session || a.block.SessionID == session {
			b.stateCue(a)
		}
	}
}

// stateCue sends one StepTabState cue for a burst. Callers hold mu.
func (b *Broker) stateCue(a *agent) {
	if a.stateCue != nil {
		return
	}
	a.stateCue = b.clk.AfterFunc(stateSettle, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		a.stateCue = nil
		if !b.closed {
			b.note(a.addr, progress.OpTabs, progress.StepTabState, "what shows on its tabs changed", nil)
		}
	})
}

// OnSandboxPorts takes a sandbox relay's news (driver.SandboxPorts): the
// ports listening in the VM or container vm, none once it stopped.
func (b *Broker) OnSandboxPorts(vm string, ports []driver.ListenPort) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agentList() {
		if a.spec == nil || a.spec.VMName() != vm {
			continue
		}
		if slices.Equal(a.sandboxPorts, ports) {
			return
		}
		a.sandboxPorts = slices.Clone(ports)
		b.stateCue(a)
		return
	}
}

// AnsweredCredential is the harness of the agent in VM vm, and the file of
// the credential the daemon answers its requests with
// (harness.Credential.Answered); ok is false for any other agent's VM.
func (b *Broker) AnsweredCredential(vm string) (name, file string, ok bool) {
	for _, s := range b.specsInVM(vm) {
		p, err := spec.PlanSpawn(s, b.planEnv())
		if err != nil {
			continue
		}
		for _, c := range p.Credentials {
			if c.Answered {
				return s.Harness, c.File, true
			}
		}
	}
	return "", "", false
}

// UnopenedHosts are the hosts the harness of the agent in VM vm may reach
// with its TLS unopened (harness.Auth.Unopened).
func (b *Broker) UnopenedHosts(vm string) []string {
	var out []string
	for _, s := range b.specsInVM(vm) {
		for _, h := range spec.UnopenedHostsOf(s.Harness) {
			if !slices.Contains(out, h) {
				out = append(out, h)
			}
		}
	}
	return out
}

// specsInVM are the specs of the agents in VM vm: one's and its subagents'.
func (b *Broker) specsInVM(vm string) (out []*spec.Spec) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, a := range b.agentList() {
		if a.spec != nil && a.spec.VMName() == vm && b.inVM(a.spec) {
			out = append(out, a.spec)
		}
	}
	return out
}

// seedTabs reads a session's tabs' ports and programs once (after the
// daemon started, or a session it now follows): the events say only what
// changes. Called without the lock.
func (b *Broker) seedTabs(a *agent, session string) {
	b.mu.Lock()
	if b.tabSeeded[session] || b.closed {
		b.mu.Unlock()
		return
	}
	if b.tabSeeded == nil {
		b.tabSeeded = map[string]bool{}
	}
	b.tabSeeded[session] = true
	rex := b.rexOf(a)
	sandbox := a.vmRex != nil
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(b.ctx, 30*time.Second)
	defer cancel()
	wins, err := rex.Layout(ctx, session)
	if err != nil {
		return
	}
	seen := map[string]*tabInfo{}
	for _, w := range wins {
		for _, blk := range w.Blocks {
			t := &tabInfo{sandbox: sandbox}
			if p, err := rex.Process(ctx, session, blk); err == nil && !p.ForegroundSelf {
				t.program = p.Foreground
			}
			if tp, err := rex.Ports(ctx, session, blk); err == nil {
				t.ports = tp.Ports
			}
			seen[blk] = t
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.tabInfo == nil {
		b.tabInfo = map[string]map[string]*tabInfo{}
	}
	m := b.tabInfo[session]
	if m == nil {
		m = map[string]*tabInfo{}
		b.tabInfo[session] = m
	}
	changed := false
	for blk, t := range seen {
		if m[blk] != nil {
			continue // an event got there first, and is newer
		}
		m[blk] = t
		changed = changed || !t.empty()
	}
	if changed {
		b.tabStateChanged(session)
	}
}

// TabState is what shows on an agent's tabs, and the ports its programs
// and its sandbox listen on (wire.TabState, without forwards: those are
// the daemon's).
func (b *Broker) TabState(ctx context.Context, addr string) (wire.TabState, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return wire.TabState{}, fmt.Errorf("no local agent %s", addr)
	}
	st := wire.TabState{Agent: addr, Running: a.block.ID != "", Isolation: b.isolationName(a.spec)}
	session := a.watching
	if session == "" {
		session = a.block.SessionID
	}
	tabs := map[string]tabInfo{}
	for blk, t := range b.tabInfo[session] {
		tabs[blk] = *t
	}
	sandbox := slices.Clone(a.sandboxPorts)
	published := map[int]int{}
	if a.spec != nil && st.Isolation != spec.IsolationNone {
		for _, p := range a.spec.Ports {
			published[p.Guest] = p.Host
		}
	}
	rex := b.rexOf(a)
	whose, rest := b.beside(a)
	b.mu.Unlock()

	var wins []driver.Window
	if session != "" && len(tabs) > 0 {
		var err error
		if wins, err = rex.Layout(ctx, session); err != nil {
			wins = nil
		}
	}
	byPort := map[int]int{} // port → index in st.Ports
	add := func(p driver.ListenPort, window string, inSandbox bool) {
		if i, ok := byPort[p.Port]; ok {
			if st.Ports[i].Window == "" {
				st.Ports[i].Window = window
			}
			return
		}
		wp := wire.Port{Port: p.Port, Address: p.Address, Process: p.Process, Window: window, Sandbox: inSandbox}
		if inSandbox {
			wp.Published = published[p.Port]
		}
		byPort[p.Port] = len(st.Ports)
		st.Ports = append(st.Ports, wp)
	}
	for _, w := range wins {
		ti := wire.TabInfo{Window: w.ID}
		seen := false
		for _, blk := range w.Blocks {
			t, ok := tabs[blk]
			if !ok {
				continue
			}
			seen = true
			if ti.Program == "" {
				ti.Program = t.program
			}
			if t.progress != nil && ti.Progress == nil {
				ti.Progress = &wire.TabProgress{State: t.progress.State, Percent: t.progress.Percent}
			}
			ti.Bells += t.bells
			for _, p := range t.ports {
				if !slices.Contains(ti.Ports, p.Port) {
					ti.Ports = append(ti.Ports, p.Port)
				}
				add(p, w.ID, t.sandbox)
			}
		}
		if seen {
			st.Tabs = append(st.Tabs, ti)
		}
	}
	for _, p := range sandbox {
		add(p, "", true)
	}
	for i := range st.Ports {
		p := &st.Ports[i]
		owner := rest
		for _, w := range wins {
			for _, blk := range w.Blocks {
				if w.ID == p.Window && whose[blk] != "" {
					owner = whose[blk]
				}
			}
		}
		p.Other = owner != "" && owner != addr
	}
	slices.SortFunc(st.Ports, func(x, y wire.Port) int { return x.Port - y.Port })
	return st, nil
}

// beside says whose each agent's own tab is, of those that run in a's
// session, and who has the other tabs: the main agent, or while that's
// stopped the first of its subagents. Callers hold mu.
func (b *Broker) beside(a *agent) (whose map[string]string, rest string) {
	main := config.MainOf(a.addr)
	whose = map[string]string{}
	for addr, x := range b.agents {
		if config.MainOf(addr) != main || x.block.ID == "" {
			continue
		}
		whose[x.block.ID] = addr
		if rest == "" || addr < rest { // the main agent's is the shortest
			rest = addr
		}
	}
	return whose, rest
}

// isolationName is where s runs on this machine, as TabState says it:
// none, vm, gvisor or devcontainer.
func (b *Broker) isolationName(s *spec.Spec) string {
	if iso := b.isolationOf(s); iso != "" {
		return iso
	}
	return config.IsolationVM
}

// DialPort connects to 127.0.0.1:port in a running agent's sandbox,
// through its relay, for a forward the user opened: nothing in the
// sandbox or the agent's settings changes.
func (b *Broker) DialPort(ctx context.Context, addr string, port int) (net.Conn, error) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil || a.spec == nil {
		b.mu.Unlock()
		return nil, fmt.Errorf("no local agent %s", addr)
	}
	s := a.spec
	b.mu.Unlock()
	if b.unisolated(s) {
		return nil, fmt.Errorf("%s runs on this machine without a sandbox: its port %d is on localhost already", addr, port)
	}
	sp, ok := b.vmOf(s).(driver.SandboxPorts)
	if !ok {
		return nil, fmt.Errorf("%s's sandbox can't be reached here (no relay into it)", addr)
	}
	return sp.DialPort(ctx, vmName(s), port)
}
