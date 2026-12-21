package main

import (
	"context"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/ui"
)

// eventsBackend is a daemon whose event stream is subs, one channel per
// subscription; past them, a subscription waits for the end.
type eventsBackend struct {
	ui.Backend
	mu   sync.Mutex
	subs []chan progress.Event
}

func (b *eventsBackend) Events(ctx context.Context) (<-chan progress.Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.subs) == 0 {
		ch := make(chan progress.Event)
		go func() { <-ctx.Done(); close(ch) }()
		return ch, nil
	}
	ch := b.subs[0]
	b.subs = b.subs[1:]
	return ch, nil
}

// The cue that an agent's tabs changed goes to the page as
// "windows-changed", only for an agent open here and never as progress;
// a new subscription (the daemon restarted) sends one for every open agent.
func TestWindowsChanged(t *testing.T) {
	old := eventsRetry
	eventsRetry = time.Millisecond
	defer func() { eventsRetry = old }()

	first := make(chan progress.Event, 4)
	first <- progress.Event{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabsChanged}
	first <- progress.Event{Agent: "y@b", Op: progress.OpTabs, Step: progress.StepTabsChanged}
	first <- progress.Event{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabs, Msg: "opened window dev"}
	close(first)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{b: &eventsBackend{subs: []chan progress.Event{first}}, ctx: ctx, cancel: cancel,
		targets: map[string]cli.Target{"web": {}, "api": {}}}
	var mu sync.Mutex
	var got []string
	s.tap = func(name string, data any) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "windows-changed":
			got = append(got, name+" "+data.(string))
		case "progress":
			got = append(got, name+" "+data.(Event).Step)
		}
	}
	done := make(chan struct{})
	go func() { s.followProgress(); close(done) }()

	want := []string{
		"windows-changed api", "windows-changed web", // the first subscription
		"windows-changed web", // y@b isn't open here
		"progress tabs",
		"windows-changed api", "windows-changed web", // subscribed again
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= len(want) || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(got) != len(want) {
		t.Fatalf("pushed %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("pushed %q, want %q", got, want)
		}
	}
}

// The daemon's ports.changed cue goes to the page as "tabstate-changed"
// for an agent open here; the broker's own tabs.state cue goes nowhere
// (the daemon reads it first); neither is progress.
func TestTabStateChanged(t *testing.T) {
	old := eventsRetry
	eventsRetry = time.Millisecond
	defer func() { eventsRetry = old }()
	first := make(chan progress.Event, 4)
	first <- progress.Event{Agent: "web", Op: progress.OpTabs, Step: progress.StepTabState}
	first <- progress.Event{Agent: "web", Op: progress.OpPorts, Step: progress.StepPortsChanged}
	first <- progress.Event{Agent: "y@b", Op: progress.OpPorts, Step: progress.StepPortsChanged}
	first <- progress.Event{Agent: "web", Op: progress.OpPorts, Step: progress.StepPort, Msg: "port 5173 opened by vite"}
	close(first)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{b: &eventsBackend{subs: []chan progress.Event{first}}, ctx: ctx, cancel: cancel,
		targets: map[string]cli.Target{"web": {}}}
	var mu sync.Mutex
	var got []string
	s.tap = func(name string, data any) {
		mu.Lock()
		defer mu.Unlock()
		switch name {
		case "tabstate-changed":
			got = append(got, name+" "+data.(string))
		case "progress":
			got = append(got, name+" "+data.(Event).Step)
		}
	}
	done := make(chan struct{})
	go func() { s.followProgress(); close(done) }()
	want := []string{"tabstate-changed web", "tabstate-changed web", "progress port", "tabstate-changed web"}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= len(want) || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	mu.Lock()
	defer mu.Unlock()
	if len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestLoopbackURL(t *testing.T) {
	for raw, ok := range map[string]bool{
		"http://localhost:5173": true, "http://127.0.0.1:8080/x": true, "http://[::1]:3000": true,
		"http://10.0.0.5:5173": false, "file:///etc/passwd": false, "http://localhost": false,
		"http://me@localhost:80": false, "javascript:alert(1)": false,
	} {
		if loopbackURL(raw) != ok {
			t.Errorf("%s: %v", raw, !ok)
		}
	}
}
