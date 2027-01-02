package link

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/bus"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

func quick(o Options) Options {
	o.Keepalive, o.Misses, o.BackoffBase, o.BackoffMax, o.HelloTimeout, o.SyncEvery = 50*time.Millisecond, 3, 10*time.Millisecond, 100*time.Millisecond, 2*time.Second, 20*time.Millisecond
	return o
}

// node is a daemon by itself.
type node struct {
	*Manager
	l    *fakeLocal
	stop func()
	b    *bus.Bus

	mu    sync.Mutex
	hosts []config.Host
}

func (n *node) set(h ...config.Host) { n.mu.Lock(); n.hosts = h; n.mu.Unlock() }

func newNode(t *testing.T, name string, h *home, dial DialFunc, hosts ...config.Host) *node {
	t.Helper()
	return newNodeWith(t, name, h, dial, nil, hosts...)
}

// newNodeWith is newNode with its options changed by set.
func newNodeWith(t *testing.T, name string, h *home, dial DialFunc, set func(*Options), hosts ...config.Host) *node {
	t.Helper()
	n := &node{l: newFakeLocal(name), b: newBus(t, h.dir), hosts: hosts}
	st, err := OpenStore(h.db)
	if err != nil {
		t.Fatal(err)
	}
	o := quick(Options{Self: func() string { return name }, Store: st, Bus: n.b, Local: n.l, Dial: dial,
		Hosts: func() []config.Host { n.mu.Lock(); defer n.mu.Unlock(); return slices.Clone(n.hosts) }})
	if set != nil {
		set(&o)
	}
	n.Manager, err = New(o)
	if err != nil {
		t.Fatal(err)
	}
	n.l.m = n.Manager
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	go func() { n.Run(ctx); close(ended) }()
	n.stop = func() { cancel(); <-ended; n.b.Close() }
	t.Cleanup(n.stop)
	return n
}

func (n *node) is(host string) func() bool { return func() bool { up, _ := n.Up(host); return up } }

func (n *node) queued(host string) int {
	for _, s := range n.Status() {
		if s.Host == host {
			return s.Outbox
		}
	}
	return -1
}

// busyLocal is a host that's too busy for some tasks.
type busyLocal struct {
	*fakeLocal
	busy  atomic.Bool
	tries atomic.Int64
	mu2   sync.Mutex
	order []string
}

func (b *busyLocal) Task(host string, p TaskParams) (TaskAck, error) {
	if b.busy.Load() && p.TaskID == "t-1" {
		b.tries.Add(1)
		return TaskAck{}, &wire.Error{Code: CodeBusy, Message: "busy"}
	}
	b.mu2.Lock()
	b.order = append(b.order, p.TaskID)
	b.mu2.Unlock()
	return TaskAck{TaskID: "their-" + p.TaskID, Status: "submitted"}, nil
}

func (b *busyLocal) Cancel(_ string, p CancelParams) error {
	b.mu2.Lock()
	defer b.mu2.Unlock()
	b.order = append(b.order, "cancel "+p.TaskID)
	return nil
}

func (b *busyLocal) Kill(_ string, p KillParams) error {
	b.mu2.Lock()
	defer b.mu2.Unlock()
	b.order = append(b.order, "kill "+p.Trace.Local)
	return nil
}

func (b *busyLocal) did() []string { b.mu2.Lock(); defer b.mu2.Unlock(); return slices.Clone(b.order) }

// A task the host is too busy for now waits, and with it only what's about
// it: its cancel, and the kill of its trace.
func TestBusyHoldsUpOnlyItsOwn(t *testing.T) {
	p := newPair(t, nil, nil)
	b := &busyLocal{fakeLocal: p.lb}
	b.busy.Store(true)
	p.b.o.Local = b
	p.up(t)
	send := func(id, trace string) {
		if err := p.a.SendTask("b", TaskParams{TaskID: id, Trace: Trace{Local: trace}}); err != nil {
			t.Fatal(err)
		}
	}
	send("t-1", "tr-1")
	p.a.SendCancel("b", "t-1", "")
	p.a.SendKill("b", "tr-1")
	for i := 2; i <= 40; i++ {
		send(fmt.Sprint("t-", i), "tr-2")
	}
	waitUntil(t, 5*time.Second, "the others", func() bool { return len(b.did()) == 39 })
	waitUntil(t, 5*time.Second, "a few tries", func() bool { return b.tries.Load() > 2 })
	if did := b.did(); did[0] != "t-2" || slices.Contains(did, "cancel t-1") || slices.Contains(did, "kill tr-1@a") {
		t.Errorf("while it's busy: %v", did)
	}
	b.busy.Store(false)
	waitUntil(t, 5*time.Second, "the rest", func() bool { return p.a.Status()[0].Outbox == 0 })
	if did := b.did()[39:]; !slices.Equal(did, []string{"t-1", "cancel t-1", "kill tr-1@a"}) {
		t.Errorf("then: %v", did)
	}
}

// slow is a line that carries so many bytes a second.
type slow struct {
	net.Conn
	perSecond int
}

func (s slow) Write(p []byte) (n int, err error) {
	for len(p) > 0 && err == nil {
		k := min(len(p), 4096)
		time.Sleep(time.Duration(k) * time.Second / time.Duration(s.perSecond))
		var w int
		w, err = s.Conn.Write(p[:k])
		n += w
		p = p[k:]
	}
	return n, err
}

func (slow) Why() string { return "" }

// A message that takes many times as long as a dead link is given isn't
// taken for one, either way; and a line that falls silent is.
func TestSlowLineAndSilentLine(t *testing.T) {
	var far *node
	var hole atomic.Bool
	dial := func(ctx context.Context, _ config.Host) (Conn, error) {
		if hole.Load() {
			<-ctx.Done() // or its error would take the place of what ended the link
			return nil, ctx.Err()
		}
		a, ai := net.Pipe()
		bi, b := net.Pipe()
		go copyHole(bi, ai, &hole)
		go copyHole(ai, bi, &hole)
		far.Accept(slow{b, 2 << 20})
		return slow{a, 2 << 20}, nil
	}
	// A busy computer may itself say nothing for a moment.
	patient := func(o *Options) { o.Keepalive = 150 * time.Millisecond }
	far = newNodeWith(t, "b", newHome(t), nil, patient, config.Host{Name: "a"})
	near := newNodeWith(t, "a", newHome(t), dial, patient, config.Host{Name: "b", URL: "ssh://b"})
	waitUntil(t, 5*time.Second, "the link", near.is("b"))
	big := strings.Repeat("x", 4<<20) // two seconds, and a dead link is given 450 ms
	start := time.Now()
	if err := near.SendTask("b", TaskParams{TaskID: "t-1", Text: big}); err != nil {
		t.Fatal(err)
	}
	if err := far.SendReply("a", ReplyParams{TaskID: "t-0", Summary: big}); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 20*time.Second, "both", func() bool { return near.queued("b") == 0 && far.queued("a") == 0 })
	if d := time.Since(start); d < 1600*time.Millisecond {
		t.Errorf("the line wasn't slow: %s", d)
	}
	if n := near.Status()[0].Sessions; n != 1 {
		t.Errorf("%d sessions", n)
	}
	hole.Store(true)
	start = time.Now()
	waitUntil(t, 5*time.Second, "both to notice", func() bool { return !near.is("b")() && !far.is("a")() })
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("a silent line was noticed after %s", d)
	}
	// The one that notices first hangs up on the other.
	if e := near.Status()[0].LastError + far.Status()[0].LastError; !strings.Contains(e, "nothing received") {
		t.Errorf("last errors: %q", e)
	}
}

func dialer(to **node) DialFunc {
	return func(ctx context.Context, h config.Host) (Conn, error) {
		return (&chaos{}).dialer((*to).Manager)(ctx, h)
	}
}

// Two that dial each other, at the same moment, settle on one link and keep
// it, and messages pass both ways.
func TestTwoThatDialEachOther(t *testing.T) {
	for i := range 5 {
		var a, b *node
		ready := make(chan struct{})
		wait := func(f DialFunc) DialFunc {
			return func(ctx context.Context, h config.Host) (Conn, error) { <-ready; return f(ctx, h) }
		}
		a = newNode(t, "a", newHome(t), wait(dialer(&b)), config.Host{Name: "b", URL: "ssh://b"})
		b = newNode(t, "b", newHome(t), wait(dialer(&a)), config.Host{Name: "a", URL: "ssh://a"})
		close(ready)
		waitUntil(t, 10*time.Second, "the link", func() bool { return a.is("b")() && b.is("a")() })
		time.Sleep(300 * time.Millisecond) // both have settled
		n, m := a.Status()[0], b.Status()[0]
		time.Sleep(300 * time.Millisecond)
		if n2, m2 := a.Status()[0], b.Status()[0]; !n2.Up || !m2.Up || n2.Sessions != n.Sessions || m2.Sessions != m.Sessions || n2.Direction == m2.Direction {
			t.Errorf("round %d: a %+v then %+v; b %+v then %+v", i, n, n2, m, m2)
		}
		for j := range 20 {
			id := fmt.Sprint("t-", j)
			if err := errors.Join(a.SendTask("b", TaskParams{TaskID: id}), b.SendTask("a", TaskParams{TaskID: id})); err != nil {
				t.Fatal(err)
			}
		}
		waitUntil(t, 10*time.Second, "the messages", func() bool { return a.queued("b") == 0 && b.queued("a") == 0 })
		a.stop()
		b.stop()
	}
}

// A home that was copied has the id of the one it's a copy of: they say so,
// and don't link.
func TestTwoOfOneHostID(t *testing.T) {
	ha, hb := newHome(t), newHome(t)
	for _, h := range []*home{ha, hb} {
		st, err := OpenStore(h.db)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.HostID(); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`UPDATE link_self SET v = 'h-same'`); err != nil {
			t.Fatal(err)
		}
	}
	b := newNode(t, "b", hb, nil, config.Host{Name: "a"})
	a := newNode(t, "a", ha, dialer(&b), config.Host{Name: "b", URL: "ssh://b"})
	waitUntil(t, 5*time.Second, "an error", func() bool { s := a.Status(); return len(s) == 1 && s[0].LastError != "" })
	if e := a.Status()[0].LastError; !strings.Contains(e, "itself") {
		t.Errorf("%q", e)
	}
	if a.is("b")() || b.is("a")() {
		t.Error("they linked")
	}
}

// One home under two names: the second is refused, and the first's link
// stays.
func TestOneHomeUnderTwoNames(t *testing.T) {
	b := newNode(t, "b", newHome(t), nil, config.Host{Name: "a"})
	a := newNode(t, "a", newHome(t), dialer(&b), config.Host{Name: "b", URL: "ssh://b"})
	waitUntil(t, 5*time.Second, "the link", a.is("b"))
	a.set(config.Host{Name: "b", URL: "ssh://b"}, config.Host{Name: "bee", URL: "ssh://b"})
	waitUntil(t, 5*time.Second, "the refusal", func() bool { s := a.Status(); return len(s) == 2 && strings.Contains(s[1].LastError, "calls it b") })
	time.Sleep(200 * time.Millisecond)
	if s := a.Status()[0]; !s.Up || s.Sessions != 1 {
		t.Errorf("the first: %+v", s)
	}
}

// Hosts come and go while it runs. What waits for one that went is there
// when it's back.
func TestHostsComeAndGo(t *testing.T) {
	b := newNode(t, "b", newHome(t), nil, config.Host{Name: "a"})
	a := newNode(t, "a", newHome(t), dialer(&b))
	if err := a.SendTask("b", TaskParams{TaskID: "t-0"}); err == nil {
		t.Error("a task for a host that isn't there was taken")
	}
	h := config.Host{Name: "b", URL: "ssh://b"}
	for i := 1; i <= 5; i++ {
		a.set(h)
		waitUntil(t, 5*time.Second, "the link", a.is("b"))
		if err := a.SendTask("b", TaskParams{TaskID: fmt.Sprint("t-", i)}); err != nil {
			t.Fatal(err)
		}
		a.set()
		waitUntil(t, 5*time.Second, "b to hear of it", func() bool { return !b.is("a")() && len(a.Status()) == 0 })
	}
	a.set(h)
	waitUntil(t, 5*time.Second, "all", func() bool { ran, _ := b.l.snapshot(); return len(ran) == 5 && a.queued("b") == 0 })
	ran, _ := b.l.snapshot()
	for k, n := range ran {
		if n != 1 {
			t.Errorf("%s ran %d times", k, n)
		}
	}
}

// A message that comes again does nothing, however much later: here the
// receiver was started again, and the sender has forgotten that it was
// answered.
func TestAgainMuchLater(t *testing.T) {
	ha, hb := newHome(t), newHome(t)
	for i := range 2 {
		b := newNode(t, "b", hb, nil, config.Host{Name: "a"})
		a := newNode(t, "a", ha, dialer(&b), config.Host{Name: "b", URL: "ssh://b"})
		waitUntil(t, 5*time.Second, "the link", a.is("b"))
		if err := a.SendTask("b", TaskParams{TaskID: "t-1"}); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, 5*time.Second, "its answer", func() bool { a.l.mu.Lock(); defer a.l.mu.Unlock(); return a.l.acked["t-1"].TaskID == "t-1" })
		ran, _ := b.l.snapshot()
		if n := ran["task:t-1"]; n != 1-i || a.l.acked["t-1"].Dup != (i == 1) {
			t.Errorf("round %d: ran %d times, answer %+v", i, n, a.l.acked["t-1"])
		}
		a.stop()
		b.stop()
	}
}

// What the store lost while the daemon was off, or while it ran, is told to
// its sender, and the others go.
func TestStoreLosesMessages(t *testing.T) {
	h := newHome(t)
	a := newNode(t, "a", h, func(context.Context, config.Host) (Conn, error) { return nil, errors.New("away") }, config.Host{Name: "b", URL: "ssh://b"})
	waitUntil(t, 5*time.Second, "the host", func() bool { return len(a.Status()) == 1 })
	for i := range 3 {
		if err := a.SendTask("b", TaskParams{TaskID: fmt.Sprint("t-", i), Text: "hi"}); err != nil {
			t.Fatal(err)
		}
	}
	o := a.peer("b").out
	o.putting.Lock()
	o.mu.Lock()
	lost := o.byKey["task:t-1"]
	o.mu.Unlock()
	if err := o.q.Drop(0, []uint64{lost.seq}); err != nil {
		t.Fatal(err)
	}
	err := o.load()
	o.putting.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	a.l.mu.Lock()
	defer a.l.mu.Unlock()
	if len(a.l.failed) != 1 || !strings.Contains(a.l.failed[0], "lost on this computer") || a.queued("b") != 2 {
		t.Errorf("failed %v, %d queued", a.l.failed, a.queued("b"))
	}
}

// No host can fill the disk: tasks are refused first, and how earlier ones
// ended still fits.
func TestQueueIsFull(t *testing.T) {
	a := newNode(t, "a", newHome(t), nil, config.Host{Name: "b"})
	waitUntil(t, 5*time.Second, "the host", func() bool { return len(a.Status()) == 1 })
	big := strings.Repeat("x", 15<<20)
	var err error
	n := 0
	for ; err == nil && n < 30; n++ {
		err = a.SendTask("b", TaskParams{TaskID: fmt.Sprint("t-", n), Text: big})
	}
	if !errors.Is(err, bus.ErrFull) || !strings.Contains(err.Error(), "wait for b already") || n < 10 {
		t.Errorf("after %d: %v", n, err)
	}
	if err := a.SendReply("b", ReplyParams{TaskID: "t-x", Summary: big}); err != nil {
		t.Errorf("a reply: %v", err)
	}
	if err := a.SendCancel("b", "t-1", ""); err != nil {
		t.Errorf("a cancel: %v", err)
	}
}

// A login is asked for, answered and used, and is then in no file under
// either home, nor in what was logged.
func TestLoginIsKeptNowhere(t *testing.T) {
	const token = "made-up-token-5b1f0c9e7a"
	sock := testkit.ShortDir(t)
	homes := []*home{newHome(t), newHome(t)}
	dial := func(context.Context, config.Host) (Conn, error) {
		near, far := net.Pipe()
		go func() { Stdio(context.Background(), sock, far, far, nil); far.Close() }()
		return pipeConn{near}, nil
	}
	b := newNode(t, "b", homes[1], nil, config.Host{Name: "a"})
	ln, err := net.Listen("unix", SocketPath(sock))
	if err != nil {
		t.Fatal(err)
	}
	go b.Serve(t.Context(), ln)
	a := newNode(t, "a", homes[0], dial, config.Host{Name: "b", URL: "ssh://b"})
	a.o.Local = tokenLocal{a.l, token}
	waitUntil(t, 5*time.Second, "the link", func() bool { return a.is("b")() && b.is("a")() })
	if err := a.SendTask("b", TaskParams{TaskID: "t-1", Text: "kept-text"}); err != nil {
		t.Fatal(err)
	}
	r, _, err := b.Login(t.Context(), "", LoginParams{Harness: "x"})
	if err != nil || r.AccessToken != token {
		t.Fatalf("%v %v", r, err)
	}
	waitUntil(t, 5*time.Second, "the task", func() bool { return a.queued("b") == 0 })
	// Nothing that was sent before is missing from the files by then, and
	// what's in the queues is on the disk at once.
	in := func(what string) (found []string) {
		for _, h := range homes {
			var db string
			var n int
			if err := h.db.QueryRow(`SELECT 0, '', file FROM pragma_database_list`).Scan(&n, new(string), &db); err != nil {
				t.Fatal(err)
			}
			for _, dir := range []string{h.dir, filepath.Dir(db)} {
				if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
					if err != nil || e.IsDir() {
						return nil // a file may go meanwhile
					}
					if b, err := os.ReadFile(path); err == nil && strings.Contains(string(b), what) {
						found = append(found, path)
					}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
		}
		return found
	}
	if f := in(token); len(f) > 0 {
		t.Errorf("the token is in %v", f)
	}
	if len(in("task:t-1")) == 0 { // else the search finds nothing at all
		t.Error("the search doesn't find the task's key either")
	}
}

type tokenLocal struct {
	*fakeLocal
	token string
}

func (l tokenLocal) Login(context.Context, string, LoginParams) (LoginResult, error) {
	return LoginResult{AccessToken: l.token}, nil
}

// Thousands that waited are caught up with in little time.
func TestCatchUp(t *testing.T) {
	n := 200
	if s := os.Getenv("AGENTYARD_CATCH_UP"); s != "" {
		fmt.Sscan(s, &n)
	}
	p := newPair(t, nil, nil)
	p.b.o.Local = &busyLocal{fakeLocal: p.lb} // it doesn't reply
	p.up(t)
	p.ch.fail.Store(true)
	p.ch.cutAll()
	waitUntil(t, 5*time.Second, "the link down", func() bool { up, _ := p.a.Up("b"); return !up })
	start := time.Now()
	for i := range n {
		if err := p.a.SendTask("b", TaskParams{TaskID: fmt.Sprint("t-", i), Text: strings.Repeat("w", 500), Trace: Trace{Local: "tr-1"}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d put in %s", n, time.Since(start))
	p.ch.fail.Store(false)
	start = time.Now()
	for last, at := -1, time.Now(); ; time.Sleep(5 * time.Millisecond) { // on a slow disk it takes long, but it goes on
		left := p.a.Status()[0].Outbox
		if left == 0 {
			break
		}
		if left != last {
			last, at = left, time.Now()
		}
		if time.Since(at) > 20*time.Second {
			t.Fatalf("%d of %d aren't answered, and nothing goes on: a %+v; b %+v", left, n, p.a.Status(), p.b.Status())
		}
	}
	t.Logf("answered %s later", time.Since(start))
}

// --- killed at any moment ---

// The two daemons of TestKilled are processes of their own, this test's
// binary again.
func TestMain(m *testing.M) {
	if dir := os.Getenv("AGENTYARD_LINK_CHILD"); dir != "" {
		child(dir)
		return
	}
	os.Exit(m.Run())
}

const killedTasks = 120

// diskLocal keeps what it's told as the daemon does: on the disk before it
// says so, and once for each task.
type diskLocal struct {
	*fakeLocal
	db *sql.DB
}

func (l diskLocal) exec(q string, args ...any) error {
	_, err := l.db.Exec(q, args...)
	if err != nil {
		return &wire.Error{Code: CodeBusy, Message: err.Error()}
	}
	return nil
}

func (l diskLocal) Task(host string, p TaskParams) (TaskAck, error) {
	err := l.exec(`INSERT INTO ran (id, n) VALUES (?, 1) ON CONFLICT (id) DO UPDATE SET n = n + 1`, p.TaskID)
	return TaskAck{TaskID: p.TaskID, Status: "submitted"}, err
}

func (l diskLocal) Reply(host string, p ReplyParams) error {
	return l.exec(`INSERT INTO replied (id, n) VALUES (?, 1) ON CONFLICT (id) DO UPDATE SET n = n + 1`, p.TaskID)
}

// openChildDB opens a daemon's database, which the test reads too: of two that
// make it at the same moment one may fail, which the daemon never has.
func openChildDB(dir string) *sql.DB {
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, "audit.db"))+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
		if err != nil {
			panic(err)
		}
		db.SetMaxOpenConns(1)
		if _, err = db.Exec(`CREATE TABLE IF NOT EXISTS ran (id TEXT PRIMARY KEY, n INTEGER); CREATE TABLE IF NOT EXISTS replied (id TEXT PRIMARY KEY, n INTEGER); CREATE TABLE IF NOT EXISTS sent (id TEXT PRIMARY KEY)`); err == nil {
			return db
		}
		db.Close()
		if time.Now().After(end) {
			panic(err)
		}
	}
}

func child(dir string) {
	name := filepath.Base(dir)
	db := openChildDB(dir)
	st, err := OpenStore(db)
	if err != nil {
		panic(err)
	}
	b, err := bus.Open(filepath.Join(dir, "bus"), nil)
	if err != nil {
		panic(err)
	}
	l := diskLocal{newFakeLocal(name), db}
	hosts := []config.Host{{Name: "a"}}
	if name == "a" {
		hosts = []config.Host{{Name: "b", URL: "ssh://b"}}
	}
	sock := filepath.Join(filepath.Dir(dir), "b")
	m, err := New(quick(Options{Self: func() string { return name }, Store: st, Bus: b, Local: l, Hosts: func() []config.Host { return hosts },
		Dial: func(context.Context, config.Host) (Conn, error) {
			c, err := net.Dial("unix", SocketPath(sock))
			return pipeConn{c}, err
		}}))
	if err != nil {
		panic(err)
	}
	ctx := context.Background()
	if name == "b" {
		os.Remove(SocketPath(dir))
		ln, err := net.Listen("unix", SocketPath(dir))
		if err != nil {
			panic(err)
		}
		go m.Serve(ctx, ln)
	}
	go m.Run(ctx)
	go func() { // its parent is gone
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	for len(m.Status()) == 0 {
		time.Sleep(time.Millisecond)
	}
	for {
		// a sends its tasks, b a reply to each that it has: whatever isn't
		// down as sent is sent (again).
		query, send := `SELECT id FROM ran WHERE id NOT IN (SELECT id FROM sent)`, func(id string) error {
			return m.SendReply("a", ReplyParams{TaskID: id, Status: "completed"})
		}
		if name == "a" {
			query, send = `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < `+fmt.Sprint(killedTasks)+`) SELECT i FROM n WHERE CAST(i AS TEXT) NOT IN (SELECT id FROM sent)`, func(id string) error {
				return m.SendTask("b", TaskParams{TaskID: id, Text: strings.Repeat("w", 300)})
			}
		}
		var ids []string
		rows, err := db.Query(query)
		if err != nil {
			panic(err)
		}
		for rows.Next() {
			var id string
			_ = rows.Scan(&id)
			ids = append(ids, id)
		}
		rows.Close()
		for _, id := range ids {
			if err := send(id); err == nil {
				_ = l.exec(`INSERT OR IGNORE INTO sent (id) VALUES (?)`, id)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Both daemons are killed over and over, at any moment. Every task arrives,
// and every reply; and what came again was answered from memory, but for
// what a daemon was at as it died.
func TestKilled(t *testing.T) {
	top := testkit.ShortDir(t)
	kills, slow := 0, 1
	if runtime.GOOS == "windows" { // a start, and what waits for the disk, take several times as long
		slow = 4
	}
	type proc struct {
		cmd *exec.Cmd
		in  io.Closer
	}
	start := func(name string) proc {
		dir := filepath.Join(top, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), "AGENTYARD_LINK_CHILD="+dir)
		cmd.Stderr = os.Stderr
		in, err := cmd.StdinPipe()
		if err == nil {
			err = cmd.Start()
		}
		if err != nil {
			t.Fatal(err)
		}
		return proc{cmd, in}
	}
	procs := map[string]proc{"a": start("a"), "b": start("b")}
	kill := func(name string) {
		_ = procs[name].cmd.Process.Kill()
		_ = procs[name].cmd.Wait()
		procs[name].in.Close()
	}
	count := func(name, table string) (n, most, all int) {
		db := openChildDB(filepath.Join(top, name))
		defer db.Close()
		if err := db.QueryRow(`SELECT COUNT(*), COALESCE(MAX(n), 0), COALESCE(SUM(n), 0) FROM `+table).Scan(&n, &most, &all); err != nil {
			t.Fatal(err)
		}
		return n, most, all
	}
	begun := time.Now()
	for {
		n, _, _ := count("a", "replied")
		if n == killedTasks && kills >= 5 {
			break
		}
		if time.Since(begun) > time.Duration(slow)*90*time.Second {
			r, _, _ := count("b", "ran")
			t.Fatalf("after %s and %d kills: %d of %d ran, %d replied", time.Since(begun), kills, r, killedTasks, n)
		}
		time.Sleep(time.Duration(slow*(100+(kills*97)%400)) * time.Millisecond)
		name := "ab"[kills*7%5%2:][:1]
		kill(name)
		kills++
		procs[name] = start(name)
	}
	kill("a")
	kill("b")
	n, most, all := count("b", "ran")
	_, rmost, rall := count("a", "replied")
	t.Logf("%d kills in %s: %d tasks, run %d times (one at most %d), replies taken %d times (at most %d)", kills, time.Since(begun).Round(time.Millisecond), n, all, most, rall, rmost)
	if n != killedTasks || kills < 5 {
		t.Errorf("%d tasks ran, %d kills", n, kills)
	}
	if all-n > kills || rall-killedTasks > kills { // one at a time is at hand
		t.Errorf("more came twice than daemons died: %d tasks, %d replies", all-n, rall-killedTasks)
	}
}

// A link comes up, and its host gets another name before what comes after that
// is done: what's kept for it isn't moved from its old name to its old name,
// and then deleted there.
func TestRenamedAsTheLinkComesUp(t *testing.T) {
	n := newNode(t, "a", newHome(t), nil, config.Host{Name: "b"})
	waitUntil(t, 5*time.Second, "b to be there", func() bool { return n.queued("b") == 0 })
	if err := n.SendTask("b", TaskParams{TaskID: "t-1", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	n.Manager.mu.Lock()
	p := n.peers["b"]
	n.ids["b"] = "h-b"
	n.Manager.mu.Unlock()
	n.set(config.Host{Name: "c"})
	waitUntil(t, 5*time.Second, "b to be c", func() bool { return n.queued("b") < 0 && n.queued("c") == 0 })
	n.adopt(p, &session{id: "h-b"})
	if list, err := n.b.Queue("b").List(); err != nil || len(list) != 1 {
		t.Fatalf("kept for b: %d, %v", len(list), err)
	}
	n.adopt(n.peer("c"), &session{id: "h-b"})
	if k := n.queued("c"); k != 1 {
		t.Errorf("under its new name %d are kept", k)
	}
}
