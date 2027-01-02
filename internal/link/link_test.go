package link

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/rand/v2"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// fakeLocal is a daemon: it runs each task it's given for a while, then
// replies; it counts how often each task ran and each reply arrived.
type fakeLocal struct {
	app  bool // one with a browser is open here
	name string
	m    *Manager
	work func(id string) time.Duration // how long a task runs (default 0)
	// replyHold, when set, runs at the start of each Reply call.
	replyHold func()

	mu        sync.Mutex
	ran       map[string]int // task key → Task calls
	replies   map[string]int // task id → Reply calls
	replyMsg  map[string]ReplyParams
	cancels   map[string]int
	canceled  map[string]bool // the sender's id → cancelled before it ended
	kills     []string
	progress  []ProgressParams
	steps     []string      // host: agent step status
	noLogin   bool          // Login refuses, and Forwards says no
	slowYes   time.Duration // Forwards takes this long to say yes
	agents    []string      // this host has
	has       []string      // host: what it said it has (PeerAgents)
	asked     int           // how often Forwards was called
	told      []string      // host: what it said of its logins (Forwarding)
	cards     []Card
	owner     map[string]bool // the last Cards call's owner, by host
	peerCards map[string][]Card
	ups       map[string]int
	downs     map[string]int
	failed    []string
	acked     map[string]TaskAck
	nextID    int
	traceSeen []string
}

func newFakeLocal(name string) *fakeLocal {
	return &fakeLocal{name: name, ran: map[string]int{}, replies: map[string]int{}, replyMsg: map[string]ReplyParams{},
		cancels: map[string]int{}, canceled: map[string]bool{}, peerCards: map[string][]Card{}, ups: map[string]int{}, downs: map[string]int{}, acked: map[string]TaskAck{}}
}

func (f *fakeLocal) Task(host string, p TaskParams) (TaskAck, error) {
	if p.To == "nobody" {
		return TaskAck{}, Refused("no agent %q here", p.To)
	}
	f.mu.Lock()
	f.ran[p.Key]++
	f.nextID++
	id := fmt.Sprintf("t-%d", f.nextID)
	f.traceSeen = append(f.traceSeen, p.Trace.Local)
	f.mu.Unlock()
	d := time.Duration(0)
	if f.work != nil {
		d = f.work(p.TaskID)
	}
	time.AfterFunc(d, func() {
		f.mu.Lock()
		status := "completed"
		if f.canceled[p.TaskID] {
			status = "canceled"
		}
		f.mu.Unlock()
		_ = f.m.SendReply(host, ReplyParams{TaskID: p.TaskID, RemoteID: id, Status: status, Summary: "done " + p.Text})
	})
	return TaskAck{TaskID: id, Status: "submitted"}, nil
}

func (f *fakeLocal) Forwards(string) bool {
	f.mu.Lock()
	on, slow := !f.noLogin, f.slowYes
	f.asked++
	f.mu.Unlock()
	if on {
		time.Sleep(slow)
	}
	return on
}

func (f *fakeLocal) Forwarding(host string, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.told = append(f.told, fmt.Sprint(host, " ", on))
}

func (f *fakeLocal) Cancel(host string, p CancelParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels[p.TaskID]++
	f.canceled[p.TaskID] = true
	return nil
}

func (f *fakeLocal) Reply(host string, p ReplyParams) error {
	if f.replyHold != nil {
		f.replyHold()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[p.TaskID]++
	f.replyMsg[p.TaskID] = p
	return nil
}

func (f *fakeLocal) Kill(host string, p KillParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kills = append(f.kills, p.Trace.Local)
	return nil
}

func (f *fakeLocal) Progress(host string, p ProgressParams) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.progress = append(f.progress, p)
}

func (f *fakeLocal) Step(host string, p StepParams) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := host + ": " + p.Agent + " " + p.Step + " " + p.Status
	if p.Bytes != nil {
		s += fmt.Sprintf(" %d/%d", p.Bytes.Done, p.Bytes.Total)
	}
	f.steps = append(f.steps, s)
}

func (f *fakeLocal) Control(ctx context.Context, host string, p ControlParams) (any, error) {
	return map[string]string{"opened": string(p.Params), "for": host}, nil
}

func (f *fakeLocal) Browse(_ context.Context, host string, c wire.BrowseCall) (wire.BrowseAnswer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.app {
		return wire.BrowseAnswer{}, ErrNoApp
	}
	return wire.BrowseAnswer{Text: f.name + " opened " + c.Params.URL + " for " + c.Agent + " of " + host}, nil
}

func (f *fakeLocal) Login(_ context.Context, host string, p LoginParams) (LoginResult, error) {
	if f.noLogin {
		return LoginResult{}, errors.New(f.name + " doesn't forward its Claude login to " + host)
	}
	return LoginResult{AccessToken: "tok-" + f.name + "-for-" + host, ExpiresAt: 42, SubscriptionType: "max"}, nil
}

func (f *fakeLocal) Cards(host string, owner bool) []Card {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.owner == nil {
		f.owner = map[string]bool{}
	}
	f.owner[host] = owner
	return append([]Card(nil), f.cards...)
}

func (f *fakeLocal) PeerCards(host string, cards []Card) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.peerCards[host] = cards
}

func (f *fakeLocal) Agents() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.agents)
}

func (f *fakeLocal) PeerAgents(host string, names []string, all bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.has = append(f.has, fmt.Sprint(host, " ", names, " ", all))
}

func (f *fakeLocal) Account(_ context.Context, host string, owner bool, c connectors.FarCall) (connectors.FarAnswer, error) {
	return connectors.FarAnswer{Text: fmt.Sprint(c.What, " for ", c.Agent, " of ", host, ", owner ", owner)}, nil
}

func (f *fakeLocal) LinkChanged(host string, up bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if up {
		f.ups[host]++
	} else {
		f.downs[host]++
	}
}

func (f *fakeLocal) Acked(host, method string, params, result json.RawMessage) {
	if method != MethodTask {
		return
	}
	var p TaskParams
	var a TaskAck
	json.Unmarshal(params, &p)
	json.Unmarshal(result, &a)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.acked[p.TaskID] = a
}

func (f *fakeLocal) Failed(host, method string, params json.RawMessage, e *wire.Error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failed = append(f.failed, method+": "+e.Message)
}

func (f *fakeLocal) snapshot() (ran, replies map[string]int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ran, replies = map[string]int{}, map[string]int{}
	maps.Copy(ran, f.ran)
	maps.Copy(replies, f.replies)
	return
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "audit.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

// newBus is a home's message server, in dir ("": a new one).
func newBus(t *testing.T, dir string) *bus.Bus {
	t.Helper()
	if dir == "" {
		dir = t.TempDir()
	}
	b, err := bus.Open(filepath.Join(dir, "bus"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

// runs runs m until the test ends, and is done before its bus is closed.
func runs(t *testing.T, m *Manager) {
	ctx, stop := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { m.Run(ctx); close(ended) }()
	t.Cleanup(func() { stop(); <-ended })
}

// home is what a daemon has on its disk.
type home struct {
	db  *sql.DB
	dir string
}

func newHome(t *testing.T) *home { t.Helper(); return &home{openDB(t), t.TempDir()} }

// chaos sits between the two managers: each dial is a pair of in-memory
// pipes it copies between, and a drop either cuts both ends or black-holes
// one or both directions until keepalive notices.
type chaos struct {
	mu    sync.Mutex
	conns []*proxyConn
	dials atomic.Int64
	fail  atomic.Bool // refuse dials
}

type proxyConn struct {
	a, b      net.Conn // a: the dialer's end; b: the acceptor's end
	ai, bi    net.Conn // the proxy's ends
	holeFwd   atomic.Bool
	holeBack  atomic.Bool
	closed    atomic.Bool
	closeOnce sync.Once
}

func (p *proxyConn) cut() {
	p.closeOnce.Do(func() {
		p.closed.Store(true)
		p.a.Close()
		p.b.Close()
		p.ai.Close()
		p.bi.Close()
	})
}

func copyHole(dst, src net.Conn, hole *atomic.Bool) {
	buf := make([]byte, 32<<10)
	for {
		n, err := src.Read(buf)
		if n > 0 && !hole.Load() {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			dst.Close()
			return
		}
	}
}

type pipeConn struct{ net.Conn }

func (pipeConn) Why() string { return "" }

func (c *chaos) dialer(to *Manager) DialFunc {
	return func(ctx context.Context, h config.Host) (Conn, error) {
		c.dials.Add(1)
		if c.fail.Load() {
			return nil, errors.New("connection refused")
		}
		a, ai := net.Pipe()
		bi, b := net.Pipe()
		p := &proxyConn{a: a, b: b, ai: ai, bi: bi}
		go copyHole(bi, ai, &p.holeFwd)
		go copyHole(ai, bi, &p.holeBack)
		c.mu.Lock()
		c.conns = append(c.conns, p)
		c.mu.Unlock()
		to.Accept(b)
		return pipeConn{a}, nil
	}
}

func (c *chaos) drop(r *rand.Rand) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range slices.Backward(c.conns) {

		if p.closed.Load() {
			continue
		}
		switch r.IntN(4) {
		case 0, 1:
			p.cut()
			return "cut"
		case 2:
			p.holeFwd.Store(true)
			p.holeBack.Store(true)
			return "blackhole"
		default:
			p.holeBack.Store(true)
			return "blackhole-return"
		}
	}
	return ""
}

func (c *chaos) cutAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range c.conns {
		p.cut()
	}
}

type pair struct {
	a, b   *Manager
	la, lb *fakeLocal
	ch     *chaos
	cancel context.CancelFunc
	stop   func() // and waits until both have stopped
}

// newPair makes host a (which dials b) and host b, linked through chaos.
func newPair(t *testing.T, a, b *home) *pair {
	t.Helper()
	if a == nil {
		a = newHome(t)
	}
	if b == nil {
		b = newHome(t)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &pair{la: newFakeLocal("a"), lb: newFakeLocal("b"), ch: &chaos{}, cancel: cancel}
	stA, err := OpenStore(a.db)
	if err != nil {
		t.Fatal(err)
	}
	stB, err := OpenStore(b.db)
	if err != nil {
		t.Fatal(err)
	}
	busA, busB := newBus(t, a.dir), newBus(t, b.dir)
	fast := func(o Options) Options {
		o.Keepalive, o.Misses, o.BackoffBase, o.BackoffMax, o.HelloTimeout, o.SyncEvery = 50*time.Millisecond, 3, 10*time.Millisecond, 200*time.Millisecond, 2*time.Second, 100*time.Millisecond
		return o
	}
	p.b, err = New(fast(Options{Self: func() string { return "b" }, Store: stB, Bus: busB, Local: p.lb,
		Build: Build{ID: "bbbbbbbbbbbb", Version: "20261219-dev", Platform: "linux/amd64"},
		Hosts: func() []config.Host { return []config.Host{{Name: "a"}} }}))
	if err != nil {
		t.Fatal(err)
	}
	p.a, err = New(fast(Options{Self: func() string { return "a" }, Store: stA, Bus: busA, Local: p.la, Dial: p.ch.dialer(p.b),
		Hosts: func() []config.Host { return []config.Host{{Name: "b", URL: "ssh://me@b"}} }}))
	if err != nil {
		t.Fatal(err)
	}
	p.la.m, p.lb.m = p.a, p.b
	var ran sync.WaitGroup
	ran.Go(func() { p.b.Run(ctx) })
	ran.Go(func() { p.a.Run(ctx) })
	p.stop = func() { cancel(); ran.Wait(); busA.Close(); busB.Close() }
	t.Cleanup(p.stop)
	return p
}

func waitUntil(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(testkit.Patience(d))
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (p *pair) up(t *testing.T) {
	t.Helper()
	waitUntil(t, 5*time.Second, "the link", func() bool {
		a, _ := p.a.Up("b")
		b, _ := p.b.Up("a")
		return a && b
	})
}

// TestResendWhileAnswering: the link drops while a is still answering
// b's reply, so b resends it on the next session. a must wait for its
// first answer rather than run the reply a second time.
func TestResendWhileAnswering(t *testing.T) {
	p := newPair(t, nil, nil)
	gate := make(chan struct{})
	entered := make(chan struct{}, 4)
	p.la.replyHold = func() { entered <- struct{}{}; <-gate }
	p.up(t)
	if err := p.b.SendReply("a", ReplyParams{TaskID: "t-1", RemoteID: "t-9", Status: "completed", Summary: "done"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the reply never reached a")
	}
	p.ch.cutAll()
	waitUntil(t, 10*time.Second, "b's resend", func() bool { return p.b.Status()[0].Resends > 0 })
	time.Sleep(200 * time.Millisecond) // the resend reaches a and waits, or (the bug) runs
	close(gate)
	waitUntil(t, 10*time.Second, "b's outbox to empty", func() bool { return p.b.Status()[0].Outbox == 0 })
	p.la.mu.Lock()
	n := p.la.replies["t-1"]
	p.la.mu.Unlock()
	if n != 1 {
		t.Fatalf("the reply reached a %d times, want 1", n)
	}
}

// TestChaos sends tasks from a to b while the link is cut or black-holed
// over and over: every task runs once on b, and every reply reaches a
// once (P7's chaos run, in memory).
func TestChaos(t *testing.T) {
	for seed := uint64(1); seed <= 3; seed++ {
		t.Run(fmt.Sprint("seed", seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 7))
			var rmu sync.Mutex
			p := newPair(t, nil, nil)
			p.lb.work = func(string) time.Duration {
				rmu.Lock()
				defer rmu.Unlock()
				return time.Duration(r.IntN(40)) * time.Millisecond
			}
			p.up(t)
			const n = 300
			drops := 0
			stop := make(chan struct{})
			var wg sync.WaitGroup
			wg.Go(func() {
				for {
					rmu.Lock()
					d := time.Duration(40+r.IntN(80)) * time.Millisecond
					rmu.Unlock()
					select {
					case <-stop:
						return
					case <-time.After(d):
					}
					rmu.Lock()
					if p.ch.drop(r) != "" {
						drops++
					}
					rmu.Unlock()
				}
			})
			for i := 1; i <= n; i++ {
				id := fmt.Sprintf("t-%d", i)
				if err := p.a.SendTask("b", TaskParams{TaskID: id, From: "x", To: "y", Text: strings.Repeat("w", i%200), Trace: Trace{Local: "tr-1"}, Hop: 1}); err != nil {
					t.Fatal(err)
				}
				if i%25 == 0 {
					_ = p.a.SendCancel("b", id, "cancelled by x")
				}
				if i%2 == 0 {
					rmu.Lock()
					d := time.Duration(r.IntN(20)) * time.Millisecond
					rmu.Unlock()
					time.Sleep(d)
				}
			}
			// Cancels travel apart from replies: the last reply can land
			// while some are still queued.
			// How long that takes is the machine's: each link lasts but a
			// moment. That it goes on is what's looked at.
			for last, at := -1, time.Now(); ; time.Sleep(5 * time.Millisecond) {
				ran, _ := p.lb.snapshot()
				_, replies := p.la.snapshot()
				p.lb.mu.Lock()
				cancels := len(p.lb.cancels)
				p.lb.mu.Unlock()
				if len(replies) == n && cancels >= n/25 {
					break
				}
				if now := len(ran) + len(replies) + cancels; now != last {
					last, at = now, time.Now()
				}
				if time.Since(at) > 30*time.Second {
					t.Fatalf("nothing more arrives: %d of %d replies, %d of %d cancels, %d ran; a %+v; b %+v", len(replies), n, cancels, n/25, len(ran), p.a.Status(), p.b.Status())
				}
			}
			close(stop)
			wg.Wait()
			ran, _ := p.lb.snapshot()
			_, replies := p.la.snapshot()
			for i := 1; i <= n; i++ {
				id := fmt.Sprintf("t-%d", i)
				if ran["task:"+id] != 1 {
					t.Errorf("%s ran %d times on b", id, ran["task:"+id])
				}
				if replies[id] != 1 {
					t.Errorf("%s's reply reached a %d times", id, replies[id])
				}
			}
			p.lb.mu.Lock()
			for id, c := range p.lb.cancels {
				if c != 1 {
					t.Errorf("cancel %s arrived %d times", id, c)
				}
			}
			cancels := len(p.lb.cancels)
			p.lb.mu.Unlock()
			if cancels != n/25 {
				t.Errorf("%d cancels arrived, want %d", cancels, n/25)
			}
			p.la.mu.Lock()
			if len(p.la.traceSeen) != 0 {
				t.Errorf("a saw tasks: %v", p.la.traceSeen)
			}
			p.la.mu.Unlock()
			p.lb.mu.Lock()
			for _, tr := range p.lb.traceSeen {
				if tr != "tr-1@a" {
					t.Fatalf("b sees the trace as %q, want tr-1@a", tr)
				}
			}
			p.lb.mu.Unlock()
			st := p.a.Status()
			t.Logf("seed %d: %d drops, %d sessions, %d resends by a, outbox %d", seed, drops, st[0].Sessions, st[0].Resends, st[0].Outbox)
			if drops < 8 || st[0].Sessions < 5 {
				t.Errorf("too little chaos: %d drops, %d sessions", drops, st[0].Sessions)
			}
			// As above: it may take long, but it goes on.
			for last, at := -1, time.Now(); ; time.Sleep(5 * time.Millisecond) {
				left := p.a.Status()[0].Outbox + p.b.Status()[0].Outbox
				if left == 0 {
					break
				}
				if left != last {
					last, at = left, time.Now()
				}
				if time.Since(at) > testkit.Patience(30*time.Second) {
					t.Fatalf("the outboxes don't empty: a %+v; b %+v", p.a.Status(), p.b.Status())
				}
			}
		})
	}
}

// TestOutboxSurvivesRestart: tasks queued while the host is unreachable
// are journaled, survive a daemon restart, and go out once it's back.
func TestOutboxSurvivesRestart(t *testing.T) {
	a, b := newHome(t), newHome(t)
	p := newPair(t, a, b)
	p.up(t)
	p.ch.fail.Store(true)
	p.ch.cutAll()
	waitUntil(t, 5*time.Second, "the link down", func() bool { up, _ := p.a.Up("b"); return !up })
	for i := 1; i <= 5; i++ {
		if err := p.a.SendTask("b", TaskParams{TaskID: fmt.Sprintf("t-%d", i), From: "x", To: "y", Text: "hi", Trace: Trace{Local: "tr-1"}}); err != nil {
			t.Fatal(err)
		}
	}
	if st := p.a.Status()[0]; st.Outbox != 5 || st.Up || !strings.Contains(st.LastError, "") {
		t.Fatalf("status while down: %+v", st)
	}
	p.stop()

	// The same homes again.
	q := newPair(t, a, b)
	q.up(t)
	waitUntil(t, 5*time.Second, "the replies", func() bool {
		_, replies := q.la.snapshot()
		return len(replies) == 5
	})
	if ran, _ := q.lb.snapshot(); len(ran) != 5 {
		t.Errorf("b ran %v", ran)
	}
}

func TestRefusalsAndLimits(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	big := strings.Repeat("x", MaxMessage+1)
	var tl *ErrTooLarge
	if err := p.a.SendTask("b", TaskParams{TaskID: "t-big", Text: big}); !errors.As(err, &tl) || !strings.Contains(err.Error(), "16 MiB") {
		t.Errorf("oversized task: %v", err)
	}
	if err := p.a.SendTask("nope", TaskParams{TaskID: "t-1"}); err == nil {
		t.Error("a task for an unknown host was queued")
	}
	// A permanent refusal leaves the outbox and is reported once.
	if err := p.a.SendTask("b", TaskParams{TaskID: "t-2", To: "nobody", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the refusal", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return len(p.la.failed) == 1
	})
	if !strings.Contains(p.la.failed[0], `no agent "nobody"`) || p.a.Status()[0].Outbox != 0 {
		t.Errorf("failed = %v, outbox %d", p.la.failed, p.a.Status()[0].Outbox)
	}
	// The ack carries b's own id.
	if err := p.a.SendTask("b", TaskParams{TaskID: "t-3", To: "y", Text: "hi"}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the ack", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return p.la.acked["t-3"].TaskID != ""
	})
}

func TestUnknownHostRefused(t *testing.T) {
	stA, _ := OpenStore(openDB(t))
	stB, _ := OpenStore(openDB(t))
	lb := newFakeLocal("b")
	b, _ := New(Options{Self: func() string { return "devbox" }, Store: stB, Bus: newBus(t, ""), Local: lb, Hosts: func() []config.Host { return nil }})
	ch := &chaos{}
	la := newFakeLocal("a")
	a, _ := New(Options{Self: func() string { return "mac" }, Store: stA, Bus: newBus(t, ""), Local: la, Dial: ch.dialer(b), BackoffBase: 50 * time.Millisecond,
		Hosts: func() []config.Host { return []config.Host{{Name: "devbox", URL: "ssh://me@devbox"}} }})
	runs(t, b)
	runs(t, a)
	waitUntil(t, 5*time.Second, "the refusal", func() bool {
		st := a.Status()
		return len(st) == 1 && st[0].LastError != ""
	})
	if e := a.Status()[0].LastError; !strings.Contains(e, `devbox has no host named "mac" in its mesh.yaml: add `+"`mac: {}`") {
		t.Errorf("last error = %q", e)
	}
}

func TestCardsAndLinkState(t *testing.T) {
	p := newPair(t, nil, nil)
	p.lb.cards = []Card{{Name: "y", Kind: "project", Harness: "claude", State: "idle"}}
	p.up(t)
	waitUntil(t, 5*time.Second, "b's cards at a", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return len(p.la.peerCards["b"]) == 1
	})
	// A change goes out as a delta.
	p.lb.mu.Lock()
	p.lb.cards = []Card{{Name: "y", Kind: "project", Harness: "claude", State: "working",
		Task: &TaskRef{ID: "t-9", OriginHost: "a", OriginID: "t-4"}, Trace: &Trace{Local: "tr-2@a"}}}
	p.lb.mu.Unlock()
	p.b.CardsChanged()
	waitUntil(t, 5*time.Second, "the change", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		c := p.la.peerCards["b"]
		return len(c) == 1 && c[0].State == "working"
	})
	p.la.mu.Lock()
	c := p.la.peerCards["b"][0]
	p.la.mu.Unlock()
	if c.Task.Local != "t-4" || c.Trace.Local != "tr-2" {
		t.Errorf("a sees task %q trace %q; want its own t-4 and tr-2", c.Task.Local, c.Trace.Local)
	}
	// a dialled b over ssh as b's user: b shares as with its owner; a
	// shares by peers.
	p.la.mu.Lock()
	p.lb.mu.Lock()
	if !p.lb.owner["a"] || p.la.owner["b"] {
		t.Errorf("owner: b for a %v, a for b %v", p.lb.owner["a"], p.la.owner["b"])
	}
	p.lb.mu.Unlock()
	p.la.mu.Unlock()
	// A new agent is a new set: a snapshot.
	p.lb.mu.Lock()
	p.lb.cards = append(p.lb.cards, Card{Name: "z", Kind: "project", State: "stopped"})
	p.lb.mu.Unlock()
	p.b.CardsChanged()
	waitUntil(t, 5*time.Second, "the snapshot", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return len(p.la.peerCards["b"]) == 2
	})
	p.ch.fail.Store(true)
	p.ch.cutAll()
	waitUntil(t, 5*time.Second, "link down at a", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return p.la.downs["b"] >= 1
	})
	if up, _ := p.a.Up("b"); up {
		t.Error("a says the link is up")
	}
}

func TestNoSessionAfterTheEnd(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	p.cancel()
	waitUntil(t, 5*time.Second, "both to stop", func() bool {
		a, _ := p.a.Up("b")
		b, _ := p.b.Up("a")
		return !a && !b
	})
	// One that's on its way in as b stops: a took it for a link.
	ended := make(chan struct{})
	go func() { _, _ = p.a.dialOnce(context.Background(), p.a.peer("b")); close(ended) }()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Error("a session with one that stopped goes on")
	}
}

func TestNewestHelloWins(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	first := p.b.current(p.b.peer("a"))
	// a second session from a, which knows that the old one is no more.
	p.a.mu.Lock()
	p.a.peers["b"].cur = nil
	p.a.mu.Unlock()
	go p.a.dialOnce(context.Background(), p.a.peer("b"))
	waitUntil(t, 5*time.Second, "the old session closed", func() bool { return first.ctx.Err() != nil })
	if !strings.Contains(first.why().Error(), "superseded") {
		t.Errorf("old session ended with %v", first.why())
	}
}

func TestControlOnlyFromTheDialer(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	res, err := p.a.Control(context.Background(), "b", ControlParams{Method: "open", Params: json.RawMessage(`"y"`)})
	if err != nil || !strings.Contains(string(res), `"for":"a"`) {
		t.Errorf("a → b control = %s, %v", res, err)
	}
	if _, err := p.b.Control(context.Background(), "a", ControlParams{Method: "open"}); err == nil || !strings.Contains(err.Error(), "dialled in") {
		t.Errorf("b → a control: %v", err)
	}
	// Who's asked sees to it too, for one that asks all the same.
	for _, x := range []struct {
		from *Manager
		to   string
		what string
	}{{p.b, "a", methodControl}, {p.b, "a", methodForwards}, {p.a, "b", methodLogin}, {p.a, "b", methodBrowse}} {
		_, err := x.from.current(x.from.peer(x.to)).call(t.Context(), x.what, map[string]any{})
		if we, ok := errors.AsType[*wire.Error](err); !ok || we.Code != CodeRefused {
			t.Errorf("%s of %s, by the wrong one: %v", x.what, x.to, err)
		}
	}
}

func TestProgressAndKill(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	if !p.b.SendProgress("a", ProgressParams{TaskID: "t-1", Message: "y: working"}) {
		t.Fatal("progress not sent")
	}
	if err := p.a.SendKill("b", "tr-5"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "progress and kill", func() bool {
		p.la.mu.Lock()
		np := len(p.la.progress)
		p.la.mu.Unlock()
		p.lb.mu.Lock()
		nk := len(p.lb.kills)
		p.lb.mu.Unlock()
		return np == 1 && nk == 1
	})
	if p.lb.kills[0] != "tr-5@a" {
		t.Errorf("b kills %q", p.lb.kills[0])
	}
}

// TestStepsGoToTheOwner: the dialee's start steps reach the host that
// dials it (whose user owns its agents), and the dialer's never go to a
// host that only peers with it.
func TestStepsGoToTheOwner(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	p.b.SendSteps(StepParams{Agent: "demo", Step: "template", Status: "start", Msg: "building"})
	p.b.SendSteps(StepParams{Agent: "demo", Step: "smolvm", Status: "info", Msg: "downloading", Bytes: &StepBytes{Done: 5, Total: 10}})
	p.a.SendSteps(StepParams{Agent: "mine", Step: "template", Status: "start"})
	waitUntil(t, 5*time.Second, "b's steps at a", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return len(p.la.steps) == 2
	})
	if got := p.la.steps[0]; got != "b: demo template start" {
		t.Errorf("a got %q", got)
	}
	if got := p.la.steps[1]; got != "b: demo smolvm info 5/10" {
		t.Errorf("a got %q: a download's bytes are lost on the link", got)
	}
	// a's step is sent after b's, on its own session: give it time to land.
	time.Sleep(200 * time.Millisecond)
	p.lb.mu.Lock()
	defer p.lb.mu.Unlock()
	if len(p.lb.steps) != 0 {
		t.Errorf("b, which a dials, got a's steps: %v", p.lb.steps)
	}
}

// Each side's hello says which agentyard it runs; the other's Status has
// it. a sends none, as a daemon older than builds in hellos would.
func TestHelloSaysTheBuild(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	at := func(m *Manager, host string) Build {
		for _, s := range m.Status() {
			if s.Host == host {
				return s.Build
			}
		}
		t.Fatalf("no link to %s", host)
		return Build{}
	}
	if got, want := at(p.a, "b"), (Build{ID: "bbbbbbbbbbbb", Version: "20261219-dev", Platform: "linux/amd64"}); got != want {
		t.Errorf("a sees b's build as %+v, want %+v", got, want)
	}
	if got := at(p.b, "a"); got != (Build{}) {
		t.Errorf("b sees a's build as %+v, want none", got)
	}
}

func TestSSHCommandLine(t *testing.T) {
	h := config.Host{Name: "devbox", URL: "ssh://me@devbox:2222", Agentyard: "/opt/smol mesh/bin/agentyard", Home: "~/.agentyard-b",
		SSHArgs: []string{"-i", "/k/id"}}
	args, err := SSHArgs(h)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	for _, want := range []string{"-T", "-o BatchMode=yes", "-o ControlMaster=no", "-o ControlPath=none", "-o ServerAliveInterval=15", "-o ServerAliveCountMax=3", "-p 2222 -i /k/id -- me@devbox"} {
		if !strings.Contains(got, want) {
			t.Errorf("ssh args lack %q: %s", want, got)
		}
	}
	if cmd := args[len(args)-1]; cmd != `'/opt/smol mesh/bin/agentyard' link --stdio --autostart --home ~/.agentyard-b` {
		t.Errorf("remote command = %s", cmd)
	}
	if c := RemoteCommand(config.Host{Name: "d", NoAutostart: true}); c != "agentyard link --stdio" {
		t.Errorf("default remote command = %s", c)
	}
	if _, err := SSHArgs(config.Host{Name: "d", URL: "me@d"}); err == nil {
		t.Error("a non-ssh URL was taken")
	}
	for n, want := range map[int][2]time.Duration{0: {0, 0}, 1: {50 * time.Millisecond, 100 * time.Millisecond}, 3: {200 * time.Millisecond, 400 * time.Millisecond}, 20: {15 * time.Second, 30 * time.Second}} {
		for range 20 {
			if d := backoff(n, 100*time.Millisecond, 30*time.Second); d < want[0] || d > want[1] {
				t.Errorf("backoff(%d) = %s, want %s–%s", n, d, want[0], want[1])
			}
		}
	}
}

func TestStdio(t *testing.T) {
	dir := testkit.ShortDir(t)
	var out bytes.Buffer
	code := Stdio(context.Background(), dir, strings.NewReader(""), &out, nil)
	if code != ExitNoDaemon || !strings.HasPrefix(out.String(), "\n{") || !strings.Contains(out.String(), `"method":"link_error"`) || !strings.Contains(out.String(), "no agentyard daemon on this host") {
		t.Errorf("no daemon: exit %d, %q", code, out.String())
	}
	// With a daemon: bytes go both ways.
	ln, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 5)
		io.ReadFull(c, buf)
		c.Write(append([]byte("echo:"), buf...))
		c.Close()
	}()
	pr, pw := io.Pipe()
	var out2 syncBuf
	done := make(chan int)
	go func() { done <- Stdio(context.Background(), dir, pr, &out2, nil) }()
	pw.Write([]byte("hello"))
	select {
	case code := <-done:
		if code != 0 || out2.String() != "\necho:hello" {
			t.Errorf("pump: exit %d, %q", code, out2.String())
		}
	case <-time.After(30 * time.Second): // it was seen on GitHub's Windows, twice
		b := make([]byte, 1<<20)
		t.Fatalf("the pump didn't end when the daemon closed; it wrote %q\n%s", out2.String(), b[:runtime.Stack(b, true)])
	}
	pw.Close()

	// --autostart: the daemon is started, then its socket waited for.
	dir2 := testkit.ShortDir(t)
	var started int
	start := func(context.Context) error {
		started++
		go func() {
			time.Sleep(300 * time.Millisecond) // a daemon takes a moment to listen
			ln, err := net.Listen("unix", SocketPath(dir2))
			if err != nil {
				return
			}
			t.Cleanup(func() { ln.Close() })
			if c, err := ln.Accept(); err == nil {
				c.Write([]byte("hi"))
				c.Close()
			}
		}()
		return nil
	}
	var out3 syncBuf
	if code := Stdio(context.Background(), dir2, strings.NewReader(""), &out3, start); code != 0 || started != 1 {
		t.Errorf("autostart: exit %d, started %d, %q", code, started, out3.String())
	}
	var out4 bytes.Buffer
	failing := func(context.Context) error { return errors.New("smolvm isn't installed") }
	if code := Stdio(context.Background(), t.TempDir(), strings.NewReader(""), &out4, failing); code != ExitNoDaemon || !strings.Contains(out4.String(), "starting one failed: smolvm isn't installed") {
		t.Errorf("autostart failing: exit %d, %q", code, out4.String())
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func TestAttachSSHArgs(t *testing.T) {
	h := config.Host{Name: "devbox", URL: "ssh://me@devbox:2222", Agentyard: "~/bin/agentyard", Home: "/srv/sm home", SSHArgs: []string{"-i", "/k/id"}}
	args, err := AttachSSHArgs(h, "trainer", "agent", true, "ctrl-]")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	want := "-t -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o ConnectTimeout=10 -p 2222 -i /k/id -- me@devbox " +
		"~/bin/agentyard attach --home '/srv/sm home' --window agent --read-only --detach-key 'ctrl-]' trainer"
	if got != want {
		t.Fatalf("args:\n got %s\nwant %s", got, want)
	}
	if strings.Contains(got, "BatchMode") {
		t.Error("attach is interactive: ssh may need to ask")
	}
	args, _ = AttachSSHArgs(config.Host{Name: "d", URL: "ssh://d"}, "x", "", false, `ctrl-\`)
	if got := args[len(args)-1]; got != "agentyard attach x" {
		t.Errorf("defaults: remote command %q", got)
	}
}

// The host's own user is told all of its agents, also when only that list
// changes; the host that was dialled is told none.
func TestAgentsForTheDialer(t *testing.T) {
	p := newPair(t, nil, nil)
	set := func(names ...string) {
		p.lb.mu.Lock()
		p.lb.agents = names
		p.lb.mu.Unlock()
		p.b.CardsChanged()
	}
	last := func(want string) {
		t.Helper()
		waitUntil(t, 5*time.Second, "a told "+want, func() bool {
			p.la.mu.Lock()
			defer p.la.mu.Unlock()
			return len(p.la.has) > 0 && p.la.has[len(p.la.has)-1] == want
		})
	}
	p.up(t)
	last("b [] true")
	set("web", "api")
	last("b [api web] true")
	set("web")
	last("b [web] true")
	set()
	last("b [] true")
	p.lb.mu.Lock()
	defer p.lb.mu.Unlock()
	if len(p.lb.has) > 0 {
		t.Errorf("the host that was dialled is told %v", p.lb.has)
	}
}

// A host with no login asks the host that dials it; the dialer answers
// only for hosts it dials, and the dialee is never asked. The dialer says
// whether it forwards its logins at each link, when that changes, and when
// the host goes from its mesh.yaml.
func TestLoginForwardedOnlyByTheDialer(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	ctx, lp := context.Background(), LoginParams{Harness: "claude"}
	told := func(want ...string) {
		t.Helper()
		waitUntil(t, 5*time.Second, fmt.Sprintf("b told %v", want), func() bool {
			p.lb.mu.Lock()
			defer p.lb.mu.Unlock()
			return slices.Equal(p.lb.told, want)
		})
	}
	told("a true")
	r, from, err := p.b.Login(ctx, "", lp)
	if err != nil || r.AccessToken != "tok-a-for-b" || from != "a" || r.ExpiresAt != 42 || r.SubscriptionType != "max" {
		t.Errorf("b's login from a: %+v %q %v", r, from, err)
	}
	if strings.Contains(r.String(), "tok-") {
		t.Errorf("String shows the token: %s", r)
	}
	if _, _, err := p.b.Login(ctx, "elsewhere", lp); !errors.Is(err, ErrAway) {
		t.Errorf("from a machine that isn't linked: %v", err)
	}
	if _, _, err := p.a.Login(ctx, "", lp); !errors.Is(err, ErrAway) {
		t.Errorf("a got a login from the host it dials: %v", err)
	}
	p.la.mu.Lock()
	p.la.noLogin = true
	p.la.mu.Unlock()
	p.a.ForwardsChanged()
	p.b.ForwardsChanged() // it dials nobody
	told("a true", "a false")
	if _, _, err := p.b.Login(ctx, "", lp); err == nil || errors.Is(err, ErrAway) || !strings.Contains(err.Error(), "doesn't forward") {
		t.Errorf("refused: %v", err)
	}
	// Changed again while the last change is still being said: the last one
	// said is what holds.
	set := func(no bool) {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		p.la.noLogin, p.la.slowYes, p.la.asked = no, 200*time.Millisecond, 0
		go p.a.ForwardsChanged()
	}
	set(false)
	waitUntil(t, 5*time.Second, "a to be asked", func() bool {
		p.la.mu.Lock()
		defer p.la.mu.Unlock()
		return p.la.asked > 0
	})
	set(true)
	told("a true", "a false", "a true", "a false")

	p.la.mu.Lock()
	told2 := slices.Clone(p.la.told)
	p.la.mu.Unlock()
	if len(told2) != 0 {
		t.Errorf("the dialer was told %v by the host it dials", told2)
	}
}

// Two computers that both call themselves mac, and one machine they dial:
// each keeps its link, by its id. (By the name alone the newest hello wins,
// and the two throw each other out for as long as both run.)
func TestTwoComputersOfOneName(t *testing.T) {
	fast := func(o Options) Options {
		o.Keepalive, o.Misses, o.BackoffBase, o.BackoffMax, o.HelloTimeout, o.SyncEvery = 50*time.Millisecond, 3, 10*time.Millisecond, 50*time.Millisecond, 2*time.Second, 20*time.Millisecond
		return o
	}
	var mu sync.Mutex
	at := []config.Host{{Name: "mac"}} // hosts: on the machine, from before ids
	store := func() *Store {
		s, err := OpenStore(openDB(t))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	box, err := New(fast(Options{Self: func() string { return "box" }, Store: store(), Bus: newBus(t, ""), Local: newFakeLocal("box"), Hosts: func() []config.Host {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(at)
	}}))
	if err != nil {
		t.Fatal(err)
	}
	runs(t, box)
	type computer struct {
		m  *Manager
		l  *fakeLocal
		as atomic.Pointer[string]
	}
	start := func(id string) *computer {
		c := &computer{l: newFakeLocal(id)}
		none := ""
		c.as.Store(&none)
		c.m, err = New(fast(Options{Self: func() string { return "mac" }, ID: func() string { return id }, Store: store(), Bus: newBus(t, ""), Local: c.l, Dial: (&chaos{}).dialer(box),
			Hosts: func() []config.Host { return []config.Host{{Name: "box", URL: "ssh://me@box", As: *c.as.Load()}} }}))
		if err != nil {
			t.Fatal(err)
		}
		go c.m.Run(t.Context())
		return c
	}
	up := func(c *computer) func() bool { return func() bool { is, _ := c.m.Up("box"); return is } }
	steady := func(cs ...*computer) {
		t.Helper()
		downs := func(c *computer) int { c.l.mu.Lock(); defer c.l.mu.Unlock(); return c.l.downs["box"] }
		var was []int
		for _, c := range cs {
			was = append(was, downs(c))
		}
		time.Sleep(400 * time.Millisecond)
		for i, c := range cs {
			if n := downs(c); n != was[i] || !up(c)() {
				t.Errorf("computer %d: its link went down %d times", i, n-was[i])
			}
		}
	}
	a := start("aaaaa1")
	waitUntil(t, 5*time.Second, "a's link", up(a))
	b := start("bbbbb2")
	waitUntil(t, 5*time.Second, "b's refusal", func() bool {
		return slices.ContainsFunc(b.m.Status(), func(s Status) bool { return strings.Contains(s.LastError, `knows another computer as "mac"`) })
	})
	steady(a)

	// What adding the machine again does: b has a name of its own there.
	mu.Lock()
	at = []config.Host{{Name: "mac", ID: "aaaaa1"}, {Name: "mac-2", ID: "bbbbb2"}}
	mu.Unlock()
	as := "mac-2"
	b.as.Store(&as)
	b.m.Retry()
	waitUntil(t, 5*time.Second, "both links", func() bool { return up(a)() && up(b)() })
	steady(a, b)
	names := func() (out []string) {
		for _, s := range box.Status() {
			if s.Up {
				out = append(out, s.Host)
			}
		}
		slices.Sort(out)
		return
	}
	if n := names(); !slices.Equal(n, []string{"mac", "mac-2"}) {
		t.Errorf("the machine has links with %q", n)
	}
}

// leftConn is a machine that said something and was gone before the hello
// got to it: the hello's write fails, and what the machine said is there to
// read only a moment after that.
type leftConn struct {
	said           io.Reader
	failed, closed chan struct{}
	fail, end      sync.Once
}

func (c *leftConn) Write([]byte) (int, error) {
	c.fail.Do(func() { close(c.failed) })
	return 0, io.ErrClosedPipe
}

func (c *leftConn) Read(p []byte) (int, error) {
	select {
	case <-c.failed:
	case <-c.closed:
		return 0, net.ErrClosed
	}
	select {
	case <-time.After(50 * time.Millisecond):
	case <-c.closed:
		return 0, net.ErrClosed
	}
	return c.said.Read(p)
}

func (c *leftConn) Close() error { c.end.Do(func() { close(c.closed) }); return nil }
func (c *leftConn) Why() string  { return "" }

// A machine that prints its banner and is gone before the hello reaches it
// is told by its banner all the same: the write that failed doesn't end the
// session ahead of what there still is to read.
func TestNoiseFromAMachineThatLeft(t *testing.T) {
	h := config.Host{Name: "b", URL: "ssh://b"}
	st, err := OpenStore(openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{Self: func() string { return "a" }, Store: st, Bus: newBus(t, ""), Local: newFakeLocal("a"), HelloTimeout: 5 * time.Second,
		Hosts: func() []config.Host { return []config.Host{h} },
		Dial: func(context.Context, config.Host) (Conn, error) {
			return &leftConn{said: strings.NewReader("Welcome\n"), failed: make(chan struct{}), closed: make(chan struct{})}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	runs(t, m)
	var e string
	waitUntil(t, 10*time.Second, "an error", func() bool {
		if st := m.Status(); len(st) == 1 {
			e = st[0].LastError
		}
		return e != ""
	})
	if !strings.Contains(e, "not as agentyard does (1 lines") {
		t.Errorf("%q", e)
	}
}

// An agent's browser is in an app on a computer that dials its host: the one
// that has it open does the call, and the dialee is never asked.
func TestBrowseOnlyInTheDialersApp(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	ctx, c := context.Background(), wire.BrowseCall{Agent: "web", Method: wire.MethodBrowserOpen, Params: wire.BrowseParams{URL: "https://x.test"}}
	if _, _, err := p.b.Browse(ctx, "", c); !errors.Is(err, ErrNoApp) {
		t.Errorf("with no app open: %v", err)
	}
	for _, l := range []*fakeLocal{p.la, p.lb} {
		l.mu.Lock()
		l.app = true
		l.mu.Unlock()
	}
	if r, from, err := p.b.Browse(ctx, "elsewhere", c); err != nil || from != "a" || r.Text != "a opened https://x.test for web of b" {
		t.Errorf("%+v from %q: %v", r, from, err)
	}
	if _, _, err := p.a.Browse(ctx, "", c); !errors.Is(err, ErrNoApp) {
		t.Errorf("a got the browser of the host it dials: %v", err)
	}
}

// Either end may ask the other what an agent may do with an account there,
// and is told whether it's the user's computer that asks.
func TestAccount(t *testing.T) {
	p := newPair(t, nil, nil)
	p.up(t)
	for _, x := range []struct {
		from *Manager
		to   string
		want string
	}{{p.a, "b", "list for x of a, owner true"}, {p.b, "a", "list for x of b, owner false"}} {
		if a, err := x.from.Account(t.Context(), x.to, connectors.FarCall{Agent: "x", What: connectors.FarList}); err != nil || a.Text != x.want {
			t.Errorf("%q %v", a.Text, err)
		}
	}
	if _, err := p.a.Account(t.Context(), "c", connectors.FarCall{}); err == nil {
		t.Error("a machine that isn't")
	}
}
