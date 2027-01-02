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
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/wire"
)

// Local is the daemon, as the link sees it. Every name passed is a host's
// name in this daemon's mesh.yaml; agent names in the params are local to
// whoever sent them (the daemon adds @host to a sender). Traces arrive
// with Local filled in: this side's form of the id.
//
// Task, Cancel, Reply and Kill answer kept messages: a *wire.Error is sent
// back as is (the message comes again when Retryable says so; every other
// error is final). They run one at a time for each host, in arrival order.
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
	// Account does what an agent of host's may with an account of this
	// machine. owner: host dialled in as this machine's user, and may ask for
	// an agent of another of their machines too.
	Account(ctx context.Context, host string, owner bool, c connectors.FarCall) (connectors.FarAnswer, error)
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
	// every snapshot. all is false for one that doesn't say: those are the
	// ones it shares.
	Agents() []string
	PeerAgents(host string, names []string, all bool)
	// LinkChanged says a host's link came up or went down.
	LinkChanged(host string, up bool)
	// Acked is a kept message's answer; Failed is one the host refused for
	// good, or that was lost here (it has left the queue).
	Acked(host, method string, params, result json.RawMessage)
	Failed(host, method string, params json.RawMessage, e *wire.Error)
}

// Options configure a Manager. Zero durations take the defaults.
type Options struct {
	Self  func() string        // this host's name in the mesh (self:)
	ID    func() string        // this computer's id (config.ID); nil or "": not said
	Hosts func() []config.Host // hosts: as mesh.yaml says now
	Store *Store
	Bus   *bus.Bus // where messages are kept and pass; closed after Run has returned
	Local Local
	Log   *slog.Logger
	Dial  DialFunc // default SSH
	Build Build    // this daemon's, sent in hellos

	Keepalive    time.Duration // ping interval (1 s)
	Misses       int           // dead after Keepalive × Misses with no byte (3)
	Window       int           // kept messages on their way at once, per host (256)
	BackoffBase  time.Duration // reconnect backoff (100 ms, doubling)
	BackoffMax   time.Duration // and its cap (30 s)
	HelloTimeout time.Duration // a dial's opening (20 s)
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
// sessions the other hosts open, and the messages kept for each.
type Manager struct {
	o         Options
	hostID    string
	nc        *nats.Conn // to our own message server
	cardsKick chan struct{}
	opening   sync.Mutex // one hello at a time

	mu    sync.Mutex
	over  bool           // Run ended: no session starts any more
	busy  sync.WaitGroup // what's at Local
	peers map[string]*peer
	ids   map[string]string // host name → host id, as last seen
	// doing is held for a host id while one of its kept messages is at Local.
	doing map[string]*sync.Mutex
	// leaving are the queues, by host name, of hosts just removed from
	// mesh.yaml, each closed once nothing is done with it any more.
	leaving map[string]chan struct{}
	// strangers are the connections that haven't said hello.
	strangers map[io.Closer]bool
}

// peer is one host. Guarded by Manager.mu, where nothing else is said.
type peer struct {
	name     string
	cfg      config.Host
	out      *outgoing
	cur      *session // the one that's up
	next     *session // one that said hello, and isn't up yet
	since    time.Time
	hostID   string
	computer string // its id, from the last hello it said one in
	build    Build
	lastErr  string
	sessions int
	stop     context.CancelFunc // its dial loop; nil when it doesn't dial
	wake     chan struct{}

	// Of two that dial each other only one's link stays, and still each may
	// ask the other for what a dialer may: of the host with this id we know
	// that we reached it by dialling, and it us.
	reachedID, dialsInID string

	in map[string]Card // the host's cards

	telling sync.Mutex // told
	told    bool       // Local knows the link as up

	cards      sync.Mutex // one change at a time goes out, and these are as last sent on sentOn
	sentOn     *session
	sent       map[string]string
	sentAgents []string
}

// live is its session, or the one about to be it.
func (p *peer) live() *session { return cmp.Or(p.cur, p.next) }

// New makes a Manager; Run and Serve start it.
func New(o Options) (*Manager, error) {
	o.defaults()
	if o.Store == nil || o.Local == nil || o.Bus == nil {
		return nil, errors.New("link: Store, Bus and Local are required")
	}
	id, err := o.Store.HostID()
	if err != nil {
		return nil, fmt.Errorf("link: host id: %w", err)
	}
	ids, err := o.Store.hostIDs()
	if err != nil {
		return nil, fmt.Errorf("link: hosts: %w", err)
	}
	nc, err := o.Bus.Connect(id)
	if err != nil {
		return nil, fmt.Errorf("link: %w", err)
	}
	return &Manager{o: o, hostID: id, nc: nc, peers: map[string]*peer{}, ids: ids, doing: map[string]*sync.Mutex{}, leaving: map[string]chan struct{}{}, strangers: map[io.Closer]bool{}, cardsKick: make(chan struct{}, 1)}, nil
}

// HostID is this home's host id.
func (m *Manager) HostID() string { return m.hostID }

// Run keeps the links up until ctx ends: it follows hosts: (a new host
// gets a dial loop and a queue, a removed one is let go) and sends card
// changes. When it returns, the links are closed.
func (m *Manager) Run(ctx context.Context) {
	m.sync(ctx)
	go m.cardsLoop(ctx)
	t := time.NewTicker(m.o.SyncEvery)
	defer t.Stop()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-t.C:
			m.sync(ctx)
		}
	}
	m.mu.Lock()
	m.over = true
	peers := slices.Collect(maps.Values(m.peers))
	for c := range m.strangers {
		c.Close()
	}
	m.mu.Unlock()
	for _, p := range peers {
		m.hangUp(p, errStopping)
	}
	// What's being done is done to its end, or it would be done again.
	done := make(chan struct{})
	go func() { m.busy.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(stopWait):
		m.o.Log.Warn("link: stopped while a message was still being handled")
	}
	for _, p := range peers {
		p.out.stop()
	}
	m.nc.Close()
}

// stopWait is how long Run waits at its end for what has begun.
const stopWait = 10 * time.Second

// dialled is whether this host dials the one at the other end of s, a
// session of p, be s its dialling; dialsIn the other way round. Callers hold
// Manager.mu.
func (p *peer) dialled(s *session) bool { return s.dialed || p.reachedID == s.id }
func (p *peer) dialsIn(s *session) bool { return !s.dialed || p.dialsInID == s.id }

func (m *Manager) weDial(p *peer, s *session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p.dialled(s)
}

func (m *Manager) theyDial(p *peer, s *session) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p.dialsIn(s)
}

// reached is that the host with id answered our dialling, and dialledIn that
// it dialled us. What each is then to know of the other is sent.
func (m *Manager) reached(p *peer, id string) {
	m.mu.Lock()
	p.reachedID = id
	s := p.cur
	m.mu.Unlock()
	if s != nil {
		go s.tellForwards(func() bool { return m.o.Local.Forwards(p.name) })
	}
}

func (m *Manager) dialledIn(p *peer, id string) {
	m.mu.Lock()
	p.dialsInID = id
	m.mu.Unlock()
	m.CardsChanged()
}

// hangUp closes p's sessions.
func (m *Manager) hangUp(p *peer, why error) {
	m.mu.Lock()
	cur, next := p.cur, p.next
	m.mu.Unlock()
	for _, s := range []*session{cur, next} {
		if s != nil {
			s.close(why)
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
			s, gone := p.cur, make(chan struct{})
			m.leaving[name] = gone
			go func() {
				defer close(gone)
				if s != nil && m.weDial(p, s) { // what it has of our logins goes with it
					s.tellForwards(func() bool { return false })
				}
				m.hangUp(p, fmt.Errorf("%s was removed from hosts:", name))
				p.out.stop()
			}()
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
		out := newOutgoing(m.o.Bus, name, m.o.Window, m.o.Log)
		out.acked = func(method string, params, result json.RawMessage) { m.o.Local.Acked(name, method, params, result) }
		out.failed = func(method string, params json.RawMessage, e *wire.Error) { m.o.Local.Failed(name, method, params, e) }
		p := &peer{name: name, cfg: h, out: out, wake: make(chan struct{}, 1), since: time.Now()}
		m.peers[name] = p
		out.start()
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

func (m *Manager) doingFor(id string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.doing[id] == nil {
		m.doing[id] = &sync.Mutex{}
	}
	return m.doing[id]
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

func (m *Manager) live(p *peer) *session {
	m.mu.Lock()
	defer m.mu.Unlock()
	return p.live()
}

// dialLoop keeps a link to the host up: dial when no session (from either
// side) is up, the first retry after a drop at once, then backing off. One
// that the host dialled is dialled once as well (hello.Linked).
func (m *Manager) dialLoop(ctx context.Context, p *peer) {
	attempt := 0
	var shown *session // the last one on which it was seen to
	shows := 0
	for {
		if s := m.current(p); s != nil && s != shown && !m.weDial(p, s) {
			// The host may not have taken the link for up yet, and then says to
			// dial again. One that can't be dialled isn't tried for ever.
			_, err := m.dialOnce(ctx, p)
			if shows++; err == nil || errors.Is(err, errLinked) || shows >= maxShows {
				shown, shows = s, 0
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-s.ctx.Done():
			case <-time.After(backoff(shows, m.o.BackoffBase, m.o.BackoffMax)):
			}
			continue
		}
		if s := m.live(p); s != nil {
			ready := s.ready // it's about to be up: then it's seen to, above
			if m.current(p) == s {
				ready = nil
			}
			select {
			case <-ctx.Done():
				return
			case <-ready:
				continue
			case <-s.ctx.Done():
			}
			m.ended(p, s)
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
		if m.live(p) != nil {
			continue // the host linked to us meanwhile
		}
		up, err := m.dialOnce(ctx, p)
		switch {
		case err != nil:
			if !errors.Is(err, errLinked) {
				m.setErr(p, err)
			}
			attempt++
		case up < 2*time.Second:
			attempt = max(attempt, 0) + 1 // up and straight down again: back off anyway
		default:
			attempt = 0
		}
	}
}

// maxShows is how often a host that dialled us is dialled while that link is
// up.
const maxShows = 5

func (m *Manager) setErr(p *peer, err error) {
	m.mu.Lock()
	changed := p.lastErr != err.Error()
	p.lastErr = err.Error()
	m.mu.Unlock()
	if changed {
		m.o.Log.Warn("link: can't reach "+p.name, "host", p.name, "error", err.Error())
	}
}

// register makes s its host's session, which ends the one it had (the
// newest wins), and sends on it what waits.
func (m *Manager) register(p *peer, s *session) error {
	m.mu.Lock()
	old := p.cur
	if !s.dialed {
		p.dialsInID = s.id
	}
	switch {
	case m.over:
		m.mu.Unlock()
		return &wire.Error{Code: CodeBusy, Message: errStopping.Error()}
	case m.peers[p.name] != p:
		m.mu.Unlock()
		return m.noLonger(s)
	case s.ctx.Err() != nil:
		m.mu.Unlock()
		return ErrClosed
	case old != nil && old.ctx.Err() == nil && old.dialed != s.dialed && old.id == s.id && s.dialed != (m.hostID < s.id):
		// The two dialled each other at the same time. Both keep the link
		// of the one with the smaller id.
		m.mu.Unlock()
		return &wire.Error{Code: codeLinked, Message: errLinked.Error()}
	}
	p.cur, p.since, p.lastErr, p.build = s, time.Now(), "", s.build
	if p.next == s {
		p.next = nil
	}
	p.sessions++
	newHome := p.hostID != "" && p.hostID != s.id
	p.hostID = s.id
	if newHome {
		p.in = nil
	}
	pinned := m.ids[p.name] == s.id
	m.ids[p.name] = s.id
	m.mu.Unlock()
	if old != nil {
		old.close(fmt.Errorf("superseded by a newer session with %s", p.name))
	}
	dir := "accepted"
	if s.dialed {
		dir = "dialed"
	}
	waiting, _, _ := p.out.waiting()
	m.o.Log.Info("link: up with "+p.name, "host", p.name, "direction", dir, "host_id", s.id, "superseded", old != nil, "queued", waiting)
	if newHome {
		m.o.Log.Warn("link: "+p.name+" is a different agentyard home than before (its host id changed)", "host", p.name, "host_id", s.id)
	}
	context.AfterFunc(s.ctx, func() { m.ended(p, s) })
	close(s.ready)
	p.out.on(s)
	go s.keepalive(m.o.Keepalive, m.o.Misses)
	go func() {
		if !pinned {
			_ = m.o.Store.pinHost(p.name, s.id)
		}
		m.settle(p)
		if m.weDial(p, s) {
			s.tellForwards(func() bool { return m.o.Local.Forwards(p.name) })
		}
		m.sendCards(p)
		m.adopt(p, s)
	}()
	return nil
}

// adopt takes over what was kept for p under another name, which mesh.yaml
// had for it before.
func (m *Manager) adopt(p *peer, s *session) {
	for _, name := range m.o.Bus.Queues() {
		m.mu.Lock()
		// p itself may have been renamed by now: then name can be its own, and
		// what's kept for it is for who has its new name.
		was := m.ids[name] == s.id && m.peers[name] == nil && m.peers[p.name] == p && !m.over
		gone := m.leaving[name]
		m.mu.Unlock()
		if !was {
			continue
		}
		if gone != nil {
			<-gone // what's answered is off it then
		}
		q := m.o.Bus.Queue(name)
		list, err := q.List()
		for _, k := range list {
			var params json.RawMessage
			if params, err = q.Get(k.Seq); err == nil && params != nil {
				err = p.out.put(k.Header[hdrKey], k.What, k.Header[hdrTask], k.Header[hdrTrace], params)
			}
			if err != nil {
				break
			}
		}
		if err == nil { // else at the next link
			err = q.Delete()
		}
		m.o.Log.Info("link: what was kept for "+name+" goes to "+p.name, "host", p.name, "messages", len(list), "error", err)
	}
}

// ended lets go of a session that has ended.
func (m *Manager) ended(p *peer, s *session) {
	p.out.off(s)
	m.mu.Lock()
	was := p.cur == s
	if was {
		p.cur = nil
		p.lastErr = "link dropped: " + s.why().Error()
	}
	if p.next == s {
		p.next = nil
	}
	down := was && p.next == nil
	m.mu.Unlock()
	if down {
		waiting, _, _ := p.out.waiting()
		m.o.Log.Warn("link: down with "+p.name, "host", p.name, "after", time.Since(s.opened).Round(time.Millisecond).String(), "cause", s.why().Error(), "queued", waiting)
	}
	m.settle(p)
}

// settle tells Local whether the link is up, if it thinks otherwise. A
// newer session that's about to take over isn't the link going down.
func (m *Manager) settle(p *peer) {
	p.telling.Lock()
	defer p.telling.Unlock()
	m.mu.Lock()
	up := p.cur != nil || p.told && p.next != nil
	changed := up != p.told
	if p.told = up; changed && !up {
		p.since = time.Now()
	}
	m.mu.Unlock()
	if changed {
		m.o.Local.LinkChanged(p.name, up)
	}
}

// --- sending ---

// errNoHost is a send to a host that isn't under hosts:.
func errNoHost(host string) error {
	return fmt.Errorf("no host %q under hosts: in mesh.yaml", host)
}

// SendTask queues a task for host. It returns once the task is on the disk;
// an error means it wasn't queued: an unknown host, one over the size cap or
// with too much waiting for it already (bus.ErrFull), or a disk that can't
// be written.
func (m *Manager) SendTask(host string, p TaskParams) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p.Key = "task:" + p.TaskID
	p.Trace = m.toWire(p.Trace.Local)
	return pr.out.put(p.Key, MethodTask, p.TaskID, p.Trace.Origin+" "+p.Trace.ID, p)
}

// SendCancel queues a cancel of a task sent to host.
func (m *Manager) SendCancel(host, taskID, why string) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p := CancelParams{Key: "cancel:" + taskID, TaskID: taskID, Why: why}
	return pr.out.put(p.Key, MethodCancel, taskID, "", p)
}

// SendReply queues how a task host sent ended.
func (m *Manager) SendReply(host string, p ReplyParams) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p.Key = "reply:" + p.TaskID
	return pr.out.put(p.Key, MethodReply, p.TaskID, "", p)
}

// SendKill queues agentyard kill of a trace (this side's form) for host.
func (m *Manager) SendKill(host, trace string) error {
	pr := m.peer(host)
	if pr == nil {
		return errNoHost(host)
	}
	p := KillParams{Key: "kill:" + randHex(8), Trace: m.toWire(trace)}
	return pr.out.put(p.Key, MethodKill, "", p.Trace.Origin+" "+p.Trace.ID, p)
}

// SendProgress sends a waiting sender's progress, best effort: false when
// the link is down.
func (m *Manager) SendProgress(host string, p ProgressParams) bool {
	pr := m.peer(host)
	if pr == nil {
		return false
	}
	s := m.current(pr)
	return s != nil && s.tell(methodProgress, p)
}

// SendSteps sends a start step of one of this host's agents to every host
// that dials in (its owner), best effort.
func (m *Manager) SendSteps(p StepParams) {
	m.mu.Lock()
	var to []*session
	for _, pr := range m.peers {
		if s := pr.cur; s != nil && pr.dialsIn(s) {
			to = append(to, s)
		}
	}
	m.mu.Unlock()
	for _, s := range to {
		s.tell(methodSteps, p)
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
	case !m.weDial(pr, s):
		return nil, fmt.Errorf("%s dialled in to this host, and a host only takes open and shell from the host that dials it: give %s a url under hosts: here", host, host)
	}
	res, err := s.call(ctx, methodControl, p)
	if we, ok := errors.AsType[*wire.Error](err); ok {
		err = errors.New(we.Message)
	}
	return res, err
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
	return p.cur != nil || p.told && p.next != nil, p.since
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
	var outs []*outgoing
	for _, p := range m.peers {
		st := Status{Host: p.name, URL: p.cfg.URL, Dials: p.cfg.Dials(), Up: p.cur != nil, Since: p.since,
			HostID: p.hostID, Sessions: p.sessions, Build: p.build}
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
		out[i].Outbox, out[i].Oldest, out[i].Resends = o.waiting()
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
			m.sendCards(p)
		}
	}
}

// outCards is what we share with p now, in wire form.
func (m *Manager) outCards(p *peer, owner bool) []Card {
	cards := m.o.Local.Cards(p.name, owner)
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

// outAgents are the names of our agents for a host that's this host's own
// user.
func (m *Manager) outAgents(owner bool) []string {
	if !owner {
		return nil
	}
	names := append([]string{}, m.o.Local.Agents()...)
	slices.Sort(names)
	return names
}

// sendCards sends p the cards that changed since it was last sent them on
// this session, or all of them when that's new or the set itself changed.
func (m *Manager) sendCards(p *peer) {
	p.cards.Lock()
	defer p.cards.Unlock()
	s := m.current(p)
	if s == nil {
		return
	}
	owner := m.theyDial(p, s)
	cards, agents := m.outCards(p, owner), m.outAgents(owner)
	now := map[string]string{}
	same := p.sentOn == s && slices.Equal(p.sentAgents, agents) && len(p.sent) == len(cards)
	for _, c := range cards {
		now[c.Name] = string(asJSON(c))
		_, had := p.sent[c.Name]
		same = same && had
	}
	if !same {
		s.tell(methodCards, cardSet{Cards: cards, Agents: agents})
	} else {
		for _, c := range cards {
			if p.sent[c.Name] != now[c.Name] {
				s.tell(methodCard, c)
			}
		}
	}
	p.sentOn, p.sent, p.sentAgents = s, now, agents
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

func (m *Manager) takeCards(p *peer, s *session, c cardSet) {
	m.mu.Lock()
	p.in = map[string]Card{}
	for _, card := range c.Cards {
		p.in[card.Name] = card
	}
	cards := m.inCards(p)
	dials := p.cfg.Dials()
	m.mu.Unlock()
	m.o.Local.PeerCards(p.name, cards)
	// One that links in says them once it knows that we dial it too.
	if !s.dialed && (!dials || c.Agents == nil) {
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

func (m *Manager) takeCard(p *peer, c Card) {
	m.mu.Lock()
	if p.in == nil {
		p.in = map[string]Card{}
	}
	p.in[c.Name] = c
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
		if p := m.peers[name]; p.cur != nil && p.dialsIn(p.cur) && (only == "" || only == name) {
			cands, names = append(cands, p.cur), append(names, name)
		}
	}
	m.mu.Unlock()
	if len(cands) == 0 {
		return LoginResult{}, "", ErrAway
	}
	var errs []string
	away := false
	for i, s := range cands {
		res, err := s.call(ctx, methodLogin, lp)
		we, refused := errors.AsType[*wire.Error](err)
		switch {
		case refused:
			errs = append(errs, names[i]+": "+we.Message)
		case err != nil:
			away = true
			errs = append(errs, names[i]+": "+err.Error())
		default:
			var r LoginResult
			if err := json.Unmarshal(res, &r); err != nil || r.AccessToken == "" && !lp.List {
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

// browseWait is how long the app of a dialer may take over a call, and
// controlWait an agent to open.
const (
	browseWait  = 100 * time.Second
	controlWait = time.Hour
	accountWait = 3 * time.Minute // longer than a tool may run
)

// Account asks host, whichever of the two dialled, what an agent of this
// machine may do with an account there, or has it do that.
func (m *Manager) Account(ctx context.Context, host string, c connectors.FarCall) (a connectors.FarAnswer, err error) {
	p := m.peer(host)
	if p == nil {
		return a, errNoHost(host)
	}
	s := m.current(p)
	if s == nil {
		return a, ErrAway
	}
	ctx, cancel := context.WithTimeout(ctx, accountWait)
	defer cancel()
	res, err := s.call(ctx, methodAccount, c)
	if err != nil {
		return a, err
	}
	return a, json.Unmarshal(res, &a)
}

// ErrNoApp: no app with a browser is open where it was looked for.
var ErrNoApp = errors.New("no agentyard app with a browser is open")

// Browse asks the hosts that dialled this one, first the one named, to have
// their app do an agent's browser tool: the one that has an app open does it,
// and is returned with the answer. Without any the error is ErrNoApp.
func (m *Manager) Browse(ctx context.Context, first string, c wire.BrowseCall) (wire.BrowseAnswer, string, error) {
	m.mu.Lock()
	in := map[string]*session{}
	for name, p := range m.peers {
		if s := p.cur; s != nil && p.dialsIn(s) {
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
		res, err := in[name].call(ctx, methodBrowse, c)
		if we, ok := errors.AsType[*wire.Error](err); ok {
			if we.Code == CodeNoApp {
				continue
			}
			return wire.BrowseAnswer{}, "", errors.New(we.Message)
		}
		if err != nil { // it may have done it
			return wire.BrowseAnswer{}, "", fmt.Errorf("the link to the user's computer went down: %w", err)
		}
		var a wire.BrowseAnswer
		if err := json.Unmarshal(res, &a); err != nil {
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
		if s := p.cur; s != nil && p.dialled(s) {
			to[name] = s
		}
	}
	m.mu.Unlock()
	for name, s := range to {
		go s.tellForwards(func() bool { return m.o.Local.Forwards(name) })
	}
}

// tellForwards tells the host at the other end whether we forward our logins
// to it, and waits a moment for it to have acted on it. It says one at a
// time, and what holds as it says it: said at once, as a link comes up and
// the setting changes, the older answer could arrive last, and stay.
func (s *session) tellForwards(on func() bool) {
	s.telling.Lock()
	defer s.telling.Unlock()
	now := on()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = s.call(ctx, methodForwards, ForwardsParams{On: now})
}
