package main

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/ui"
)

// downBackend is a daemon whose down blocks until release, counting the
// starts (each would start a daemon again) asked for meanwhile.
type downBackend struct {
	ui.Backend
	mu      sync.Mutex
	inDown  chan struct{}
	release chan struct{}
	starts  int
}

func (b *downBackend) Down(_ context.Context, say func(string)) error {
	close(b.inDown)
	<-b.release
	return nil
}

func (b *downBackend) Start(context.Context, []string) (map[string]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.starts++
	return nil, nil
}

func (b *downBackend) Restart(context.Context, string) error { return b.countStart() }
func (b *downBackend) Stop(context.Context, string) error    { return b.countStart() }
func (b *downBackend) countStart() error {
	_, err := b.Start(context.Background(), nil)
	return err
}

// While Stop agentyard… runs, what the page asks of an agent (it may
// still show one running) is refused: each would start a daemon again.
func TestNothingStartsADaemonWhileStopping(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := &downBackend{inDown: make(chan struct{}), release: make(chan struct{})}
	s := &Service{b: b, ctx: ctx, cancel: cancel}
	done := make(chan error, 1)
	go func() { done <- s.StopAgentyard() }()
	<-b.inDown

	if _, err := s.Open("web"); !errors.Is(err, errStopping) {
		t.Errorf("open: %v", err)
	}
	if _, err := s.NewShell("web"); !errors.Is(err, errStopping) {
		t.Errorf("shell: %v", err)
	}
	if _, err := s.Start(nil); !errors.Is(err, errStopping) {
		t.Errorf("start: %v", err)
	}
	if err := s.Restart("web"); !errors.Is(err, errStopping) {
		t.Errorf("restart: %v", err)
	}
	if err := s.Stop("web"); !errors.Is(err, errStopping) {
		t.Errorf("stop: %v", err)
	}
	if err := s.StopAgentyard(); !errors.Is(err, errStopping) {
		t.Errorf("a second Stop agentyard…: %v", err)
	}
	close(b.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if b.starts != 0 {
		t.Errorf("%d starts reached the daemon while it stopped", b.starts)
	}
}
