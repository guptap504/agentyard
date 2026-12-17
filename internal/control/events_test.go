package control

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/smolmesh/smolmesh/internal/progress"
)

// progressDaemon is a fakeDaemon that streams progress from a Hub.
type progressDaemon struct {
	*fakeDaemon
	hub *progress.Hub
}

func (d progressDaemon) SubscribeEvents(agents []string) (<-chan progress.Event, func()) {
	return d.hub.Subscribe(agents)
}

func serveDaemon(t *testing.T, d Daemon) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "smc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go Serve(ctx, ln, d)
	return dir
}

// Events: subscribed before it returns (so the caller's request can't
// race its events), filtered by agent, in order; the stream ends when the
// daemon goes away, and the hub forgets the subscriber.
func TestEvents(t *testing.T) {
	hub := &progress.Hub{}
	d := progressDaemon{fakeDaemon: &fakeDaemon{}, hub: hub}
	dir := serveDaemon(t, d)
	c, err := Dial(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	st, err := c.Events(ctx, []string{"backend"})
	if err != nil {
		t.Fatal(err)
	}
	if n := hub.Subscribers(); n != 1 {
		t.Fatalf("subscribers after Events returned = %d", n)
	}
	at := time.Date(2026, 12, 17, 18, 35, 0, 0, time.UTC)
	hub.Emit(progress.Event{Time: at, Agent: "frontend", Step: progress.StepSpec, Status: progress.OK})
	hub.Emit(progress.Event{Time: at, Agent: "backend", Op: progress.OpUp, Step: progress.StepSpec, Status: progress.OK, Msg: "claude"})
	hub.Emit(progress.Event{Time: at, Agent: "backend", Op: progress.OpUp, Step: progress.StepReady, Status: progress.OK, Msg: "idle and ready",
		Detail: map[string]any{"state": "idle"}, Elapsed: 1500 * time.Millisecond})
	var got []progress.Event
	for len(got) < 2 {
		select {
		case e := <-st.C:
			got = append(got, e)
		case <-ctx.Done():
			t.Fatalf("got %v", got)
		}
	}
	if got[0].Msg != "claude" || got[1].Step != progress.StepReady || got[1].Elapsed != 1500*time.Millisecond || got[1].Str("state") != "idle" || !got[1].Time.Equal(at) {
		t.Errorf("events = %+v", got)
	}
	st.Close()
	for range st.C {
	}
	if err := st.Err(); err != nil {
		t.Errorf("after Close: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for hub.Subscribers() != 0 && time.Now().Before(deadline) {
		hub.Emit(progress.Event{Agent: "backend"}) // a send notices the closed connection
		time.Sleep(10 * time.Millisecond)
	}
	if n := hub.Subscribers(); n != 0 {
		t.Errorf("subscribers after close = %d", n)
	}
}

// A daemon that can't stream progress (an older one) says so with
// ErrUnsupported, so the CLI falls back to polling.
func TestEventsUnsupported(t *testing.T) {
	dir := serveDaemon(t, &fakeDaemon{})
	c, err := Dial(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Events(context.Background(), nil); !errors.Is(err, progress.ErrUnsupported) {
		t.Errorf("err = %v", err)
	}
}

// The daemon going away ends the stream with an error.
func TestEventsDaemonGone(t *testing.T) {
	hub := &progress.Hub{}
	dir, err := os.MkdirTemp("", "smc")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	ln, err := net.Listen("unix", SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	sctx, stop := context.WithCancel(context.Background())
	go Serve(sctx, ln, progressDaemon{fakeDaemon: &fakeDaemon{}, hub: hub})
	c, _ := Dial(context.Background(), dir)
	st, err := c.Events(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	select {
	case _, ok := <-st.C:
		if ok {
			t.Fatal("an event from a stopped daemon")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the stream didn't end")
	}
	if err := st.Err(); err == nil {
		t.Error("no error when the daemon went away")
	}
}
