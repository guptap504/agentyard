package link

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/listen"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Local is the daemon, as the link sees it. Every name passed is a host's
// name in this daemon's mesh.yaml; agent names in the params are local to
// whoever sent them (the daemon adds @host to a sender). Traces arrive
// with Local filled in: this side's form of the id.
//
// Task, Cancel, Reply and Kill answer durable messages: a *wire.Error is
// sent back as is (retryable when Retryable says so; every other error
// is final). They run on one worker per session, in arrival order.
type Local interface {
	Task(host string, p TaskParams) (TaskAck, error)
	Cancel(host string, p CancelParams) error
	Reply(host string, p ReplyParams) error
	Kill(host string, p KillParams) error
	Progress(host string, p ProgressParams)
	// Step is a start step of one of our agents on host (one this host
	// dials, so its agents are this user's).
	Step(host string, p StepParams)
	// Control opens an agent's session, or a shell in it, for the dialing
	// host's user (only asked on sessions the other host dialled).
	Control(ctx context.Context, host string, p ControlParams) (any, error)
	// Login answers a host that this daemon dialled and that has no login
	// of its own: this host's, if it forwards its logins to that one
	// (hosts.<host>.forward_login).
	Login(ctx context.Context, host string, p LoginParams) (LoginResult, error)
	// Browse has this host's app do an agent's browser tool, for a host this
	// one dials (ErrNoApp: none is open).
	Browse(ctx context.Context, host string, c wire.BrowseCall) (wire.BrowseAnswer, error)
	// Forwards is whether this host forwards its logins to host, one it
	// dials; Forwarding that host, which dialled in, says whether it does.
	Forwards(host string) bool
	Forwarding(host string, on bool)

	// Cards is what this host shares with host now (Trace.Local and
	// Task.Local/OriginHost filled in; the Manager turns them into ids).
	// owner: host dialled in over ssh, as this host's user, so it's that
	// user (every agent here is theirs to see); otherwise peers decide.
	Cards(host string, owner bool) []Card
	// PeerCards is the host's shared cards (Trace.Local and Task.Local
	// filled in), after every snapshot and change.
	PeerCards(host string, cards []Card)
	// Agents are the names of this host's own agents, which a host that
	// dialled in is told; PeerAgents those of one this host dials, after
	// every snapshot. all is false for a host too old to say: those are
	// the ones it shares.
	Agents() []string
	PeerAgents(host string, names []string, all bool)
	// LinkChanged says a host's link came up or went down.
	LinkChanged(host string, up bool)
	// Acked is a durable message's ack; Failed is one the host refused
	// for good (it has left the outbox).
	Acked(host, method string, params, result json.RawMessage)
	Failed(host, method string, params json.RawMessage, e *wire.Error)
}

// Options configure a Manager. Zero durations take the defaults.
type Options struct {
	Self  func() string        // this host's name in the mesh (self:)
	ID    func() string        // this computer's id (config.ID); nil or "": not said
	Hosts func() []config.Host // hosts: as mesh.yaml says now
	Store *Store
	Local Local
	Log   *slog.Logger
	Dial  DialFunc // default SSH
	Build Build    // this daemon's, sent in hellos

	Keepalive    time.Duration // ping interval (1 s)
	Misses       int           // dead after Keepalive × Misses with no byte (3)
	Window       int           // durable messages in flight per session (256)
	BackoffBase  time.Duration // reconnect backoff (100 ms, doubling)
	BackoffMax   time.Duration // and its cap (30 s)
	HelloTimeout time.Duration // a dial's hello answer (20 s)
	SyncEvery    time.Duration // how often hosts: is re-read (2 s)
}

func (o *Options) defaults() {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	def(&o.Keepalive, time.Second)
	def(&o.BackoffBase, 100*time.Millisecond)
	def(&o.BackoffMax, 30*time.Second)
	def(&o.HelloTimeout, 20*time.Second)
	def(&o.SyncEvery, 2*time.Second)
	if o.Misses <= 0 {
		o.Misses = 3
	}
	if o.Window <= 0 {
		o.Window = 256
	}
	if o.Dial == nil {
		o.Dial = SSH
	}
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.ID == nil {
		o.ID = func() string { return "" }
	}
	if o.Self == nil {
		o.Self = func() string { return "host" }
	}
	if o.Hosts == nil {
		o.Hosts = func() []config.Host { return nil }
	}
}

var errStopping = errors.New("the daemon is shutting down")

// Manager keeps this daemon's links: one dial loop per host with a URL,
// sessions the other hosts open, and each host's outbox.
type Manager struct {
	o           Options
	hostID      string
	incarnation string
	ctx         context.Context
	cardsKick   chan struct{}

	mu    sync.Mutex
	over  bool // Run ended: no session starts any more
	peers map[string]*peer
	ids   map[string]string // host name → host id, as last seen

	// busy holds the durable keys being answered now, so a resend on a
	// new session waits for the old session's answer instead of running
	// it a second time (seen, then remember, isn't atomic on its own).
	busyMu sync.Mutex
	busy   map[string]chan struct{}
}

// peer is one host. Guarded by Manager.mu.
type peer struct {
	name     string
	cfg      config.Host
	out      *outbox
	cur      *session
	since    time.Time // when cur came up (or the link last went down)
	hostID   string
	inc      string
	computer string // its id, from the last hello it said one in
	lastErr  string
	errAt    time.Time
	sessions int
	stop     context.CancelFunc // its dial loop; nil when it doesn't dial
	wake     chan struct{}

	build Build // its agentyard, from its last hello

	inInc string // the host's cards: its incarnation, version and set
	inVer int64
	in    map[string]Card

	sentAgents []string // ours, as last sent on cur
	outVer     int64    // ours, as last sent on cur
	sent       map[string]string
	snapping   bool
}

// New makes a Manager; Run and Serve start it.
func New(o Options) (*Manager, error) {
	o.defaults()
	if o.Store == nil || o.Local == nil {
		return nil, errors.New("link: Store and Local are required")
	}
	id, err := o.Store.HostID()
	if err != nil {
		return nil, fmt.Errorf("link: host id: %w", err)
	}
	ids, err := o.Store.hostIDs()
	if err != nil {
		return nil, fmt.Errorf("link: hosts: %w", err)
	}
	return &Manager{o: o, hostID: id, incarnation: "i-" + randHex(6), peers: map[string]*peer{}, ids: ids,
		cardsKick: make(chan struct{}, 1), ctx: context.Background(), busy: map[string]chan struct{}{}}, nil
}

// HostID is this home's host id.
func (m *Manager) HostID() string { return m.hostID }

// Run keeps the links up until ctx ends: it follows hosts: (a new host
// gets a dial loop and an outbox, a removed one is let go) and sends card
// changes.
func (m *Manager) Run(ctx context.Context) {
	m.mu.Lock()
	m.ctx = ctx
	m.mu.Unlock()
	m.o.Store.forget(7 * 24 * time.Hour)
	m.sync(ctx)
	go m.cardsLoop(ctx)
	t := time.NewTicker(m.o.SyncEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.over = true
			var open []*session
			for _, p := range m.peers {
				if p.cur != nil {
					open = append(open, p.cur)
				}
			}
			m.mu.Unlock()
			for _, s := range open {
				s.close(errStopping)
			}
			return
		case <-t.C:
			m.sync(ctx)
		}
	}
}

// sync matches the peers with hosts:.
func (m *Manager) sync(ctx context.Context) {
	hosts := m.o.Hosts()
	m.mu.Lock()
	defer m.mu.Unlock()
	want := map[string]config.Host{}
	for _, h := range hosts {
		want[h.Name] = h
	}
	for name, p := range m.peers {
		h, ok := want[name]
		if ok && h.URL == p.cfg.URL && slices.Equal(h.SSHArgs, p.cfg.SSHArgs) && h.Agentyard == p.cfg.Agentyard && h.Home == p.cfg.Home && h.NoAutostart == p.cfg.NoAutostart && h.As == p.cfg.As {
			p.cfg = h
			continue
		}
		if p.stop != nil {
			p.stop()
			p.stop = nil
		}
		if !ok {
			if s := p.cur; s != nil {
				go func() {
					if s.dialed { // what it has of our logins goes with it
						s.tellForwards(func() bool { return false })
					}
					s.close(fmt.Errorf("%s was removed from hosts:", name))
				}()
			}
			delete(m.peers, name)
			m.o.Log.Info("link: host removed from mesh.yaml", "host", name)
			continue
		}
		p.cfg = h
		m.startDial(ctx, p)
	}
	for name, h := range want {
		if m.peers[name] != nil {
			continue
		}
		out, err := newOutbox(name, m.o.Store)
		if err != nil {
			m.o.Log.Error("link: outbox", "host", name, "error", err.Error())
			continue
		}
		p := &peer{name: name, cfg: h, out: out, wake: make(chan struct{}, 1), since: time.Now()}
		m.wireOutbox(p)
		m.peers[name] = p
		if n := out.len(); n > 0 {
			m.o.Log.Info("link: outbox restored", "host", name, "queued", n)
		}
		m.startDial(ctx, p)
	}
}

// startDial starts the host's dial loop if it has a URL. Callers hold mu.
func (m *Manager) startDial(ctx context.Context, p *peer) {
	if !p.cfg.Dials() {
		return
	}
	dctx, cancel := context.WithCancel(ctx)
	p.stop = cancel
	go m.dialLoop(dctx, p)
}

func (m *Manager) wireOutbox(p *peer) {
	p.out.onAck = func(it *item, res *wire.Message) {
		m.o.Local.Acked(p.name, it.method, it.params, res.Result)
	}
	p.out.onFail = func(it *item, e *wire.Error) {
		m.o.Log.Warn("link: refused by "+p.name, "method", it.method, "key", it.key, "error", e.Message)
		m.o.Local.Failed(p.name, it.method, it.params, e)
	}
}

// Retry makes every dial loop that is waiting out a backoff try now (a
// network change, a wake from sleep).
func (m *Manager) Retry() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.peers {
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) peer(name string) *peer {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.peers[name]
}

func (m *Manager) current(p *peer) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p.cur
}

// dialLoop keeps a link to the host up: dial when no session (from either
// side) is up, the first retry after a drop at once, then backing off.
func (m *Manager) dialLoop(ctx context.Context, p *peer) {
	attempt := 0
	for {
		if s := m.current(p); s != nil {
			select {
			case <-ctx.Done():
				return
			case <-s.done:
			}
			continue
		}
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff(attempt, m.o.BackoffBase, m.o.BackoffMax)):
			case <-p.wake:
			}
		}
		if ctx.Err() != nil {
			return
		}
		if m.current(p) != nil {
			continue // the host linked to us meanwhile
		}
		up, err := m.dialOnce(ctx, p)
		switch {
		case err != nil:
			m.setErr(p, err)
			attempt++
		case up < 2*time.Second:
			attempt = max(attempt, 0) + 1 // up and straight down again: back off anyway
		default:
			attempt = 0
		}
	}
}

func (m *Manager) setErr(p *peer, err error) {
	m.mu.Lock()
	changed := p.lastErr != err.Error()
	p.lastErr, p.errAt = err.Error(), time.Now()
	m.mu.Unlock()
	if changed {
		m.o.Log.Warn("link: can't reach "+p.name, "host", p.name, "error", err.Error())
	}
}

// dialOnce dials, says hello, and holds the session until it ends. It
// returns how long the session was up.
func (m *Manager) dialOnce(ctx context.Context, p *peer) (time.Duration, error) {
	m.mu.Lock()
	cfg := p.cfg
	m.mu.Unlock()
	conn, err := m.o.Dial(ctx, cfg)
	if err != nil {
		return 0, err
	}
	s := newSession(conn, conn, func() { conn.Close() }, true)
	var linkErr string
	var leMu sync.Mutex
	go m.worker(s)
	go s.run(func(s *session, msg *wire.Message) {
		if msg.Method == MethodLinkError {
			var le LinkErrorParams
			_ = msg.DecodeParams(&le)
			leMu.Lock()
			linkErr = le.Message
			leMu.Unlock()
			s.close(errors.New(le.Message))
			return
		}
		m.handle(s, msg)
	})
	hello := Hello{Proto: Proto, MinProto: MinProto, HostID: m.hostID, Incarnation: m.incarnation, Name: cmp.Or(cfg.As, m.o.Self()), As: p.name, Computer: m.o.ID(), Build: m.o.Build}
	res := make(chan error, 1)
	s.callAsync(MethodHello, hello, func(msg *wire.Message, err error) {
		if err != nil {
			res <- err
			return
		}
		var r HelloResult
		if err := msg.DecodeResult(&r); err != nil {
			res <- err
			return
		}
		switch {
		case r.HostID == m.hostID:
			res <- fmt.Errorf("%s is this agentyard home (same host id): hosts.%s points back at this machine", p.name, p.name)
			return
		case r.Proto < MinProto:
			res <- fmt.Errorf("%s speaks link protocol %d, and this agentyard needs %d or later: upgrade agentyard there", p.name, r.Proto, MinProto)
			return
		}
		// Hello is done here, in the read loop: the host's first requests
		// (its resent replies) are right behind this answer (P7).
		s.setPeer(p.name, r.HostID)
		s.hello.Store(true)
		m.register(p, s, r.HostID, r.Incarnation, r.Name, r.Build)
		res <- nil
	})
	t := time.NewTimer(m.o.HelloTimeout)
	defer t.Stop()
	select {
	case err = <-res:
	case <-t.C:
		err = fmt.Errorf("no hello answer from %s within %s", p.name, m.o.HelloTimeout)
	case <-ctx.Done():
		err = ctx.Err()
	case <-s.done:
		select {
		case err = <-res:
		case <-time.After(50 * time.Millisecond):
			err = s.err()
		}
	}
	if err != nil {
		s.close(err)
		leMu.Lock()
		why := linkErr
		leMu.Unlock()
		if why != "" {
			why = p.name + ": " + why
		} else {
			why = conn.Why()
		}
		if n := s.badLn.Load(); why == "" && n > 0 && errors.Is(err, ErrClosed) {
			why = fmt.Sprintf("%s answers, but not as agentyard does (%d lines of something else): does its shell's startup file print or start something? ssh there with the command true prints nothing when it's right", p.name, n)
		}
		var we *wire.Error
		switch {
		case errors.As(err, &we):
			return 0, fmt.Errorf("%s refused the link: %s", p.name, we.Message)
		case why != "":
			return 0, errors.New(why)
		}
		return 0, err
	}
	start := time.Now()
	<-s.done
	return time.Since(start), nil
}

// Serve takes the links other hosts open (through `agentyard link --stdio`
// on this host) until ctx ends.
func (m *Manager) Serve(ctx context.Context, ln net.Listener) {
	go func() { <-ctx.Done(); ln.Close() }()
	for {
		c, err := listen.Next(ln)
		if err != nil {
			return
		}
		m.Accept(c)
	}
}

// Accept runs a session another host opened.
func (m *Manager) Accept(c io.ReadWriteCloser) {
	s := newSession(c, c, func() { c.Close() }, false)
	go m.worker(s)
	go s.run(m.handle)
	go func() {
		t := time.NewTimer(m.o.HelloTimeout)
		defer t.Stop()
		select {
		case <-s.done:
		case <-t.C:
			if !s.hello.Load() {
				s.close(errors.New("no hello"))
			}
		}
	}()
}

// handle is the read loop's dispatch: hello and ping at once, everything
// else to the session's worker, in order.
func (m *Manager) handle(s *session, msg *wire.Message) {
	if !s.hello.Load() {
		switch {
		case !s.dialed && msg.Method == MethodHello && msg.IsRequest():
			m.onHello(s, msg)
		case msg.IsRequest():
			s.respondErr(msg.ID, &wire.Error{Code: CodeHelloFirst, Message: "hello first"})
		}
		return
	}
	switch msg.Method {
	case MethodPing:
		if msg.IsRequest() {
			s.respond(msg.ID, struct{}{})
		}
		return
	case MethodHello:
		if msg.IsRequest() {
			s.respondErr(msg.ID, &wire.Error{Code: wire.CodeInvalidRequest, Message: "hello was already done on this session"})
		}
		return
	}
	select {
	case s.work <- msg:
	default:
		if msg.IsRequest() {
			s.respondErr(msg.ID, &wire.Error{Code: CodeBusy, Message: "busy: try again"})
		}
	}
}

// onHello answers a dialer's hello (in the read loop).
func (m *Manager) onHello(s *session, msg *wire.Message) {
	var h Hello
	if err := msg.DecodeParams(&h); err != nil {
		s.respondErr(msg.ID, err.(*wire.Error))
		time.AfterFunc(200*time.Millisecond, func() { s.close(err) })
		return
	}
	self := m.o.Self()
	refuse := func(code int, format string, args ...any) {
		e := &wire.Error{Code: code, Message: fmt.Sprintf(format, args...)}
		m.o.Log.Warn("link: refused a hello", "from", h.Name, "error", e.Message)
		s.respondErr(msg.ID, e)
		time.AfterFunc(200*time.Millisecond, func() { s.close(errors.New(e.Message)) })
	}
	switch {
	case h.Proto < MinProto || h.MinProto > Proto:
		refuse(CodeRefused, "link protocol %d–%d isn't supported here (%s speaks %d–%d): run the same agentyard version on both hosts", h.MinProto, h.Proto, self, MinProto, Proto)
		return
	case h.HostID == m.hostID:
		refuse(CodeRefused, "that's this agentyard home: a host can't link to itself")
		return
	}
	p, other := m.dialer(h)
	if other {
		refuse(CodeRefused, "%s knows another computer as %q: add this machine again (Machines, or agentyard host add) and it gives yours a name of its own", self, h.Name)
		return
	}
	if p == nil {
		refuse(CodeUnknownHost, "%s has no host named %q in its mesh.yaml: add `%s: {}` under hosts: there (or set self: on the dialing host to the name %s knows it by)", self, h.Name, h.Name, self)
		return
	}
	s.setPeer(p.name, h.HostID)
	s.hello.Store(true)
	old := m.current(p)
	superseded := old != nil
	if superseded {
		// Before the answer: the dialer closes its old session once it
		// has it, and that mustn't read here as the link going down.
		why := fmt.Errorf("superseded by a newer session with %s", p.name)
		old.replaced.Store(&why)
	}
	if h.Computer != "" {
		m.mu.Lock()
		p.computer = h.Computer
		m.mu.Unlock()
	}
	s.respond(msg.ID, HelloResult{Proto: Proto, HostID: m.hostID, Incarnation: m.incarnation, Name: self, Superseded: superseded, Build: m.o.Build})
	m.register(p, s, h.HostID, h.Incarnation, h.Name, h.Build)
}

// dialer is the host a hello is from: by its computer's id, else by its
// name. other: that name is another computer's here, one with another id or
// one that's linked now. (By name alone the two would throw each other's
// links out in turns: the newest hello wins.)
func (m *Manager) dialer(h Hello) (p *peer, other bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h.Computer != "" {
		for _, p := range m.peers {
			if p.cfg.ID == h.Computer {
				return p, false
			}
		}
	}
	p = m.peers[h.Name]
	if p == nil || h.Computer == "" {
		return p, false
	}
	if p.cfg.ID != "" {
		return p, true
	}
	return p, p.cur != nil && p.computer != "" && p.computer != h.Computer
}

// register makes s the host's current session (the newest hello wins),
// then starts its keepalive and outbox pump and sends our cards.
func (m *Manager) register(p *peer, s *session, hostID, inc, theirName string, b Build) {
	m.mu.Lock()
	if m.over { // it said hello as we stopped: nobody would close it, and the other end took it for a link
		m.mu.Unlock()
		s.close(errStopping)
		return
	}
	old := p.cur
	p.cur, p.since, p.lastErr, p.build = s, time.Now(), "", b
	p.sessions++
	newHome := p.hostID != "" && p.hostID != hostID
	restarted := p.inc != "" && p.inc != inc
	p.hostID, p.inc = hostID, inc
	if newHome {
		p.in, p.inInc, p.inVer = nil, "", 0
	}
	p.sent, p.outVer = nil, 0
	pinned := m.ids[p.name] == hostID
	m.ids[p.name] = hostID
	m.mu.Unlock()
	if old != nil && old != s {
		old.close(fmt.Errorf("superseded by a newer session with %s", p.name))
	}
	dir := "accepted"
	if s.dialed {
		dir = "dialed"
	}
	m.o.Log.Info("link: up with "+p.name, "host", p.name, "direction", dir, "host_id", hostID, "restarted", restarted, "superseded", old != nil, "queued", p.out.len())
	if newHome {
		m.o.Log.Warn("link: "+p.name+" is a different agentyard home than before (its host id changed)", "host", p.name, "host_id", hostID)
	}
	go s.keepalive(m.o.Keepalive, m.o.Misses)
	go p.out.pump(s, m.o.Window)
	go func() {
		if !pinned {
			_ = m.o.Store.pinHost(p.name, hostID)
		}
		m.o.Local.LinkChanged(p.name, true)
		if s.dialed {
			s.tellForwards(func() bool { return m.o.Local.Forwards(p.name) })
		}
		m.sendSnapshot(p, s)
	}()
	go func() {
		<-s.done
		m.unregister(p, s)
	}()
}

func (m *Manager) unregister(p *peer, s *session) {
	m.mu.Lock()
	was := p.cur == s && s.replaced.Load() == nil // a replaced one's successor is on its way (register)
	if was {
		p.cur, p.since = nil, time.Now()
		if err := s.err(); err != nil {
			p.lastErr, p.errAt = "link dropped: "+err.Error(), time.Now()
		}
	}
	m.mu.Unlock()
	if !was {
		return
	}
	cause := ""
	if err := s.err(); err != nil {
		cause = err.Error()
	}
	m.o.Log.Warn("link: down with "+p.name, "host", p.name, "after", time.Since(s.opened).Round(time.Millisecond).String(), "cause", cause, "queued", p.out.len())
	m.o.Local.LinkChanged(p.name, false)
}

// worker runs a session's requests and notifications in order.
func (m *Manager) worker(s *session) {
	for {
		select {
		case <-s.done:
			return
		case msg := <-s.work:
			m.process(s, msg)
		}
	}
}

func (m *Manager) process(s *session, msg *wire.Message) {
	host := s.peerName()
	p := m.peer(host)
	if p == nil {
		if msg.IsRequest() {
			s.respondErr(msg.ID, &wire.Error{Code: CodeUnknownHost, Message: "this host no longer has " + host + " under hosts:"})
		}
		return
	}
	switch msg.Method {
	case MethodCards:
		var c Cards
		if err := msg.DecodeParams(&c); err != nil {
			s.respondErr(msg.ID, err.(*wire.Error))
			return
		}
		m.applySnapshot(p, c)
		s.respond(msg.ID, struct{}{})
	case MethodCardsGet:
		s.respond(msg.ID, m.snapshotFor(p, s))
	case MethodCard:
		var c CardChange
		if msg.DecodeParams(&c) == nil {
			m.applyChange(p, s, c)
		}
	case MethodProgress:
		var pp ProgressParams
		if msg.DecodeParams(&pp) == nil {
			m.o.Local.Progress(host, pp)
		}
	case MethodSteps:
		// Only from a host we dial: its agents are ours. A host that dials
		// us is someone whose agents we only peer with.
		var sp StepParams
		if s.dialed && msg.DecodeParams(&sp) == nil {
			m.o.Local.Step(host, sp)
		}
	case MethodControl:
		if !msg.IsRequest() {
			return
		}
		var cp ControlParams
		if err := msg.DecodeParams(&cp); err != nil {
			s.respondErr(msg.ID, err.(*wire.Error))
			return
		}
		if s.dialed {
			s.respondErr(msg.ID, Refused("%s takes open and shell only from a host that dials in to it (it dialled %s)", m.o.Self(), host))
			return
		}
		m.mu.Lock()
		base := m.ctx
		m.mu.Unlock()
		go func() {
			ctx, cancel := context.WithCancel(base)
			defer cancel()
			go func() {
				select {
				case <-s.done:
					cancel()
				case <-ctx.Done():
				}
			}()
			res, err := m.o.Local.Control(ctx, host, cp)
			if err != nil {
				var we *wire.Error
				if !errors.As(err, &we) {
					we = &wire.Error{Code: wire.CodeToolError, Message: err.Error()}
				}
				s.respondErr(msg.ID, we)
				return
			}
			s.respond(msg.ID, res)
		}()
	case MethodForwards:
		if !msg.IsRequest() {
			return
		}
		var fp ForwardsParams
		if err := msg.DecodeParams(&fp); err != nil {
			s.respondErr(msg.ID, err.(*wire.Error))
			return
		}
		if s.dialed {
			s.respondErr(msg.ID, Refused("%s dials %s, not the other way round", m.o.Self(), host))
			return
		}
		m.o.Local.Forwarding(host, fp.On)
		s.respond(msg.ID, struct{}{})
	case MethodLogin:
		if !msg.IsRequest() {
			return
		}
		var lp LoginParams
		if err := msg.DecodeParams(&lp); err != nil {
			s.respondErr(msg.ID, err.(*wire.Error))
			return
		}
		if !s.dialed {
			s.respondErr(msg.ID, Refused("%s forwards a login only to a host it dials itself, and %s dialled in", m.o.Self(), host))
			return
		}
		m.mu.Lock()
		base := m.ctx
		m.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(base, 30*time.Second)
			defer cancel()
			res, err := m.o.Local.Login(ctx, host, lp)
			if err != nil {
				var we *wire.Error
				if !errors.As(err, &we) {
					we = &wire.Error{Code: wire.CodeToolError, Message: err.Error()}
				}
				s.respondErr(msg.ID, we)
				return
			}
			s.respond(msg.ID, res)
		}()
	case MethodBrowse:
		if !msg.IsRequest() {
			return
		}
		var c wire.BrowseCall
		if err := msg.DecodeParams(&c); err != nil {
			s.respondErr(msg.ID, err.(*wire.Error))
			return
		}
		if !s.dialed {
			s.respondErr(msg.ID, Refused("%s has a browser only for a host it dials itself, and %s dialled in", m.o.Self(), host))
			return
		}
		m.mu.Lock()
		base := m.ctx
		m.mu.Unlock()
		go func() {
			ctx, cancel := context.WithTimeout(base, browseWait)
			defer cancel()
			res, err := m.o.Local.Browse(ctx, host, c)
			if err != nil {
				var we *wire.Error
				if !errors.As(err, &we) {
					we = &wire.Error{Code: wire.CodeToolError, Message: err.Error()}
					if errors.Is(err, ErrNoApp) {
						we.Code = CodeNoApp
					}
				}
				s.respondErr(msg.ID, we)
				return
			}
			s.respond(msg.ID, res)
		}()
	case MethodTask, MethodCancel, MethodReply, MethodKill:
		m.durable(s, host, msg)
	default:
		if msg.IsRequest() {
			s.respondErr(msg.ID, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + msg.Method})
		}
	}
}

// durable answers a task, cancel, reply or kill: from the journal for a
// key already answered (a resend), otherwise from the daemon, journalling
// the answer before it is sent.
func (m *Manager) durable(s *session, host string, msg *wire.Message) {
	if !msg.IsRequest() {
		return
	}
	var k struct {
		Key string `json:"key"`
	}
	if err := msg.DecodeParams(&k); err != nil || k.Key == "" {
		s.respondErr(msg.ID, &wire.Error{Code: wire.CodeInvalidParams, Message: msg.Method + ": a key is required"})
		return
	}
	peerID := s.hostID()
	defer m.claim(peerID + "\x00" + k.Key)()
	res, e, ok, err := m.o.Store.seen(peerID, k.Key)
	if err != nil {
		s.respondErr(msg.ID, &wire.Error{Code: CodeBusy, Message: "journal: " + err.Error()})
		return
	}
	if ok {
		if e != nil {
			s.respondErr(msg.ID, e)
			return
		}
		if msg.Method == MethodTask {
			var ack TaskAck
			if json.Unmarshal(res, &ack) == nil {
				ack.Dup = true
				s.respond(msg.ID, ack)
				return
			}
		}
		s.respond(msg.ID, json.RawMessage(res))
		return
	}
	var result any = struct{}{}
	var cerr error
	switch msg.Method {
	case MethodTask:
		var p TaskParams
		if cerr = msg.DecodeParams(&p); cerr == nil {
			p.Trace.Local = m.toLocal(host, p.Trace)
			var ack TaskAck
			ack, cerr = m.o.Local.Task(host, p)
			result = ack
		}
	case MethodCancel:
		var p CancelParams
		if cerr = msg.DecodeParams(&p); cerr == nil {
			cerr = m.o.Local.Cancel(host, p)
		}
	case MethodReply:
		var p ReplyParams
		if cerr = msg.DecodeParams(&p); cerr == nil {
			cerr = m.o.Local.Reply(host, p)
		}
	case MethodKill:
		var p KillParams
		if cerr = msg.DecodeParams(&p); cerr == nil {
			p.Trace.Local = m.toLocal(host, p.Trace)
			cerr = m.o.Local.Kill(host, p)
		}
	}
	var we *wire.Error
	if cerr != nil {
		if !errors.As(cerr, &we) {
			we = &wire.Error{Code: CodeRefused, Message: cerr.Error()}
		}
		if Retryable(we) {
			s.respondErr(msg.ID, we)
			return
		}
	}
	raw, _ := json.Marshal(result)
	if err := m.o.Store.remember(peerID, k.Key, raw, we); err != nil {
		s.respondErr(msg.ID, &wire.Error{Code: CodeBusy, Message: "journal: " + err.Error()})
		return
	}
	if we != nil {
		s.respondErr(msg.ID, we)
		return
	}
	s.respond(msg.ID, json.RawMessage(raw))
}

// claim waits until no other session is answering key, takes it, and
// returns the release.
func (m *Manager) claim(key string) func() {
	for {
		m.busyMu.Lock()
		wait, held := m.busy[key]
		if !held {
			done := make(chan struct{})
			m.busy[key] = done
			m.busyMu.Unlock()
			return func() {
				m.busyMu.Lock()
				delete(m.busy, key)
				m.busyMu.Unlock()
				close(done)
			}
		}
		m.busyMu.Unlock()
		<-wait
	}
}

// --- sending ---

// errNoHost is a send to a host that isn't under hosts:.
func errNoHost(host string) error {
	return fmt.Errorf("no host %q under hosts: in mesh.yaml", host)
}

// SendTask queues a task for host. It returns once the task is journaled;
// an error means it wasn't queued (unknown host, over the size cap).
func (m *Manager) SendTask(host string, p TaskParams) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p.Key = "task:" + p.TaskID
	p.Trace = m.toWire(p.Trace.Local)
	return pr.out.put(p.Key, MethodTask, p)
}

// SendCancel queues a cancel of a task sent to host.
func (m *Manager) SendCancel(host, taskID, why string) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p := CancelParams{Key: "cancel:" + taskID, TaskID: taskID, Why: why}
	return pr.out.put(p.Key, MethodCancel, p)
}

// SendReply queues how a task host sent ended.
func (m *Manager) SendReply(host string, p ReplyParams) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p.Key = "reply:" + p.TaskID
	return pr.out.put(p.Key, MethodReply, p)
}

// SendKill queues agentyard kill of a trace (this side's form) for host.
func (m *Manager) SendKill(host, trace string) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p := KillParams{Key: "kill:" + randHex(8), Trace: m.toWire(trace)}
	return pr.out.put(p.Key, MethodKill, p)
}

// SendProgress sends a waiting sender's progress, best effort: false when
// the link is down.
func (m *Manager) SendProgress(host string, p ProgressParams) bool {
	pr := m.peer(host)
	if pr == nil {
		return false
	}
	s := m.current(pr)
	return s != nil && s.notify(MethodProgress, p)
}

// SendSteps sends a start step of one of this host's agents to every host
// that dials in (its owner), best effort.
func (m *Manager) SendSteps(p StepParams) {
	m.mu.Lock()
	var to []*session
	for _, pr := range m.peers {
		if s := pr.cur; s != nil && !s.dialed {
			to = append(to, s)
		}
	}
	m.mu.Unlock()
	for _, s := range to {
		s.notify(MethodSteps, p)
	}
}

// Control asks host's daemon to open an agent's session (or a shell) for
// this host's user. It needs a session this side dialled.
func (m *Manager) Control(ctx context.Context, host string, p ControlParams) (json.RawMessage, error) {
	pr := m.peer(host)
	if pr == nil {
		return nil, errNoHost(host)
	}
	s := m.current(pr)
	switch {
	case s == nil:
		m.mu.Lock()
		why := pr.lastErr
		m.mu.Unlock()
		if why != "" {
			why = " (" + why + ")"
		}
		return nil, fmt.Errorf("the link to %s is down%s; agentyard keeps trying to connect", host, why)
	case !s.dialed:
		return nil, fmt.Errorf("%s dialled in to this host, and a host only takes open and shell from the host that dials it: give %s a url under hosts: here", host, host)
	}
	msg, err := s.call(ctx, MethodControl, p)
	if err != nil {
		return nil, err
	}
	if msg.Error != nil {
		return nil, errors.New(msg.Error.Message)
	}
	return msg.Result, nil
}

// Up reports whether host's link is up, and since when (or since when it
// has been down).
func (m *Manager) Up(host string) (bool, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[host]
	if p == nil {
		return false, time.Time{}
	}
	return p.cur != nil, p.since
}

// Status is one link, for agentyard status.
type Status struct {
	Host      string        `json:"host"`
	URL       string        `json:"url,omitempty"`
	Dials     bool          `json:"dials"`
	Up        bool          `json:"up"`
	Since     time.Time     `json:"since"`
	Direction string        `json:"direction,omitempty"` // dialed | accepted
	RTT       time.Duration `json:"rtt_ns,omitempty"`
	Outbox    int           `json:"outbox"`
	Oldest    time.Time     `json:"oldest_queued,omitzero"`
	LastError string        `json:"last_error,omitempty"`
	HostID    string        `json:"host_id,omitempty"`
	Sessions  int           `json:"sessions"`
	Resends   int64         `json:"resends"`
	Build     Build         `json:"build"` // its agentyard, as its last hello said
}

// Status lists every host's link, by name.
func (m *Manager) Status() []Status {
	m.mu.Lock()
	var out []Status
	var outs []*outbox
	for _, p := range m.peers {
		st := Status{Host: p.name, URL: p.cfg.URL, Dials: p.cfg.Dials(), Up: p.cur != nil, Since: p.since,
			HostID: p.hostID, Sessions: p.sessions, Resends: p.out.resends.Load(), Build: p.build}
		if p.cur != nil {
			st.Direction = "accepted"
			if p.cur.dialed {
				st.Direction = "dialed"
			}
			st.RTT = time.Duration(p.cur.rtt.Load())
		} else {
			st.LastError = p.lastErr
		}
		out = append(out, st)
		outs = append(outs, p.out)
	}
	m.mu.Unlock()
	for i, o := range outs {
		out[i].Outbox, out[i].Oldest = o.len(), o.oldest()
	}
	slices.SortFunc(out, func(a, b Status) int { return strings.Compare(a.Host, b.Host) })
	return out
}

// --- cards ---

// CardsChanged says this host's cards may have changed: they're compared
// with what each host was last sent, and the changes go out.
func (m *Manager) CardsChanged() {
	select {
	case m.cardsKick <- struct{}{}:
	default:
	}
}

func (m *Manager) cardsLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.cardsKick:
		}
		time.Sleep(20 * time.Millisecond) // batch a burst of changes
		m.mu.Lock()
		var ps []*peer
		for _, p := range m.peers {
			if p.cur != nil {
				ps = append(ps, p)
			}
		}
		m.mu.Unlock()
		for _, p := range ps {
			m.sendChanges(p)
		}
	}
}

func cardJSON(c Card) string {
	b, _ := json.Marshal(c)
	return string(b)
}

// outCards is what we share with p now, in wire form.
func (m *Manager) outCards(p *peer) []Card {
	s := m.current(p)
	cards := m.o.Local.Cards(p.name, s != nil && !s.dialed)
	for i := range cards {
		c := &cards[i]
		if c.Trace != nil {
			t := m.toWire(c.Trace.Local)
			c.Trace = &t
		}
		if c.Task != nil {
			t := *c.Task
			t.Origin = ""
			if t.OriginHost != "" {
				m.mu.Lock()
				t.Origin = m.ids[t.OriginHost]
				m.mu.Unlock()
				if t.Origin == "" {
					t.Origin = "name:" + t.OriginHost
				}
			}
			t.OriginHost, t.Local = "", ""
			c.Task = &t
		}
	}
	slices.SortFunc(cards, func(a, b Card) int { return strings.Compare(a.Name, b.Name) })
	return cards
}

// snapshotFor is the full set for p, recorded as sent.
func (m *Manager) snapshotFor(p *peer, s *session) Cards {
	cards, agents := m.outCards(p), m.outAgents(s)
	m.mu.Lock()
	defer m.mu.Unlock()
	if p.cur == s {
		p.outVer++
		p.sent = map[string]string{}
		for _, c := range cards {
			p.sent[c.Name] = cardJSON(c)
		}
		p.sentAgents = agents
	}
	return Cards{Incarnation: m.incarnation, Version: p.outVer, Cards: orCards(cards), Agents: agents}
}

// outAgents are the names of our agents for the other end of s, if that is
// this host's own user.
func (m *Manager) outAgents(s *session) []string {
	if s == nil || s.dialed {
		return nil
	}
	names := append([]string{}, m.o.Local.Agents()...)
	slices.Sort(names)
	return names
}

func orCards(c []Card) []Card {
	if c == nil {
		return []Card{}
	}
	return c
}

// sendSnapshot sends p the full set on s (acked; a failure is retried at
// the next change).
func (m *Manager) sendSnapshot(p *peer, s *session) {
	snap := m.snapshotFor(p, s)
	s.callAsync(MethodCards, snap, func(msg *wire.Message, err error) {
		if err != nil || msg.Error != nil {
			m.mu.Lock()
			if p.cur == s {
				p.sent = nil // send it again at the next change
			}
			m.mu.Unlock()
		}
	})
}

// sendChanges sends p the cards that changed, or a snapshot when the set
// itself changed.
func (m *Manager) sendChanges(p *peer) {
	s := m.current(p)
	if s == nil {
		return
	}
	cards, agents := m.outCards(p), m.outAgents(s)
	m.mu.Lock()
	if p.cur != s {
		m.mu.Unlock()
		return
	}
	same := p.sent != nil && len(p.sent) == len(cards) && slices.Equal(p.sentAgents, agents)
	for _, c := range cards {
		if _, ok := p.sent[c.Name]; !ok {
			same = false
		}
	}
	if !same {
		m.mu.Unlock()
		m.sendSnapshot(p, s)
		return
	}
	var changes []CardChange
	for _, c := range cards {
		j := cardJSON(c)
		if p.sent[c.Name] == j {
			continue
		}
		p.outVer++
		p.sent[c.Name] = j
		changes = append(changes, CardChange{Incarnation: m.incarnation, Version: p.outVer, Card: c})
	}
	m.mu.Unlock()
	for _, ch := range changes {
		if !s.notify(MethodCard, ch) {
			// Dropped: the receiver sees a version gap at the next change
			// and asks for a snapshot.
			break
		}
	}
}

// inCards is p's cards in this side's form, by name. Callers hold mu.
func (m *Manager) inCards(p *peer) []Card {
	var out []Card
	for _, c := range p.in {
		out = append(out, m.localCard(p.name, c))
	}
	slices.SortFunc(out, func(a, b Card) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// localCard fills in this side's forms of a card's trace and task. Callers
// hold mu.
func (m *Manager) localCard(host string, c Card) Card {
	if c.Trace != nil {
		t := *c.Trace
		t.Local = m.toLocalLocked(host, t)
		c.Trace = &t
	}
	if c.Task != nil {
		t := *c.Task
		if t.Origin == m.hostID && t.OriginID != "" {
			t.Local = t.OriginID // our own task
		} else {
			t.Local = t.ID + "@" + host
		}
		c.Task = &t
	}
	return c
}

func (m *Manager) applySnapshot(p *peer, c Cards) {
	m.mu.Lock()
	p.inInc, p.inVer = c.Incarnation, c.Version
	p.in = map[string]Card{}
	for _, card := range c.Cards {
		p.in[card.Name] = card
	}
	cards := m.inCards(p)
	dialed := p.cur != nil && p.cur.dialed
	m.mu.Unlock()
	m.o.Local.PeerCards(p.name, cards)
	if !dialed {
		return
	}
	names, all := c.Agents, c.Agents != nil
	if !all {
		for _, card := range c.Cards {
			if card.Kind == string(spec.KindProject) {
				names = append(names, card.Name)
			}
		}
	}
	m.o.Local.PeerAgents(p.name, names, all)
}

func (m *Manager) applyChange(p *peer, s *session, c CardChange) {
	m.mu.Lock()
	switch {
	case c.Incarnation == p.inInc && c.Version <= p.inVer:
		m.mu.Unlock()
		return // old news
	case c.Incarnation != p.inInc || c.Version != p.inVer+1:
		// A gap, or the host restarted: ask for the whole set.
		if p.snapping {
			m.mu.Unlock()
			return
		}
		p.snapping = true
		m.mu.Unlock()
		go func() {
			defer func() { m.mu.Lock(); p.snapping = false; m.mu.Unlock() }()
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			msg, err := s.call(ctx, MethodCardsGet, struct{}{})
			if err != nil || msg.Error != nil {
				return
			}
			var snap Cards
			if msg.DecodeResult(&snap) == nil {
				m.applySnapshot(p, snap)
			}
		}()
		return
	}
	p.inVer = c.Version
	if p.in == nil {
		p.in = map[string]Card{}
	}
	p.in[c.Card.Name] = c.Card
	cards := m.inCards(p)
	m.mu.Unlock()
	m.o.Local.PeerCards(p.name, cards)
}

// --- traces ---

// toWire turns this side's trace (tr-3, or tr-3@devbox for one made on
// devbox) into its id where it was made.
func (m *Manager) toWire(local string) Trace {
	if i := strings.LastIndexByte(local, '@'); i > 0 {
		name := local[i+1:]
		m.mu.Lock()
		id := m.ids[name]
		m.mu.Unlock()
		if id == "" {
			id = "name:" + name
		}
		return Trace{ID: local[:i], Origin: id}
	}
	return Trace{ID: local, Origin: m.hostID}
}

func (m *Manager) toLocal(from string, t Trace) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.toLocalLocked(from, t)
}

// toLocalLocked is a trace's form on this side: its bare id when it was
// made here, id@host when made on a host we know, and id@from (the host
// it came through) otherwise. Callers hold mu.
func (m *Manager) toLocalLocked(from string, t Trace) string {
	if t.ID == "" {
		return ""
	}
	if t.Origin == m.hostID {
		return t.ID
	}
	for name, id := range m.ids {
		if id == t.Origin && m.peers[name] != nil {
			return t.ID + "@" + name
		}
	}
	return t.ID + "@" + from
}

// ErrAway: no machine that could forward a login is linked now.
var ErrAway = errors.New("no machine you work on is linked to this one now")

// Login asks the hosts that dialled this one, in turn, for a login
// (LoginParams), or only the one named: the first that answers wins, and is
// returned with it. It's how a machine with no login of its own uses the
// one of the machine you work on. With none linked, or one lost while it
// was asked, the error is ErrAway.
func (m *Manager) Login(ctx context.Context, only string, lp LoginParams) (LoginResult, string, error) {
	lp.Any = true
	m.mu.Lock()
	var cands []*session
	var names []string
	for _, name := range slices.Sorted(maps.Keys(m.peers)) {
		if s := m.peers[name].cur; s != nil && !s.dialed && (only == "" || only == name) {
			cands, names = append(cands, s), append(names, name)
		}
	}
	m.mu.Unlock()
	if len(cands) == 0 {
		return LoginResult{}, "", ErrAway
	}
	var errs []string
	away := false
	for i, s := range cands {
		msg, err := s.call(ctx, MethodLogin, lp)
		switch {
		case err != nil:
			away = true
			errs = append(errs, names[i]+": "+err.Error())
		case msg.Error != nil:
			errs = append(errs, names[i]+": "+msg.Error.Message)
		default:
			var r LoginResult
			if err := json.Unmarshal(msg.Result, &r); err != nil || r.AccessToken == "" && !lp.List {
				errs = append(errs, names[i]+": an empty answer")
				continue
			}
			return r, names[i], nil
		}
	}
	if away {
		return LoginResult{}, "", fmt.Errorf("%w (%s)", ErrAway, strings.Join(errs, "; "))
	}
	return LoginResult{}, "", errors.New(strings.Join(errs, "; "))
}

// browseWait is how long the app of a dialer may take over a call.
const browseWait = 100 * time.Second

// ErrNoApp: no app with a browser is open where it was looked for.
var ErrNoApp = errors.New("no agentyard app with a browser is open")

// Browse asks the hosts that dialled this one, first the one named, to have
// their app do an agent's browser tool: the one that has an app open does it,
// and is returned with the answer. Without any the error is ErrNoApp.
func (m *Manager) Browse(ctx context.Context, first string, c wire.BrowseCall) (wire.BrowseAnswer, string, error) {
	m.mu.Lock()
	in := map[string]*session{}
	for name, p := range m.peers {
		if s := p.cur; s != nil && !s.dialed {
			in[name] = s
		}
	}
	m.mu.Unlock()
	names := slices.Sorted(maps.Keys(in))
	slices.SortStableFunc(names, func(x, y string) int {
		switch first {
		case x:
			return -1
		case y:
			return 1
		}
		return 0
	})
	for _, name := range names {
		msg, err := in[name].call(ctx, MethodBrowse, c)
		if err != nil { // it may have done it
			return wire.BrowseAnswer{}, "", fmt.Errorf("the link to the user's computer went down: %w", err)
		}
		if msg.Error != nil {
			if msg.Error.Code == CodeNoApp || msg.Error.Code == wire.CodeMethodNotFound {
				continue
			}
			return wire.BrowseAnswer{}, "", errors.New(msg.Error.Message)
		}
		var a wire.BrowseAnswer
		if err := json.Unmarshal(msg.Result, &a); err != nil {
			return a, "", err
		}
		return a, name, nil
	}
	return wire.BrowseAnswer{}, "", ErrNoApp
}

// ForwardsChanged tells the hosts this one dials whether it forwards its
// logins to them.
func (m *Manager) ForwardsChanged() {
	m.mu.Lock()
	to := map[string]*session{}
	for name, p := range m.peers {
		if s := p.cur; s != nil && s.dialed {
			to[name] = s
		}
	}
	m.mu.Unlock()
	for name, s := range to {
		go s.tellForwards(func() bool { return m.o.Local.Forwards(name) })
	}
}

// tellForwards tells the host at the other end whether we forward our logins
// to it, and waits a moment for it to have acted on it. One from before
// this doesn't know the question, and keeps what it has. It says one at a
// time, and what holds as it says it: said at once, as a link comes up and
// the setting changes, the older answer could arrive last, and stay.
func (s *session) tellForwards(on func() bool) {
	s.telling.Lock()
	defer s.telling.Unlock()
	now := on()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.call(ctx, MethodForwards, ForwardsParams{On: now})
}
