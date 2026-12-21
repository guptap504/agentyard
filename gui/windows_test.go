package main

import (
	"context"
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
