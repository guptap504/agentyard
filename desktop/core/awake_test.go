package core

import (
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native/nativetest"
	"github.com/guptap504/agentyard/internal/registry"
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

// allIdle has every agent idle.
func allIdle(r *rig) {
	r.daemon.Update(func(m *coretest.Mesh) {
		m.Snap.Cards = slices.Clone(m.Snap.Cards)
		for i := range m.Snap.Cards {
			m.Snap.Cards[i].State, m.Snap.Cards[i].StateReason = state.Idle, nil
		}
	})
}

// held says what's held once the mesh has been read again.
func held(t *testing.T, r *rig, when string, want ...string) {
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

const (
	one    = "agentyard: 1 agent working"
	two    = "agentyard: 2 agents working"
	linger = "agentyard: an agent was at work less than 2 minutes ago"
)

func TestKeepAwake(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	allIdle(r)
	holds := func(when string, want ...string) { t.Helper(); held(t, r, when, want...) }
	r.daemon.SetState("web", state.Working, "")
	holds("by default")
	r.SetKeepAwake(AwakeWorking)
	holds("web works", one)
	r.daemon.SetState("infra@devbox", state.Working, "")
	holds("one on another machine too", two)
	r.daemon.SetState("web", state.Blocked, "")
	holds("a blocked one", "agentyard: 1 agent working, 1 waiting for you")
	r.daemon.SetState("web", state.Idle, "")
	holds("an idle one doesn't count", one)
	r.daemon.SetState("infra@devbox", state.Idle, "")
	holds("the last one stopped", linger)
	clock.advance(time.Minute)
	holds("a minute on", linger)
	r.daemon.SetState("web", state.Working, "")
	holds("at work again", one)
	r.daemon.SetState("web", state.Idle, "")
	holds("idle again", linger)
	clock.advance(awakeLinger - time.Second)
	holds("the first wait no longer counts", linger)
	clock.advance(time.Second)
	holds("2 minutes on")

	// Off lets go at once, also in the wait.
	r.daemon.SetState("web", state.Working, "")
	holds("work", one)
	r.daemon.SetState("web", state.Idle, "")
	holds("waiting", linger)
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

// Every state either holds for as long as it lasts, or lets go 2 minutes after
// the agent worked.
func TestKeepAwakeStates(t *testing.T) {
	says := map[state.State]string{
		state.Working: one, state.Waiting: "agentyard: 1 agent waiting for background work", state.Blocked: "agentyard: 1 agent waiting for you",
		state.Starting: "agentyard: 1 agent starting", state.Building: "agentyard: 1 agent starting",
	}
	for _, s := range state.All {
		clock := &fakeClock{}
		r := start(t, func(o *Options) { o.Clock = clock })
		allIdle(r)
		r.SetKeepAwake(AwakeWorking)
		r.daemon.SetState("web", s, "")
		if why := says[s]; why != "" {
			held(t, r, string(s), why)
			clock.advance(24 * time.Hour)
			held(t, r, string(s)+", a day on", why)
			continue
		}
		held(t, r, string(s))
		r.daemon.SetState("web", state.Working, "")
		held(t, r, "working", one)
		r.daemon.SetState("web", s, "")
		held(t, r, string(s)+" after work", linger)
		clock.advance(awakeLinger - time.Second)
		held(t, r, string(s)+", nearly 2 minutes", linger)
		clock.advance(time.Second)
		held(t, r, string(s)+", 2 minutes")
	}
}

// The 2 minutes begin when the agent is idle, not when its turn ends.
func TestKeepAwakeThroughWaiting(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	allIdle(r)
	r.SetKeepAwake(AwakeWorking)
	r.daemon.SetState("web", state.Working, "")
	held(t, r, "working", one)
	r.daemon.SetState("web", state.Waiting, "")
	held(t, r, "waiting", "agentyard: 1 agent waiting for background work")
	clock.advance(time.Hour)
	held(t, r, "still waiting", "agentyard: 1 agent waiting for background work")
	r.daemon.SetState("web", state.Idle, "")
	held(t, r, "idle", linger)
	clock.advance(awakeLinger - time.Second)
	held(t, r, "nearly", linger)
	clock.advance(time.Second)
	held(t, r, "2 minutes on")
}

// A daemon that's away for less than 2 minutes, or doesn't answer, ends
// nothing; one that's gone doesn't hold for good.
func TestKeepAwakeDaemonAway(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	allIdle(r)
	r.SetKeepAwake(AwakeWorking)
	unknown := func(on bool) {
		r.daemon.Gone(on)
		s := state.Working
		if on {
			s = state.Unknown
		}
		r.daemon.SetState("web", s, "")
	}
	silent := func(on bool) {
		var err error
		if on {
			err = errors.New("the daemon doesn't answer")
		}
		r.daemon.Fail("Snapshot", err)
	}
	for how, away := range map[string]func(bool){"away": unknown, "silent": silent} {
		r.daemon.SetState("web", state.Working, "")
		held(t, r, how+": work", one)
		away(true)
		held(t, r, how, linger)
		clock.advance(awakeLinger - time.Second)
		held(t, r, how+", nearly 2 minutes", linger)
		away(false)
		held(t, r, how+": back", one)
		clock.advance(time.Hour)
		held(t, r, how+": back, an hour on", one)
		away(true)
		held(t, r, how+" again", linger)
		clock.advance(awakeLinger)
		held(t, r, how+" for good")
		away(false)
	}
}

// A mesh.yaml with a typo hides the agents, but the daemon still says how
// they are.
func TestKeepAwakeMeshUnread(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	allIdle(r)
	r.SetKeepAwake(AwakeWorking)
	held(t, r, "idle")
	r.daemon.Fail("Snapshot", errors.New("mesh.yaml: a typo"))
	live := func(s state.State) {
		r.daemon.Update(func(m *coretest.Mesh) { m.Snap.Live = map[string]registry.Live{"web": {State: s}} })
	}
	live(state.Working)
	held(t, r, "it begins to work", one)
	clock.advance(time.Hour)
	held(t, r, "works on", one)
	live(state.Idle)
	held(t, r, "idle", linger)
	clock.advance(awakeLinger)
	held(t, r, "2 minutes on")
}

// sysLog says in which order the system was asked, and has KeepAwake wait for
// the main thread if there's one, as MyGo's does.
type sysLog struct {
	*nativetest.Fake
	main chan func()
	mu   sync.Mutex
	did  []string
}

func (s *sysLog) KeepAwake(reason string) func() {
	if s.main != nil {
		done := make(chan struct{})
		s.main <- func() { close(done) }
		<-done
	}
	release := s.Fake.KeepAwake(reason)
	s.log("hold " + reason)
	return func() { release(); s.log("free " + reason) }
}

func (s *sysLog) log(what string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.did = append(s.did, what)
}

// The system is asked on the main thread, which may be setting the choice at
// that moment: neither waits for the other.
func TestKeepAwakeFromTheMainThread(t *testing.T) {
	sys := &sysLog{main: make(chan func())}
	r := start(t, func(o *Options) { sys.Fake = o.System.(*nativetest.Fake); o.System = sys })
	allIdle(r)
	r.SetKeepAwake(AwakeWorking)
	r.daemon.SetState("web", state.Working, "")
	read := make(chan struct{})
	go func() { r.Snapshot(); close(read) }()
	fn := <-sys.main // the read holds the computer awake, once the main thread gets to it
	set := make(chan struct{})
	go func() { r.SetKeepAwake(AwakeOff); close(set) }() // what the main thread does first
	select {
	case <-set:
	case <-time.After(5 * time.Second):
		t.Error("the main thread hangs")
	}
	fn()
	<-read
	<-set
	if h := r.sys.Holds(); len(h) != 0 || r.Awake() != "" {
		t.Errorf("held %q, %q, though it's off", h, r.Awake())
	}
	if e := events[AwakeChanged](r); len(e) == 0 || e[len(e)-1] != (AwakeChanged{Mode: AwakeOff}) {
		t.Errorf("the last word is %+v", e)
	}
}

// For another reason the computer is held before the last hold goes, and
// after a sleep it's held anew: Windows ended the hold.
func TestKeepAwakeWithoutAGap(t *testing.T) {
	sys := &sysLog{}
	r := start(t, func(o *Options) { sys.Fake = o.System.(*nativetest.Fake); o.System = sys })
	allIdle(r)
	r.SetKeepAwake(AwakeWorking)
	did := func(when string, want ...string) {
		t.Helper()
		r.Snapshot()
		sys.mu.Lock()
		defer sys.mu.Unlock()
		if !slices.Equal(sys.did, want) {
			t.Errorf("%s: %q, want %q", when, sys.did, want)
		}
		sys.did = nil
	}
	r.daemon.SetState("web", state.Working, "")
	did("work", "hold "+one)
	r.daemon.SetState("api", state.Working, "")
	did("two", "hold "+two, "free "+one)
	did("nothing new")
	run(t, r)
	did("it runs")
	r.sys.Wake()
	did("it woke up", "hold "+two, "free "+two)
	r.SetKeepAwake(AwakeOff)
	did("off", "free "+two)
	r.sys.Wake()
	did("off, and it woke up")
}

// The lid is held only while the computer is kept awake, once whatever the
// reason, and only if the user chose so.
func TestKeepAwakeClosed(t *testing.T) {
	clock := &fakeClock{}
	r := start(t, func(o *Options) { o.Clock = clock })
	allIdle(r)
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
