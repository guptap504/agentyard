package core

import (
	"slices"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/internal/state"
)

// fakeClock runs what's due as the test moves it on.
type fakeClock struct {
	now    time.Duration
	timers []*fakeTimer
}

type fakeTimer struct {
	at   time.Duration
	fn   func()
	done bool
}

func (c *fakeClock) AfterFunc(d time.Duration, fn func()) func() {
	t := &fakeTimer{at: c.now + d, fn: fn}
	c.timers = append(c.timers, t)
	return func() { t.done = true }
}

func (c *fakeClock) advance(d time.Duration) {
	c.now += d
	for _, t := range slices.Clone(c.timers) {
		if !t.done && t.at <= c.now {
			t.done = true
			t.fn()
		}
	}
}

func TestKeepAwake(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	holds := func(when string, want ...string) {
		t.Helper()
		r.Snapshot()
		if got := r.sys.Holds(); !slices.Equal(got, want) {
			t.Errorf("%s: held %q, want %q", when, got, want)
		}
		w := ""
		if len(want) > 0 {
			w = want[0]
		}
		if r.Awake() != w {
			t.Errorf("%s: Awake %q", when, r.Awake())
		}
	}
	const one, two = "agentyard: 1 agent working", "agentyard: 2 agents working"
	holds("by default")
	r.SetKeepAwake(AwakeWorking)
	holds("web works", one)
	r.daemon.SetState("infra@devbox", state.Working, "")
	holds("one on another machine too", two)
	r.daemon.SetState("web", state.Blocked, "")
	holds("a blocked one doesn't count", one)
	r.daemon.SetState("infra@devbox", state.Idle, "")
	holds("the last one stopped", one)
	clock.advance(time.Minute)
	holds("a minute on", one)
	r.daemon.SetState("web", state.Working, "")
	holds("at work again", one)
	clock.advance(5 * time.Minute)
	holds("the first wait no longer counts", one)
	r.daemon.SetState("web", state.Idle, "")
	holds("idle", one)
	clock.advance(awakeLinger - time.Second)
	holds("nearly", one)
	clock.advance(time.Second)
	holds("2 minutes on")

	// The daemon goes away: its agents' states are unknown.
	r.daemon.SetState("web", state.Working, "")
	holds("work", one)
	r.daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Daemon = nil
		m.Snap.Cards = slices.Clone(m.Snap.Cards)
		for i := range m.Snap.Cards {
			m.Snap.Cards[i].State = state.Unknown
		}
	})
	holds("the daemon is away", one)
	clock.advance(awakeLinger)
	holds("still away")

	// Off lets go at once, also in the wait.
	r.daemon.SetState("web", state.Working, "")
	holds("work", one)
	r.daemon.SetState("web", state.Idle, "")
	holds("waiting", one)
	r.SetKeepAwake(AwakeOff)
	holds("off")
	clock.advance(time.Hour)
	holds("off, later")

	r.SetKeepAwake(AwakeAlways)
	holds("always", "agentyard is open")
	r.daemon.SetState("web", state.Working, "")
	holds("always, with one at work", "agentyard is open")
	r.daemon.SetState("web", state.Idle, "")
	r.Snapshot()
	r.SetKeepAwake(AwakeWorking)
	holds("no longer always, nobody works")
	r.SetKeepAwake(AwakeAlways)
	r.Close()
	if h := r.sys.Holds(); len(h) != 0 {
		t.Errorf("held after quitting: %q", h)
	}
	r.SetKeepAwake(AwakeOff)
	r.SetKeepAwake(AwakeAlways)
	if h := r.sys.Holds(); len(h) != 0 {
		t.Errorf("held again after quitting: %q", h)
	}
}

// The lid is held only while the computer is kept awake, once whatever the
// reason, and only if the user chose so.
func TestKeepAwakeClosed(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	held := func(when string, want int) {
		t.Helper()
		r.Snapshot()
		if n := r.sys.LidHolds(); n != want {
			t.Errorf("%s: the lid is held %d times, want %d", when, n, want)
		}
	}
	r.SetKeepAwake(AwakeWorking)
	r.daemon.SetState("web", state.Working, "")
	held("not chosen", 0)
	r.SetKeepAwakeClosed(true)
	held("chosen", 1)
	r.daemon.SetState("infra@devbox", state.Working, "")
	held("another reason", 1)
	r.daemon.SetState("infra@devbox", state.Idle, "")
	r.daemon.SetState("web", state.Idle, "")
	held("the last one just stopped", 1)
	clock.advance(awakeLinger)
	held("2 minutes on", 0)
	r.SetKeepAwake(AwakeAlways)
	held("always", 1)
	r.SetKeepAwakeClosed(false)
	held("no longer chosen", 0)
	r.SetKeepAwakeClosed(true)
	r.SetKeepAwake(AwakeOff)
	held("off", 0)
	r.SetKeepAwake(AwakeAlways)
	r.Close()
	if n := r.sys.LidHolds(); n != 0 {
		t.Errorf("held after quitting: %d", n)
	}
}

// The choice lasts, and "always" holds from the next start on.
func TestKeepAwakeKept(t *testing.T) {
	dir := t.TempDir()
	r := start(t, func(o *Options) { o.StateDir = dir })
	r.SetKeepAwake(AwakeAlways)
	wait(t, "the choice kept", func() bool { return New(Options{StateDir: dir}).KeepAwakeMode() == AwakeAlways })
	n := start(t, func(o *Options) { o.StateDir = dir })
	if len(n.sys.Holds()) != 0 {
		t.Error("held before it runs")
	}
	run(t, n)
	if h := n.sys.Holds(); len(h) != 1 {
		t.Errorf("held %q", h)
	}
}
