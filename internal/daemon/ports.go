package daemon

// An agent's listening ports, for the app, and this machine's forwards to
// them (PLAN §5 "Ports and forwards"), as VS Code Remote does it:
//
//   - An unisolated agent of this machine: the port is on localhost
//     already. Nothing to forward; the app opens it.
//   - A sandboxed agent of this machine (a VM, gVisor, a dev container):
//     a port its ports setting publishes is on localhost already. Any
//     other is reached through the sandbox's relay (driver.SandboxPorts):
//     a forward listens on 127.0.0.1 here and each connection is a relay
//     stream to 127.0.0.1:<port> inside. Nothing about the sandbox
//     changes, so it needs no restart; to publish it for good you add it
//     to the agent's settings in the app, which is a restart.
//   - An agent of another machine (linked over ssh): one `ssh -N -L
//     127.0.0.1:<here>:<there>` per forward, to the port on that
//     machine's loopback (an unisolated agent's, or a published one), or
//     to a socket that machine's daemon serves into the sandbox (an
//     endpoint, below).
//
// Forwards bind 127.0.0.1 only, take another port here when the same one
// is taken, and end when the port closes, the agent stops, or you close
// them. The daemon owns them, so they outlive the app; the ones you
// opened are remembered (forwards.json) and come back when the port
// listens again, after a daemon restart too.
//
// Which forward by itself: defaults.forward_ports. auto (the default)
// forwards an agent of another machine's port that its machine can
// already reach, as VS Code does; a port only inside a sandbox is always
// your click, since that's a way in its settings don't have. ask:
// nothing by itself. A forward is always this machine's user's doing: no
// agent, MCP tool or peer can ask for one, and none changes an agent's
// settings.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/ports"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/wire"
)

var _ control.Porter = (*Daemon)(nil)

// Forward ways (wire.Forward.Via).
const (
	viaRelay = "relay"
	viaSSH   = "ssh"
)

// portsRefresh is how often every agent's ports are read again anyway: a
// cue lost while a link was down, an agent of an older machine.
var portsRefresh = time.Minute

// portsSettle is how long a cue waits for more before the read.
var portsSettle = 100 * time.Millisecond

type fwdKey struct {
	agent string
	port  int
}

// forward is one forward to this machine's loopback.
type forward struct {
	key   fwdKey
	local int
	auto  bool
	via   string
	err   string
	stop  func()
	done  chan struct{} // closed when it has stopped for good
	ready chan struct{} // closed once it listens (or gave up)
}

// portsMgr keeps every agent's view and this machine's forwards.
type portsMgr struct {
	d *Daemon

	mu        sync.Mutex
	views     map[string]wire.TabState // by agent address, without forwards
	fwds      map[fwdKey]*forward
	wanted    map[fwdKey]int  // forwards you opened → the local port they had
	saving    sync.Mutex      // one save at a time: the newest list is the last written
	dismissed map[fwdKey]bool // automatic forwards you closed, until the port closes
	busy      map[string]bool // a read of the agent runs
	again     map[string]bool // and another was asked for meanwhile
	timers    map[string]*time.Timer
	// endpoints are what this machine serves into its sandboxes for
	// another machine's forwards (portEndpoint).
	endpoints map[fwdKey]*endpoint
}

type endpoint struct {
	addr string // a socket path, or 127.0.0.1:<port> on Windows
	ln   net.Listener
}

func (d *Daemon) ports() *portsMgr {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.pm == nil {
		d.pm = &portsMgr{d: d, views: map[string]wire.TabState{}, fwds: map[fwdKey]*forward{}, wanted: map[fwdKey]int{},
			dismissed: map[fwdKey]bool{}, busy: map[string]bool{}, again: map[string]bool{}, timers: map[string]*time.Timer{},
			endpoints: map[fwdKey]*endpoint{}}
		d.pm.load()
	}
	return d.pm
}

// startPorts follows the cues that an agent's tabs or ports changed, and
// its state, while the daemon runs, and returns the stop: every forward
// and endpoint closes.
func (d *Daemon) startPorts(ctx context.Context) (stop func()) {
	m := d.ports()
	evs, unsub := d.SubscribeEvents(nil)
	pctx, cancel := context.WithCancel(ctx)
	go func() {
		tick := time.NewTicker(portsRefresh)
		defer tick.Stop()
		m.refreshAll()
		for {
			select {
			case <-pctx.Done():
				return
			case e := <-evs:
				if e.Agent != "" && (e.Step == progress.StepTabState || e.Op == progress.OpState || e.Op == progress.OpStop) {
					m.cue(e.Agent)
				}
			case <-tick.C:
				m.refreshAll()
			}
		}
	}()
	return func() {
		cancel()
		unsub()
		m.closeAll()
	}
}

// refreshAll reads every agent's ports again: this machine's, and the
// linked machines' that have ports or forwards here (the others' news
// comes as a cue over the link).
func (m *portsMgr) refreshAll() {
	mesh := m.d.Broker.Mesh()
	m.mu.Lock()
	keep := map[string]bool{}
	for a, st := range m.views {
		if len(st.Ports) > 0 {
			keep[a] = true
		}
	}
	for k := range m.wanted {
		keep[k.agent] = true
	}
	for k := range m.fwds {
		keep[k.agent] = true
	}
	m.mu.Unlock()
	for _, p := range mesh.Projects {
		if p.Host == "" {
			m.cue(p.Name)
		} else if a := p.Name + "@" + p.Host; keep[a] {
			m.cue(a)
		}
	}
}

// cue reads the agent's ports again after a short wait.
func (m *portsMgr) cue(agent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t := m.timers[agent]; t != nil {
		return
	}
	m.timers[agent] = time.AfterFunc(portsSettle, func() {
		m.mu.Lock()
		delete(m.timers, agent)
		m.mu.Unlock()
		m.refresh(agent)
	})
}

// refresh reads the agent's ports and makes the forwards follow, one
// read of an agent at a time.
func (m *portsMgr) refresh(agent string) {
	m.mu.Lock()
	if m.busy[agent] {
		m.again[agent] = true
		m.mu.Unlock()
		return
	}
	m.busy[agent] = true
	m.mu.Unlock()
	for {
		m.refreshOnce(agent)
		m.mu.Lock()
		if !m.again[agent] {
			delete(m.busy, agent)
			m.mu.Unlock()
			return
		}
		delete(m.again, agent)
		m.mu.Unlock()
	}
}

// read is the agent's tab state as its own daemon has it.
func (m *portsMgr) read(ctx context.Context, agent string) (wire.TabState, error) {
	d := m.d
	if host, name, ok := d.remoteAgent(agent); ok {
		var st wire.TabState
		if err := d.control(ctx, host, control.MethodTabState, control.AgentParams{Agent: name}, &st); err != nil {
			return st, err
		}
		st.Agent, st.Host = agent, host
		return st, nil
	}
	return d.Broker.TabState(ctx, agent)
}

func (m *portsMgr) refreshOnce(agent string) {
	d := m.d
	ctx, cancel := context.WithTimeout(d.ctx, 30*time.Second)
	defer cancel()
	st, err := m.read(ctx, agent)
	if err != nil {
		if _, _, remote := d.remoteAgent(agent); !remote {
			// Gone from the mesh: as if it stopped.
			st = wire.TabState{Agent: agent}
		} else {
			return // the link is down, or an older machine: keep what we had
		}
	}
	if !st.Running {
		st.Ports = nil // what was listening went with it
	}
	m.mu.Lock()
	old, had := m.views[agent]
	m.views[agent] = st
	m.mu.Unlock()

	before := portSet(old.Ports)
	now := portSet(st.Ports)
	changed := !had || !maps.Equal(before, now)
	// Ports that closed: their forwards end, and you see why.
	for _, port := range slices.Sorted(maps.Keys(before)) {
		if _, ok := now[port]; ok {
			continue
		}
		k := fwdKey{agent, port}
		m.mu.Lock()
		f := m.fwds[k]
		delete(m.fwds, k)
		delete(m.dismissed, k)
		m.mu.Unlock()
		msg := fmt.Sprintf("port %d closed", port)
		var flocal int
		if f != nil {
			f.stop()
			flocal, _ = m.state(f)
			msg += fmt.Sprintf("; its forward to localhost:%d ended", flocal)
			changed = true
		}
		if before[port].Other && f == nil {
			continue // another agent's news
		}
		if had && st.Running {
			m.news(agent, progress.StepPort, msg, map[string]any{"port": port}, "port_closed")
		} else if f != nil {
			m.news(agent, progress.StepForward, msg, map[string]any{"port": port, "local": flocal}, "forward_closed")
		}
	}
	// Ports that opened, and the forwards they want.
	auto := d.Broker.Mesh().AutoForward()
	for _, p := range st.Ports {
		k := fwdKey{agent, p.Port}
		m.mu.Lock()
		f := m.fwds[k]
		local, want := m.wanted[k]
		dismissed := m.dismissed[k]
		m.mu.Unlock()
		reach, _, _ := reachOf(st, p)
		isNew := had && before[p.Port] == nil
		byItself := auto && !p.Other && reach == "forward" && st.Host != "" && (!p.Sandbox || p.Published > 0) && !dismissed
		var opened *forward
		if f == nil && reach == "forward" && (want || byItself) {
			if local == 0 {
				local = p.Port
				if p.Published > 0 && st.Host != "" {
					local = p.Published
				}
			}
			opened = m.open(agent, st, p, local, !want)
			changed = true
		}
		if (!isNew || p.Other) && opened == nil {
			continue // open when first seen, or another agent's: news only of a forward it gets
		}
		msg := fmt.Sprintf("port %d opened", p.Port)
		if !isNew {
			msg = fmt.Sprintf("port %d is open", p.Port)
		}
		proc := printable(p.Process)
		if proc != "" {
			msg += " by " + proc
		}
		detail := map[string]any{"port": p.Port, "process": proc}
		switch {
		case opened != nil:
			<-opened.ready
			if local, ferr := m.state(opened); ferr == "" {
				msg += fmt.Sprintf(", forwarded to localhost:%d", local)
				detail["local"] = local
			} else {
				msg += "; forwarding it failed: " + ferr
			}
		case reach == "local":
			_, url, _ := reachOf(st, p)
			msg += ", on " + strings.TrimPrefix(url, "http://")
		case p.Sandbox:
			msg += " in its sandbox: forward it from the app, or add it to the agent's ports"
		default:
			msg += fmt.Sprintf(" on %s: forward it from the app", st.Host)
		}
		m.news(agent, progress.StepPort, msg, detail, "port_opened")
	}
	// The app reads the view again on this cue: anything in it, the
	// tabs' too.
	if changed || !reflect.DeepEqual(old, st) {
		d.note(agent, progress.OpPorts, progress.StepPortsChanged, "its tabs, ports or forwards changed", nil)
	}
	if st.Host == "" {
		m.dropEndpoints(agent, now)
	}
}

func portSet(ps []wire.Port) map[int]*wire.Port {
	out := map[int]*wire.Port{}
	for i := range ps {
		out[ps[i].Port] = &ps[i]
	}
	return out
}

// reachOf says how this machine reaches p: "local" with its URL, or
// "forward" with the target a forward dials (on the agent's machine, for
// ssh), or "" when it can't.
func reachOf(st wire.TabState, p wire.Port) (reach, url, target string) {
	addr := p.Address
	switch {
	case addr == "" || addr == "0.0.0.0" || addr == "::" || addr == "127.0.0.1" || strings.HasPrefix(addr, "127."):
		addr = "127.0.0.1"
	case addr == "::1":
		addr = "[::1]"
	case strings.Contains(addr, "%"):
		return "", "", "" // link-local with a zone: not something to forward
	case strings.Contains(addr, ":"):
		addr = "[" + addr + "]"
	}
	host := "localhost"
	if addr != "127.0.0.1" && addr != "[::1]" {
		host = addr
	}
	if st.Host == "" {
		switch {
		case !p.Sandbox:
			return "local", fmt.Sprintf("http://%s:%d", host, p.Port), ""
		case p.Published > 0:
			return "local", fmt.Sprintf("http://localhost:%d", p.Published), ""
		}
		return "forward", "", "" // through the sandbox's relay
	}
	switch {
	case !p.Sandbox:
		return "forward", "", fmt.Sprintf("%s:%d", addr, p.Port)
	case p.Published > 0:
		return "forward", "", fmt.Sprintf("127.0.0.1:%d", p.Published)
	}
	return "forward", "", "" // an endpoint its daemon serves into the sandbox
}

// news records a port's news: Activity's live list, and the log.
func (m *portsMgr) news(agent, step string, msg string, detail map[string]any, kind string) {
	m.d.note(agent, progress.OpPorts, step, msg, detail)
	if m.d.Broker != nil {
		e := audit.Entry{Kind: kind, Agent: agent, Detail: maps.Clone(detail)}
		if e.Detail == nil {
			e.Detail = map[string]any{}
		}
		e.Detail["msg"] = msg
		m.d.Broker.AuditEntry(e)
	}
}

// open starts a forward and returns it (it may still be coming up: wait
// on ready). Callers don't hold mu.
func (m *portsMgr) open(agent string, st wire.TabState, p wire.Port, local int, auto bool) *forward {
	k := fwdKey{agent, p.Port}
	f := &forward{key: k, auto: auto, done: make(chan struct{}), ready: make(chan struct{})}
	var start func()
	if st.Host == "" {
		// Through the sandbox's relay: it listens here at once.
		f.via = viaRelay
		close(f.ready)
		close(f.done)
		ln, err := ports.Listen(local)
		if err != nil {
			f.err, f.stop = err.Error(), func() {}
		} else {
			f.local, f.stop = ports.Port(ln), func() { ln.Close() }
			start = func() {
				go ports.Serve(ln, func(ctx context.Context) (net.Conn, error) { return m.d.Broker.DialPort(ctx, agent, p.Port) })
				m.remember(k, f.local, auto)
			}
		}
	} else {
		f.via = viaSSH
		ctx, cancel := context.WithCancel(m.d.ctx)
		f.stop = cancel
		start = func() { go m.runSSH(ctx, f, st, p, local) }
	}
	m.mu.Lock()
	if old := m.fwds[k]; old != nil {
		m.mu.Unlock()
		f.stop()
		return old
	}
	m.fwds[k] = f
	m.mu.Unlock()
	if start != nil {
		start()
	}
	return f
}

// state is a forward's port here and its error, now.
func (m *portsMgr) state(f *forward) (local int, err string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return f.local, f.err
}

// remember keeps the port here of a forward you opened. One you closed
// while it was coming up stays forgotten: it is wanted from the moment you
// open it (Forward) until you close it, and only then has a port to keep.
func (m *portsMgr) remember(k fwdKey, local int, auto bool) {
	if auto {
		return
	}
	m.mu.Lock()
	_, still := m.wanted[k]
	if still {
		m.wanted[k] = local
	}
	m.mu.Unlock()
	if still {
		m.save()
	}
}

// runSSH keeps one ssh -L up while ctx lasts, restarting it with backoff.
func (m *portsMgr) runSSH(ctx context.Context, f *forward, st wire.TabState, p wire.Port, local int) {
	defer close(f.done)
	readyOnce := sync.OnceFunc(func() { close(f.ready) })
	defer readyOnce()
	h := m.d.Broker.Mesh().Host(st.Host)
	setErr := func(e string) {
		m.mu.Lock()
		f.err = e
		m.mu.Unlock()
	}
	if h == nil || !h.Dials() {
		setErr(st.Host + " has no ssh url in mesh.yaml to forward over")
		return
	}
	_, _, target := reachOf(st, p)
	name := strings.TrimSuffix(st.Agent, "@"+st.Host)
	if target == "" {
		// Into the sandbox there: a socket its daemon serves.
		var ep struct {
			Address string `json:"address"`
		}
		if err := m.d.control(ctx, st.Host, "port_endpoint", map[string]any{"agent": name, "port": p.Port}, &ep); err != nil {
			setErr(err.Error())
			return
		}
		target = ep.Address
		defer func() {
			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			var ignore any
			_ = m.d.control(cctx, st.Host, "port_endpoint", map[string]any{"agent": name, "port": p.Port, "close": true}, &ignore)
		}()
	}
	backoff := time.Second
	for ctx.Err() == nil {
		ln, err := ports.Listen(local)
		if err != nil {
			setErr(err.Error())
			readyOnce()
			return
		}
		got := ports.Port(ln)
		ln.Close()
		args, err := link.ForwardSSHArgs(*h, got, target)
		if err != nil {
			setErr(err.Error())
			readyOnce()
			return
		}
		cmd := sshCommand(ctx, args...)
		var stderr strings.Builder
		cmd.Stderr = &lockedWriter{w: &stderr}
		wait, err := link.StartSSH(cmd)
		if err != nil {
			setErr(err.Error())
			readyOnce()
			return
		}
		exited := make(chan struct{})
		go func() { wait(); close(exited) }()
		up := waitListening(ctx, got, exited, 20*time.Second)
		if up {
			m.mu.Lock()
			f.local, f.err = got, ""
			m.mu.Unlock()
			m.remember(f.key, got, f.auto)
			readyOnce()
			m.d.note(st.Agent, progress.OpPorts, progress.StepPortsChanged, "a forward came up", nil)
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
			<-exited
			return
		case <-exited:
		}
		why := strings.TrimSpace(stderr.String())
		if why == "" {
			why = "ssh exited"
		}
		setErr("ssh to " + st.Host + ": " + lastLineOf(why))
		readyOnce()
		m.d.note(st.Agent, progress.OpPorts, progress.StepPortsChanged, "a forward went down", nil)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(2*backoff, 30*time.Second)
		local = got
	}
}

// waitListening waits for ssh to listen on 127.0.0.1:port here.
func waitListening(ctx context.Context, port int, exited <-chan struct{}, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		select {
		case <-exited:
			return false
		case <-ctx.Done():
			return false
		default:
		}
		if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 200*time.Millisecond); err == nil {
			c.Close()
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

func lastLineOf(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

type lockedWriter struct {
	mu sync.Mutex
	w  *strings.Builder
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// closeAll ends every forward and endpoint (the daemon stops). The ones
// you opened stay remembered.
func (m *portsMgr) closeAll() {
	m.mu.Lock()
	fs := slices.Collect(maps.Values(m.fwds))
	eps := slices.Collect(maps.Values(m.endpoints))
	m.fwds, m.endpoints = map[fwdKey]*forward{}, map[fwdKey]*endpoint{}
	m.mu.Unlock()
	for _, f := range fs {
		f.stop()
	}
	for _, f := range fs {
		<-f.done
	}
	for _, e := range eps {
		e.ln.Close()
	}
}

// view is the agent's tab state with this machine's forwards.
func (m *portsMgr) view(ctx context.Context, agent string) (wire.TabState, error) {
	m.mu.Lock()
	st, ok := m.views[agent]
	m.mu.Unlock()
	if !ok {
		m.refresh(agent)
		m.mu.Lock()
		st, ok = m.views[agent]
		m.mu.Unlock()
		if !ok {
			// Read it now, for its error.
			if _, err := m.read(ctx, agent); err != nil {
				return wire.TabState{}, err
			}
		}
	}
	st.AutoForward = m.d.Broker.Mesh().AutoForward()
	m.mu.Lock()
	defer m.mu.Unlock()
	st.Ports = slices.Clone(st.Ports)
	for i := range st.Ports {
		p := &st.Ports[i]
		reach, url, _ := reachOf(st, *p)
		p.Reach, p.URL = reach, url
		if f := m.fwds[fwdKey{agent, p.Port}]; f != nil {
			p.Forward = &wire.Forward{Local: f.local, Auto: f.auto, Via: f.via, Error: f.err}
			if f.local != 0 && f.err == "" {
				p.URL = fmt.Sprintf("http://localhost:%d", f.local)
			}
		}
	}
	return st, nil
}

// TabState is what shows on an agent's tabs and its ports, with this
// machine's forwards to them.
func (d *Daemon) TabState(ctx context.Context, agent string) (wire.TabState, error) {
	return d.ports().view(ctx, agent)
}

// Forward is you forwarding one of an agent's ports here, or closing the
// forward.
func (d *Daemon) Forward(ctx context.Context, p control.ForwardParams) (wire.TabState, error) {
	m := d.ports()
	k := fwdKey{p.Agent, p.Port}
	if p.Open {
		if _, err := m.view(ctx, p.Agent); err != nil {
			return wire.TabState{}, err
		}
		m.mu.Lock()
		st := m.views[p.Agent]
		var port *wire.Port
		for i := range st.Ports {
			if st.Ports[i].Port == p.Port {
				port = &st.Ports[i]
			}
		}
		if port == nil {
			m.mu.Unlock()
			return wire.TabState{}, fmt.Errorf("%s isn't listening on port %d", p.Agent, p.Port)
		}
		if reach, url, _ := reachOf(st, *port); reach != "forward" {
			m.mu.Unlock()
			if reach == "local" {
				return wire.TabState{}, fmt.Errorf("port %d is on this machine already: %s", p.Port, url)
			}
			return wire.TabState{}, fmt.Errorf("port %d listens on %s, which a forward can't reach", p.Port, port.Address)
		}
		delete(m.dismissed, k)
		if _, ok := m.wanted[k]; !ok {
			m.wanted[k] = 0
		}
		f := m.fwds[k]
		if f != nil {
			f.auto = false // yours now: kept when the port comes back
		}
		m.mu.Unlock()
		if f == nil {
			want := p.Port
			if port.Published > 0 && st.Host != "" {
				want = port.Published
			}
			f = m.open(p.Agent, st, *port, want, false)
		} else if local, _ := m.state(f); local != 0 {
			m.remember(k, local, false)
		}
		select {
		case <-f.ready:
		case <-ctx.Done():
		}
		local, ferr := m.state(f)
		msg := fmt.Sprintf("forwarded port %d to localhost:%d", p.Port, local)
		if ferr != "" {
			msg = fmt.Sprintf("forwarding port %d failed: %s", p.Port, ferr)
		}
		m.news(p.Agent, progress.StepForward, msg, map[string]any{"port": p.Port, "local": local}, "forward_opened")
	} else {
		m.mu.Lock()
		f := m.fwds[k]
		delete(m.fwds, k)
		_, was := m.wanted[k]
		delete(m.wanted, k)
		if f != nil {
			m.dismissed[k] = true // not again by itself, until the port closes
		}
		m.mu.Unlock()
		if was {
			m.save()
		}
		if f != nil {
			f.stop()
			local, _ := m.state(f)
			m.news(p.Agent, progress.StepForward, fmt.Sprintf("closed the forward of port %d (localhost:%d)", p.Port, local),
				map[string]any{"port": p.Port, "local": local}, "forward_closed")
		}
	}
	d.note(p.Agent, progress.OpPorts, progress.StepPortsChanged, "its forwards changed", nil)
	return m.view(ctx, p.Agent)
}

// --- the forwards you opened, kept across restarts ---

type savedForward struct {
	Agent string `json:"agent"`
	Port  int    `json:"port"`
	Local int    `json:"local"`
}

func (m *portsMgr) file() string { return filepath.Join(m.d.o.Dir, config.ForwardsFile) }

func (m *portsMgr) load() {
	b, err := sys.ReadAtomic(m.file())
	if err != nil {
		return
	}
	var saved []savedForward
	if json.Unmarshal(b, &saved) != nil {
		return
	}
	for _, s := range saved {
		if s.Agent != "" && s.Port > 0 && s.Port < 65536 {
			m.wanted[fwdKey{s.Agent, s.Port}] = s.Local
		}
	}
}

// save writes the forwards you opened. One at a time, and the list is read
// inside its turn: of two saves at once, the one that writes last has the
// newer list, so the file never ends as the older one.
func (m *portsMgr) save() {
	m.saving.Lock()
	defer m.saving.Unlock()
	m.mu.Lock()
	saved := []savedForward{}
	for k, local := range m.wanted {
		saved = append(saved, savedForward{Agent: k.agent, Port: k.port, Local: local})
	}
	m.mu.Unlock()
	slices.SortFunc(saved, func(a, b savedForward) int {
		if c := strings.Compare(a.Agent, b.Agent); c != 0 {
			return c
		}
		return a.Port - b.Port
	})
	b, _ := json.MarshalIndent(saved, "", "  ")
	if err := sys.WriteAtomic(m.file(), append(b, '\n'), 0o600); err != nil {
		m.d.log.Warn("ports: can't remember the forwards you opened", "error", err)
	}
}

// --- endpoints: another machine's forward into one of our sandboxes ---

// portEndpoint opens (or closes) what the dialing machine's ssh forwards
// to for one of our sandboxed agents' ports: a socket here only this
// account can open (on Windows, 127.0.0.1:<free port>), whose connections
// go through the sandbox's relay. It closes when the port does, the agent
// stops, or that machine closes its forward.
func (d *Daemon) portEndpoint(ctx context.Context, host string, raw json.RawMessage) (any, error) {
	var p struct {
		Agent string `json:"agent"`
		Port  int    `json:"port"`
		Close bool   `json:"close"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.Agent, "@") || p.Port <= 0 || p.Port > 65535 {
		return nil, errors.New("a port endpoint from another host names a port of one of this one's agents")
	}
	m := d.ports()
	k := fwdKey{p.Agent, p.Port}
	if p.Close {
		m.mu.Lock()
		e := m.endpoints[k]
		delete(m.endpoints, k)
		m.mu.Unlock()
		if e != nil {
			e.ln.Close()
		}
		return map[string]any{}, nil
	}
	st, err := d.Broker.TabState(ctx, p.Agent)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(st.Ports, func(x wire.Port) bool { return x.Port == p.Port && x.Sandbox }) {
		return nil, fmt.Errorf("%s isn't listening on port %d in its sandbox", p.Agent, p.Port)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.endpoints[k]; e != nil {
		return map[string]string{"address": e.addr}, nil
	}
	var ln net.Listener
	var addr string
	if runtime.GOOS == "windows" {
		if ln, err = ports.Listen(0); err != nil {
			return nil, err
		}
		addr = fmt.Sprintf("127.0.0.1:%d", ports.Port(ln))
	} else {
		dir := filepath.Join(d.o.Dir, "run", "ports")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		addr = filepath.Join(dir, fmt.Sprintf("%s-%d.sock", p.Agent, p.Port))
		_ = os.Remove(addr)
		if ln, err = net.Listen("unix", addr); err != nil {
			return nil, err
		}
		_ = os.Chmod(addr, 0o600)
	}
	agent, port := p.Agent, p.Port
	go ports.Serve(ln, func(ctx context.Context) (net.Conn, error) { return d.Broker.DialPort(ctx, agent, port) })
	m.endpoints[k] = &endpoint{addr: addr, ln: ln}
	d.log.Info("ports: "+host+" forwards port "+strconv.Itoa(port)+" of "+agent, "host", host)
	return map[string]string{"address": addr}, nil
}

// dropEndpoints closes the agent's endpoints whose port closed.
func (m *portsMgr) dropEndpoints(agent string, now map[int]*wire.Port) {
	m.mu.Lock()
	var gone []*endpoint
	for k, e := range m.endpoints {
		if k.agent == agent && now[k.port] == nil {
			gone = append(gone, e)
			delete(m.endpoints, k)
		}
	}
	m.mu.Unlock()
	for _, e := range gone {
		e.ln.Close()
	}
}

// printable is a program's name as a sandbox said it, safe to show: no
// control characters, at most 40 of the rest.
func printable(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "…"
	}
	return s
}

// note is one event in Activity's live list.
func (d *Daemon) note(agent string, op progress.Op, step, msg string, detail map[string]any) {
	if d.hub != nil {
		progress.NewReporter(d.hub, agent, op, time.Now).Info(step, msg, detail)
	}
}

// sshCommand starts a forward's ssh (a test's fake, in tests).
var sshCommand = link.SSHCommand
