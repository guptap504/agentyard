package bus

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func open(t *testing.T, dir string) (*Bus, *logBuf) {
	t.Helper()
	l := &logBuf{}
	b, err := Open(dir, slog.New(slog.NewTextHandler(l, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b, l
}

func put(t *testing.T, q *Queue, from, to int) {
	t.Helper()
	for i := from; i <= to; i++ {
		if _, err := q.Put("task", map[string]string{"Key": fmt.Sprint("m", i)}, []byte(strings.Repeat("d", 1000))); err != nil {
			t.Fatalf("put %d: %v", i, err)
		}
	}
}

func waitFor(t *testing.T, what string, is func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("waited for " + what)
		}
	}
}

func TestQueue(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bus")
	b, _ := open(t, dir)
	q := b.Queue("box")
	if l, err := q.List(); err != nil || len(l) != 0 {
		t.Fatalf("a new one: %v %v", l, err)
	}
	put(t, q, 1, 10)
	if _, err := b.Queue("other").Put("task", nil, []byte("x")); err != nil {
		t.Errorf("another host's: %v", err)
	}
	if err := q.Drop(4, []uint64{6, 6}); err != nil {
		t.Fatal(err)
	}
	killed := filepath.Join(t.TempDir(), "bus")
	if err := os.CopyFS(killed, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	b.Close()
	t.Run("after a stop", func(t *testing.T) { testKept(t, dir) })
	t.Run("after a kill", func(t *testing.T) { testKept(t, killed) })
}

func testKept(t *testing.T, dir string) {
	b, l := open(t, dir)
	q := b.Queue("box")
	got, err := q.List()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, k := range got {
		ids = append(ids, k.Header["Key"])
		if k.What != "task" || k.Size != 1000 || time.Since(k.At) > time.Minute {
			t.Errorf("%+v", k)
		}
	}
	if s := strings.Join(ids, " "); s != "m4 m5 m7 m8 m9 m10" {
		t.Errorf("after a restart: %s", s)
	}
	if d, err := q.Get(7); err != nil || len(d) != 1000 {
		t.Errorf("m7: %d bytes, %v", len(d), err)
	}
	if d, err := q.Get(6); err != nil || d != nil {
		t.Errorf("one that was dropped: %v, %v", d, err)
	}
	if b.Trouble() != nil || l.String() != "" {
		t.Errorf("trouble %v, log %s", b.Trouble(), l)
	}
	if m, _ := filepath.Glob(dir + "?*"); len(m) != 0 {
		t.Errorf("beside the store: %v", m)
	}
}

// What's put is on the disk, and not only on its way there: on a Mac that
// takes milliseconds, and microseconds otherwise. (A killed process doesn't
// tell the two apart, only a power cut.)
func TestPutWaitsForTheDisk(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("how long a disk takes isn't known here")
	}
	b, _ := open(t, filepath.Join(t.TempDir(), "bus"))
	q := b.Queue("box")
	put(t, q, 1, 1)
	start := time.Now()
	put(t, q, 2, 21)
	if d := time.Since(start) / 20; d < 500*time.Microsecond {
		t.Errorf("a put takes %s", d)
	}
}

func TestQueueFull(t *testing.T) {
	b, _ := open(t, filepath.Join(t.TempDir(), "bus"))
	q := b.Queue("box")
	big := make([]byte, MaxPayload-4096)
	n := 0
	for ; ; n++ {
		if _, err := q.Put("task", nil, big); err != nil {
			if !errors.Is(err, ErrFull) {
				t.Fatal(err)
			}
			break
		}
	}
	if n < 15 || n > 16 {
		t.Errorf("%d of 16 MiB in %d", n, QueueBytes)
	}
	if err := b.Trouble(); err != nil {
		t.Errorf("full isn't trouble: %v", err)
	}
	if _, err := b.Queue("other").Put("task", nil, big); err != nil {
		t.Errorf("another host's: %v", err)
	}
	if err := q.Drop(3, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Put("task", nil, big); err != nil {
		t.Errorf("with room again: %v", err)
	}
}

// What's damaged is kept, what isn't goes on, and it's said.
func TestDamagedStore(t *testing.T) {
	stream := filepath.Join("jetstream", "$G", "streams", "out-box")
	for name, c := range map[string]struct {
		damage func(dir string) error
		left   int
	}{
		"a byte": {func(dir string) error {
			f := filepath.Join(dir, stream, "msgs", "1.blk")
			b, err := os.ReadFile(f)
			if err == nil {
				b[len(b)/2] ^= 1
				err = os.WriteFile(f, b, 0o600)
			}
			return err
		}, 9},
		"the first message": {func(dir string) error {
			f := filepath.Join(dir, stream, "msgs", "1.blk")
			b, err := os.ReadFile(f)
			if err == nil {
				b[500] ^= 1
				err = os.WriteFile(f, b, 0o600)
			}
			return err
		}, 0},
		"all": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, stream, "msgs", "1.blk"), bytes.Repeat([]byte("g"), 9000), 0o600)
		}, 0},
		"what the stream is": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, stream, "meta.inf"), []byte("garbage"), 0o600)
		}, 20},
		"its file gone": {func(dir string) error { return os.Remove(filepath.Join(dir, stream, "msgs", "1.blk")) }, 0},
		"its file emptied": {func(dir string) error {
			return os.WriteFile(filepath.Join(dir, stream, "msgs", "1.blk"), nil, 0o600)
		}, 0},
		"a file in its place": {func(dir string) error {
			return errors.Join(os.RemoveAll(dir), os.WriteFile(dir, []byte("x"), 0o600))
		}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "bus")
			b, _ := open(t, dir)
			put(t, b.Queue("box"), 1, 20)
			b.Close()
			if err := c.damage(dir); err != nil {
				t.Fatal(err)
			}
			b, l := open(t, dir)
			if b.Trouble() != nil || !strings.Contains(l.String(), "set") || !strings.Contains(l.String(), "aside") {
				t.Errorf("trouble %v, said %q", b.Trouble(), l)
			}
			if m, _ := filepath.Glob(dir + Damaged + "*"); len(m) != 1 {
				t.Errorf("set aside: %v", m)
			}
			got, err := b.Queue("box").List()
			if err != nil || len(got) < c.left || len(got) > c.left+2 {
				t.Errorf("%d are left, want about %d; %v", len(got), c.left, err)
			}
			put(t, b.Queue("box"), 100, 101)
			b.Close()
			_, l = open(t, dir)
			if l.String() != "" {
				t.Errorf("the next start says it again: %s", l)
			}
		})
	}
}

// A store that can't be written doesn't keep the server from starting: what
// should be kept is refused, and isn't any more once it can.
func TestStoreCantBeWritten(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("no folder is read-only here")
	}
	retryEvery = 20 * time.Millisecond
	dir := filepath.Join(t.TempDir(), "bus")
	if err := os.Mkdir(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	b, l := open(t, dir)
	_, err := b.Queue("box").Put("task", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "can't be kept") || !strings.Contains(err.Error(), dir) {
		t.Errorf("put: %v", err)
	}
	if err := b.nc.Publish("x", nil); err != nil || !strings.Contains(l.String(), "can't be kept") {
		t.Errorf("the server: %v; said %s", err, l)
	}
	os.Chmod(dir, 0o700)
	waitFor(t, "the store", func() bool { return b.Trouble() == nil })
	put(t, b.Queue("box"), 1, 2)
	if s := l.String(); strings.Count(s, "\n") != 2 || !strings.Contains(s, "again") {
		t.Errorf("said %s", s)
	}
}

// A write that fails is one the server doesn't answer: it's told at once, the
// store is opened again, and has what was kept.
func TestWriteFails(t *testing.T) {
	retryEvery = 20 * time.Millisecond
	b, _ := open(t, filepath.Join(t.TempDir(), "bus"))
	q := b.Queue("box")
	put(t, q, 1, 3)
	n := b.openings()
	logger{b}.Errorf("Filestore [%s] Critical write error: write /x/1.blk: no space left on device", "out-box")
	if b.openings() == n {
		if _, err := q.Put("task", nil, nil); err == nil || !strings.Contains(err.Error(), "no space left on device") {
			t.Errorf("put: %v", err)
		}
	}
	waitFor(t, "the store", func() bool { return b.openings() > n })
	if _, err := q.Put("task", nil, nil); !errors.Is(err, ErrReopened) || !q.Reopened() {
		t.Errorf("put at places from before: %v", err)
	}
	if l, err := q.List(); err != nil || len(l) != 3 {
		t.Errorf("%d kept, %v", len(l), err)
	}
	put(t, q, 5, 6)
	if l, err := q.List(); err != nil || len(l) != 5 {
		t.Errorf("%d kept, %v", len(l), err)
	}
}

// With a small disk mounted at AGENTYARD_SMALL_DISK (20 MB), it's filled.
func TestDiskFull(t *testing.T) {
	disk := os.Getenv("AGENTYARD_SMALL_DISK")
	if disk == "" {
		t.Skip("set AGENTYARD_SMALL_DISK to a small disk to fill")
	}
	retryEvery = 50 * time.Millisecond
	home, err := os.MkdirTemp(disk, "home")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	dir := filepath.Join(home, "bus")
	ballast := filepath.Join(home, "ballast")
	if err := os.WriteFile(ballast, make([]byte, 4<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	b, _ := open(t, dir)
	q := b.Queue("box")
	kept := 0
	for ; err == nil; kept++ {
		start := time.Now()
		if _, err = q.Put("task", nil, make([]byte, 100_000)); err != nil && time.Since(start) > time.Second {
			t.Errorf("told after %s", time.Since(start))
		}
	}
	kept--
	if !strings.Contains(err.Error(), "no space left") {
		t.Errorf("after %d: %v", kept, err)
	}
	t.Log(kept, err)
	fill, _ := os.Create(filepath.Join(home, "fill"))
	io.Copy(fill, zeros{})
	fill.Close()
	b.Close()
	b, l := open(t, dir) // the daemon starts on the full disk
	if _, err := b.Queue("box").Put("task", nil, make([]byte, 100_000)); err == nil || !strings.Contains(err.Error(), "no space left") {
		t.Errorf("put on a full disk: %v", err)
	}
	waitFor(t, "what it says", func() bool { return strings.Contains(l.String(), "no space left") })
	os.Remove(fill.Name())
	os.Remove(ballast)
	waitFor(t, "the store", func() bool { return b.Trouble() == nil })
	if got, err := b.Queue("box").List(); err != nil || len(got) != kept {
		t.Errorf("%d kept, %d there, %v", kept, len(got), err)
	}
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

// linked is the other end of a link that carries conn: the two ends of
// conn itself wait for each other at every write, which those of a link don't.
func linked(t *testing.T, conn net.Conn) net.Conn {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	far, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	near, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	go func() { io.Copy(near, conn); near.Close() }()
	go func() { io.Copy(conn, near); conn.Close() }()
	return far
}

func (b *Bus) guestConn(t *testing.T, id string) (*nats.Conn, func(), chan error) {
	t.Helper()
	conn, ticket, leave, err := b.Join(id, "h-me")
	if err != nil {
		t.Fatal(err)
	}
	conn = linked(t, conn)
	nc, err := Dial(conn, id, ticket)
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 20)
	nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { errs <- err })
	t.Cleanup(nc.Close)
	return nc, leave, errs
}

// A host that links in writes in its own name only, reads only what's for
// it, and doesn't reach the streams: the server sees to it.
func TestGuestsKeepToTheirNames(t *testing.T) {
	b, _ := open(t, filepath.Join(t.TempDir(), "bus"))
	me, err := b.Connect("h-me")
	if err != nil {
		t.Fatal(err)
	}
	put(t, b.Queue("box"), 1, 1)
	got := make(chan *nats.Msg, 20)
	all, err := me.Subscribe(">", func(m *nats.Msg) { got <- m })
	if err != nil {
		t.Fatal(err)
	}
	defer me.Close()
	me.Flush()
	a, leave, refused := b.guestConn(t, "h-a")
	c, _, _ := b.guestConn(t, "h-c")

	a.Publish(To("h-me", "h-a", "task"), []byte("fine"))
	a.Flush()
	if m := <-got; string(m.Data) != "fine" {
		t.Errorf("%+v", m)
	}
	for _, name := range []string{
		To("h-me", "h-c", "task"), Now("h-me", "h-c", "control"), To("h-c", "h-a", "task"), "out.box.task", Inbox("h-me") + ".x", Inbox("h-c") + ".x",
		"$JS.API.STREAM.INFO.out-box", "$JS.API.STREAM.DELETE.out-box", "$JS.API.STREAM.MSG.GET.out-box", "$JS.API.DIRECT.GET.out-box", "$JS.API.INFO", "$SYS.REQ.SERVER.PING",
	} {
		a.Publish(name, []byte("as another"))
		a.Flush()
		select {
		case err := <-refused:
			if !errors.Is(err, nats.ErrPermissionViolation) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("%s was let through", name)
		}
	}
	for _, name := range []string{">", "to.>", To("h-c", "h-me", "*"), Now("h-c", "h-me", "*"), "_INBOX.>", Inbox("h-c") + ".>", "out.>", "$SYS.>", "$JS.>"} {
		if _, err := a.SubscribeSync(name); err != nil {
			t.Fatal(err)
		}
		a.Flush()
		select {
		case <-refused:
		case <-time.After(5 * time.Second):
			t.Errorf("listens to %s", name)
		}
	}
	select {
	case m := <-got:
		t.Errorf("arrived: %s %q", m.Subject, m.Data)
	default:
	}

	all.Unsubscribe()

	// It answers what it's asked, once.
	c.Subscribe(Now("h-c", "h-me", "*"), func(m *nats.Msg) { m.Respond([]byte("1")); m.Respond([]byte("2")) })
	c.Flush()
	if r, err := me.Request(Now("h-c", "h-me", "login"), nil, 5*time.Second); err != nil || string(r.Data) != "1" {
		t.Errorf("asked: %v %v", r, err)
	}
	if _, err := jetstream.New(a); err != nil {
		t.Fatal(err)
	}

	// Once it has left nothing of it is there.
	if _, err := a.SubscribeSync(Now("h-a", "h-me", "*")); err != nil {
		t.Fatal(err)
	}
	a.Flush()
	leave()
	if _, err := me.Request(Now("h-a", "h-me", "login"), nil, 5*time.Second); !errors.Is(err, nats.ErrNoResponders) {
		t.Errorf("asked one that left: %v", err)
	}
}

func TestWhoIsLetIn(t *testing.T) {
	b, _ := open(t, filepath.Join(t.TempDir(), "bus"))
	for _, id := range []string{"", "*", ">", "h-a.b", "h a", "h-me", strings.Repeat("h", 65)} {
		if _, _, _, err := b.Join(id, "h-me"); err == nil {
			t.Errorf("%q was let in", id)
		}
	}
	try := func(ticket string) error {
		conn, _, leave, err := b.Join("h-a", "h-me")
		if err != nil {
			t.Fatal(err)
		}
		defer leave()
		nc, err := Dial(linked(t, conn), "h-a", ticket)
		if err == nil {
			nc.Close()
		}
		return err
	}
	if err := try("guess"); err == nil {
		t.Error("a ticket that isn't one was taken")
	}
	conn, ticket, leave, _ := b.Join("h-a", "h-me")
	nc, err := Dial(linked(t, conn), "h-a", ticket)
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	if err := try(ticket); err == nil {
		t.Error("a ticket was taken twice")
	}
	leave()
	_, ticket, leave, _ = b.Join("h-a", "h-me")
	leave()
	if err := try(ticket); err == nil {
		t.Error("the ticket of one that left was taken")
	}
	if a := b.srv.Addr(); a != (net.Addr)(nil) {
		t.Errorf("it listens at %v", a)
	}
}
