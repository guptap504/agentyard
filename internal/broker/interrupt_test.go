package broker

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// snag has one call of a start hang, the first time it's made.
type snag struct {
	mu   sync.Mutex
	at   string
	deaf bool // it doesn't end with its context either, until the test does
	in   chan struct{}
	over chan struct{}
}

func (s *snag) reach(ctx context.Context, op string) error {
	s.mu.Lock()
	hit := s.at == op
	if hit {
		s.at = ""
		close(s.in)
	}
	s.mu.Unlock()
	if !hit {
		return nil
	}
	if s.deaf {
		<-s.over
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.over:
		return context.Canceled
	}
}

type snagVM struct {
	*fake.VM
	s *snag
}

func (v snagVM) Machine(ctx context.Context, n string) (driver.Machine, error) {
	if err := v.s.reach(ctx, "look"); err != nil {
		return driver.Machine{}, err
	}
	return v.VM.Machine(ctx, n)
}

func (v snagVM) Create(ctx context.Context, argv []string) error {
	if err := v.s.reach(ctx, "create"); err != nil {
		return err
	}
	return v.VM.Create(ctx, argv)
}

func (v snagVM) Start(ctx context.Context, n string) error {
	if err := v.s.reach(ctx, "start"); err != nil {
		return err
	}
	return v.VM.Start(ctx, n)
}

type snagRex struct {
	*fake.Rex
	s *snag
}

func (r snagRex) FindSession(ctx context.Context, l string) (string, bool, error) {
	if err := r.s.reach(ctx, "session"); err != nil {
		return "", false, err
	}
	return r.Rex.FindSession(ctx, l)
}

func (r snagRex) NewSession(ctx context.Context, argv []string) (driver.Block, error) {
	if err := r.s.reach(ctx, "window"); err != nil {
		return driver.Block{}, err
	}
	return r.Rex.NewSession(ctx, argv)
}

type snagHarness struct {
	*fake.Harness
	s *snag
}

func (x snagHarness) Render(ctx context.Context, s *spec.Spec, p *spec.Plan, created bool) error {
	if err := x.s.reach(ctx, "render"); err != nil {
		return err
	}
	return x.Harness.Render(ctx, s, p, created)
}

func newSnag(t *testing.T, at string) (*harness, *snag) {
	s := &snag{at: at, in: make(chan struct{}), over: make(chan struct{})}
	h := newHarness(t, func(h *harness, c *Config) {
		c.VM, c.Rex, c.Harness = snagVM{h.vm, s}, snagRex{h.rex, s}, snagHarness{h.hn, s}
	})
	t.Cleanup(sync.OnceFunc(func() { close(s.over) }))
	return h, s
}

var snags = []string{"look", "create", "start", "render", "session", "window"}

// A step of a start that never ends, with nobody there to stop it: the agent
// isn't left at starting.
func TestStartThatHangs(t *testing.T) {
	for _, at := range snags {
		t.Run(at, func(t *testing.T) {
			h, s := newSnag(t, at)
			if err := h.b.Up("backend"); err != nil {
				t.Fatal(err)
			}
			over := make(chan struct{})
			go func() { h.advance(3 * time.Second); close(over) }()
			select {
			case <-s.in:
			case <-time.After(5 * time.Second):
				t.Fatal("it never got there")
			}
			go h.advance(2 * time.Hour)
			end := time.Now().Add(3 * time.Second)
			for time.Now().Before(end) && (h.state("backend") == state.Starting || h.state("backend") == state.Building || h.state("backend") == state.Stopped) {
				time.Sleep(10 * time.Millisecond)
			}
			t.Logf("after 2 hours: %s", h.state("backend"))
			if st := h.state("backend"); st == state.Starting || st == state.Building {
				t.Errorf("left at %s", st)
			}
		})
	}
}
