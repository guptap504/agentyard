package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

var _ registry.Watcher = (*Client)(nil)

type fakeDaemon struct {
	mu       sync.Mutex
	live     map[string]registry.Live
	subs     []func(string, registry.Live)
	accepted []string
}

func (d *fakeDaemon) Live(context.Context) (map[string]registry.Live, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.live, nil
}

func (d *fakeDaemon) Subscribe(fn func(string, registry.Live)) func() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.subs = append(d.subs, fn)
	return func() {}
}

func (d *fakeDaemon) set(addr string, st state.State) {
	d.mu.Lock()
	l := registry.Live{State: st, Inbox: &registry.Inbox{}}
	d.live[addr] = l
	subs := d.subs
	d.mu.Unlock()
	for _, fn := range subs {
		fn(addr, l)
	}
}

func (d *fakeDaemon) subscribers() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.subs)
}

func (d *fakeDaemon) Tasks() []wire.Task {
	return []wire.Task{{TaskID: "t-1", Status: wire.TaskWorking, From: "frontend", To: "backend"}}
}

func (d *fakeDaemon) Accept(task string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.accepted = append(d.accepted, task)
	return nil
}
func (d *fakeDaemon) Approve(task string) error {
	return fmt.Errorf("task %s isn't awaiting approval", task)
}
func (d *fakeDaemon) Deny(string) error { return nil }

func serve(t *testing.T) (*fakeDaemon, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "smc") // short: unix socket paths are capped
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	d := &fakeDaemon{live: map[string]registry.Live{"backend": {State: state.Idle, Inbox: &registry.Inbox{Queued: 1}}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, ln, d)
	return d, dir
}

func TestNoDaemon(t *testing.T) {
	if _, err := Dial(context.Background(), t.TempDir()); !errors.Is(err, registry.ErrNoDaemon) {
		t.Fatalf("err = %v", err)
	}
}

func TestLiveStatusAccept(t *testing.T) {
	d, dir := serve(t)
	ctx := context.Background()
	c, err := Dial(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	live, err := c.Live(ctx)
	if err != nil || live["backend"].State != state.Idle || live["backend"].Inbox.Queued != 1 {
		t.Fatalf("live = %+v, %v", live, err)
	}
	st, err := c.Status(ctx)
	if err != nil || len(st.Tasks) != 1 || st.Tasks[0].TaskID != "t-1" || st.Live["backend"].State != state.Idle {
		t.Fatalf("status = %+v, %v", st, err)
	}
	if err := c.Accept(ctx, "t-1"); err != nil || d.accepted[0] != "t-1" {
		t.Fatalf("accept: %v %v", err, d.accepted)
	}
	if err := c.Approve(ctx, "t-2"); err == nil || err.Error() != "task t-2 isn't awaiting approval" {
		t.Fatalf("approve: %v", err)
	}
}

func TestWatch(t *testing.T) {
	d, dir := serve(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c, err := Dial(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	cards := []registry.Card{{Name: "backend", Address: "backend"}}
	got := make(chan registry.Card, 4)
	done := make(chan error, 1)
	go func() {
		done <- c.Watch(ctx, cards, func(card registry.Card) error { got <- card; return nil })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for d.subscribers() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	d.set("frontend", state.Working) // not in cards: skipped
	d.set("backend", state.Working)
	select {
	case card := <-got:
		if card.Address != "backend" || card.State != state.Working {
			t.Fatalf("card = %+v", card)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no change arrived")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Watch after cancel = %v", err)
	}
}

func TestDaemonOlder(t *testing.T) {
	for _, c := range []struct {
		d    *DaemonInfo
		mine string
		want bool
	}{
		{nil, "abc", false},
		{&DaemonInfo{Build: "abc"}, "abc", false},
		{&DaemonInfo{Build: "abd"}, "abc", true},
		{&DaemonInfo{}, "abc", true}, // predates build IDs
		{&DaemonInfo{Build: "abc"}, "", false},
	} {
		if got := c.d.Older(c.mine); got != c.want {
			t.Errorf("%+v.Older(%q) = %v", c.d, c.mine, got)
		}
	}
}

// A daemon that takes connections and answers nothing is said to be stuck,
// whatever is asked of it; one busy with a long request isn't.
func TestStuckDaemon(t *testing.T) {
	dir, err := os.MkdirTemp("", "ay") // short enough for a socket's path
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	l, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	var answers atomic.Bool
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				m, err := wire.NewReader(conn).Next()
				if err != nil || !answers.Load() {
					time.Sleep(3 * time.Second)
					return
				}
				if m.Method != MethodStatus {
					time.Sleep(400 * time.Millisecond)
				}
				r, _ := wire.NewResult(m.ID, struct{}{})
				wire.NewWriter(conn).Send(r)
			}()
		}
	}()
	c, err := Dial(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	c.answerIn, c.probeEvery = 100*time.Millisecond, 20*time.Millisecond
	if _, err := c.Status(context.Background()); !errors.Is(err, ErrStuck) {
		t.Errorf("status: %v", err)
	}
	if err := c.Stop(context.Background(), "web"); !errors.Is(err, ErrStuck) {
		t.Errorf("stop: %v", err)
	}
	answers.Store(true)
	if err := c.Stop(context.Background(), "web"); err != nil {
		t.Errorf("a long one: %v", err)
	}
}

// What isn't a daemon at its socket is told as that, not as bad JSON.
func TestStrangerAtTheSocket(t *testing.T) {
	for says, want := range map[string]string{
		"HTTP/1.1 400 Bad Request\r\n\r\n":             "isn't an agentyard daemon",
		`{"jsonrpc":"2.0","id":1,"result":[1]}` + "\n": "isn't one this version knows",
		"": "stopped, or is restarting",
	} {
		dir, err := os.MkdirTemp("", "ay")
		if err != nil {
			t.Fatal(err)
		}
		defer os.RemoveAll(dir)
		l, err := net.Listen("unix", SocketPath(dir))
		if err != nil {
			t.Skip(err)
		}
		defer l.Close()
		go func() {
			for {
				conn, err := l.Accept()
				if err != nil {
					return
				}
				go func() { wire.NewReader(conn).Next(); conn.Write([]byte(says)); conn.Close() }()
			}
		}()
		c, err := Dial(t.Context(), dir)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.Status(t.Context()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v", says, err)
		}
		// Only what does something asks whether it was done.
		if err := c.Stop(t.Context(), "web"); says == "" && (err == nil || !strings.Contains(err.Error(), "before it answered: see whether that was done")) {
			t.Errorf("stop: %v", err)
		}
	}
}
