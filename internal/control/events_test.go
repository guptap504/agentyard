package control

import (
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/progress"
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
	if _, err := st.conn.Write([]byte{'\n'}); !errors.Is(err, net.ErrClosed) {
		t.Errorf("its connection is still open: %v", err)
	}
}

// replayDaemon also remembers events, resets agents and reloads config.
type replayDaemon struct {
	progressDaemon
	resets  []string
	reloads *int
}

func (d replayDaemon) SubscribeEventsReplay(agents []string, r progress.Replay) (<-chan progress.Event, func()) {
	return d.hub.SubscribeReplay(agents, r)
}

func (d *replayDaemon) ResetAgent(_ context.Context, agent string) (ResetResult, error) {
	if agent == "running" {
		return ResetResult{}, errors.New("running is idle: agentyard stop running first")
	}
	d.resets = append(d.resets, agent)
	return ResetResult{Failed: []string{"t-1"}, Cancelled: []string{}, Dropped: []string{"t-2"}}, nil
}

func (d *replayDaemon) ReloadConfig() { *d.reloads++ }

// EventsReplay starts with the remembered events (since, or the last n),
// then the live ones; a plain Events replays nothing. Reset goes through,
// and every request reloads the config first.
func TestEventsReplayResetReload(t *testing.T) {
	hub := &progress.Hub{}
	n := 0
	d := &replayDaemon{fakeDaemon: &fakeDaemon{}, hub: hub, reloads: &n}
	now := time.Now()
	hub.Emit(progress.Event{Time: now.Add(-time.Hour), Agent: "backend", Op: progress.OpTasks, Step: progress.StepTaskCreated, Status: progress.Start, Msg: "old"})
	hub.Emit(progress.Event{Time: now.Add(-time.Minute), Agent: "backend", Op: progress.OpTasks, Step: progress.StepTaskReplied, Status: progress.OK, Msg: "recent",
		Detail: map[string]any{"from": "frontend", "to": "backend"}})
	dir := serveDaemon(t, d)
	c, err := Dial(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	next := func(st *EventStream) progress.Event {
		t.Helper()
		select {
		case e := <-st.C:
			return e
		case <-ctx.Done():
			t.Fatal("no event")
		}
		return progress.Event{}
	}
	st, err := c.EventsReplay(ctx, []string{"frontend"}, 10*time.Minute, 0)
	if err != nil {
		t.Fatal(err)
	}
	if e := next(st); e.Msg != "recent" {
		t.Errorf("replayed %q", e.Msg)
	}
	hub.Emit(progress.Event{Time: now, Agent: "frontend", Step: progress.StepSpec, Status: progress.OK, Msg: "live"})
	if e := next(st); e.Msg != "live" {
		t.Errorf("then %q", e.Msg)
	}
	st.Close()
	st, err = c.EventsReplay(ctx, nil, 0, 1)
	if err != nil {
		t.Fatal(err)
	}
	if e := next(st); e.Msg != "live" {
		t.Errorf("last 1 = %q", e.Msg)
	}
	st.Close()
	st, _ = c.Events(ctx, nil)
	hub.Emit(progress.Event{Time: now, Agent: "x", Step: progress.StepSpec, Status: progress.OK, Msg: "only"})
	if e := next(st); e.Msg != "only" {
		t.Errorf("plain Events replayed: %q", e.Msg)
	}
	st.Close()

	r, err := c.Reset(ctx, "backend")
	if err != nil || len(r.Failed) != 1 || r.Dropped[0] != "t-2" || len(d.resets) != 1 {
		t.Errorf("reset = %+v, %v", r, err)
	}
	if _, err := c.Reset(ctx, "running"); err == nil || err.Error() != "running is idle: agentyard stop running first" {
		t.Errorf("reset of a running agent: %v", err)
	}
	if n < 5 {
		t.Errorf("%d reloads for 5 requests", n)
	}
	// A daemon that can't reset says so.
	plain := serveDaemon(t, &fakeDaemon{})
	c2, _ := Dial(ctx, plain)
	if _, err := c2.Reset(ctx, "backend"); err == nil || err.Error() != "unknown method reset" {
		t.Errorf("old daemon: %v", err)
	}
}
