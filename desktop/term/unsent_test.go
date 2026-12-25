package term

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// What's typed as the connection drops, and while it's away, is told once the
// window is back, never typed by itself, and typed again if the user says so.
func TestUnsentIsTold(t *testing.T) {
	quick(t)
	wait := enterWait
	defer func() { enterWait = wait }()
	enterWait = time.Millisecond
	for _, c := range []struct {
		name string
		keys []string // while it's away
		want Unsent
		then func(r *rig)
		sent string // what the program gets of them, before "end"
	}{
		{name: "again", keys: []string{"l", "s", "\r"}, want: Unsent{4, true}, then: func(r *rig) { r.Resend(true); r.Resend(true) }, sent: "xls\r"},
		{name: "forgotten", keys: []string{"é"}, want: Unsent{2, true}, then: func(r *rig) { r.Resend(false); r.Resend(true) }},
		{name: "an arrow among them", keys: []string{"a", "\x1b[A", "b"}, want: Unsent{4, false}, then: func(r *rig) { r.Resend(true) }},
		{name: "the mouse and the focus", keys: []string{"\x1b[<35;1;1M", "\x1b[I", "\x1b[O", "a"}, want: Unsent{2, true}, then: func(r *rig) { r.Resend(false) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t)
			var mu sync.Mutex
			var told []Unsent
			r := start(t, f, func(o *Options) {
				o.OnUnsent = func(u Unsent) { mu.Lock(); told = append(told, u); mu.Unlock() }
			})
			saw := func() []Unsent { mu.Lock(); defer mu.Unlock(); return slices.Clone(told) }
			r.live()
			typist := newConn(r.Terminal)
			typist.Write([]byte("before"))
			r.sent("before")
			f.setRefuse(errors.New("away"))
			f.opts().Unsent([]byte("x")) // under way as it dropped
			f.drop()
			r.wait("it to be away", func() bool { return r.State() == Retrying })
			for _, k := range c.keys {
				typist.Write([]byte(k))
			}
			if got := saw(); got != nil {
				t.Errorf("told while it's away: %v", got)
			}
			f.setRefuse(nil)
			r.live()
			r.wait("the word", func() bool { return len(saw()) > 0 })
			if got := r.quiet(); got != "" {
				t.Errorf("typed by itself: %q", got)
			}
			c.then(r)
			r.wait("the typing", func() bool { r.Terminal.mu.Lock(); defer r.Terminal.mu.Unlock(); return !r.early.typing })
			typist.Write([]byte("end"))
			if got := r.sent("end"); got != c.sent+"end" {
				t.Errorf("the program got %q, want %q", got, c.sent+"end")
			}
			if got := saw(); !slices.Equal(got, []Unsent{c.want}) {
				t.Errorf("told %v, want %v", got, c.want)
			}
			// It drops again with nothing typed: there's nothing to tell.
			f.drop()
			r.wait("it to be back", func() bool { return get(f, func() bool { return f.attaches > 2 && f.o != nil }) && r.State() == Live })
			r.quiet()
			if got := saw(); len(got) != 1 {
				t.Errorf("told %v", got)
			}
		})
	}
}

// Typed on, it's too late to type them again: they'd come after.
func TestUnsentTooLate(t *testing.T) {
	quick(t)
	f := newFake(t)
	told := make(chan Unsent, 9)
	r := start(t, f, func(o *Options) { o.OnUnsent = func(u Unsent) { told <- u } })
	r.live()
	f.opts().Unsent([]byte("x"))
	f.drop()
	if u := <-told; u != (Unsent{1, true}) {
		t.Fatalf("told %v", u)
	}
	typist := newConn(r.Terminal)
	typist.Write([]byte("\x1b[I")) // nobody typed that
	typist.Write([]byte("on"))
	if u := <-told; u != (Unsent{1, false}) {
		t.Errorf("then %v", u)
	}
	r.Resend(true)
	typist.Write([]byte("end"))
	if got := r.sent("end"); got != "\x1b[Ionend" {
		t.Errorf("the program got %q", got)
	}
}

// Keys from before the window first showed that can't be typed into it are
// told too, and those of a window that's over aren't.
func TestUnsentEarlyAndEnded(t *testing.T) {
	quick(t)
	f := newFake(t)
	f.refuse = errors.New("not yet")
	told := make(chan Unsent, 9)
	r := start(t, f, func(o *Options) { o.OnUnsent = func(u Unsent) { told <- u } })
	typist := newConn(r.Terminal)
	typist.Write([]byte("a"))
	typist.Write([]byte("\x1b[A"))
	f.setRefuse(nil)
	r.live()
	if u := <-told; u != (Unsent{2, false}) {
		t.Errorf("told %v", u)
	}
	f.opts().Unsent([]byte("exit\r"))
	f.finish(result{res: rexattach.Result{Closed: true, Reason: "the program exited (code 0)"}})
	r.wait("the end", func() bool { return r.State() == Ended })
	typist.Write([]byte("a"))
	r.Terminal.mu.Lock()
	defer r.Terminal.mu.Unlock()
	if r.unsent.n != 0 {
		t.Errorf("%d keys kept for a window that's over", r.unsent.n)
	}
}

// Down and Enter, the answer to "1. No 2. Yes": the window shows between the
// two, and the Enter alone would have said No. What goes on from keys that
// were lost is lost with them, and all of it is told; after a pause it's the
// user's answer to what's on screen.
func TestHalfAnAnswerIsNone(t *testing.T) {
	quick(t)
	burstGap = 150 * time.Millisecond
	f := newFake(t)
	f.refuse = errors.New("not yet")
	told := make(chan Unsent, 9)
	r := start(t, f, func(o *Options) { o.OnUnsent = func(u Unsent) { told <- u } })
	typist := newConn(r.Terminal)
	typist.Write([]byte("\x1b[B"))
	f.setRefuse(nil)
	r.live()
	typist.Write([]byte("\x1b[I")) // the terminal's own word gets through
	typist.Write([]byte("\r"))
	if u := <-told; u != (Unsent{2, false}) {
		t.Errorf("told %v", u)
	}
	typist.Write([]byte("\x1b[B"))
	typist.Write([]byte("\r"))
	if got := r.sent("\r"); got != "\x1b[I\x1b[B\r" {
		t.Errorf("the program got %q", got)
	}
}

// The same as the window has only just shown: what's typed answers nothing
// that the user has read. In a window that asks nothing it's typed.
func TestTypedBeforeItsRead(t *testing.T) {
	quick(t)
	long := seenAfter
	defer func() { seenAfter = long }()
	seenAfter = time.Hour
	for _, asks := range []bool{true, false} {
		f := newFake(t)
		told := make(chan Unsent, 9)
		r := start(t, f, func(o *Options) {
			o.OnUnsent = func(u Unsent) { told <- u }
			o.Target = func(context.Context) (Target, error) { return Target{Session: "s", Window: "1", Asks: asks}, nil }
		})
		r.live()
		typist := newConn(r.Terminal)
		typist.Write([]byte("\x1b[B"))
		if !asks {
			r.sent("\x1b[B")
			continue
		}
		if u := <-told; u != (Unsent{1, false}) {
			t.Errorf("told %v", u)
		}
		if got := r.quiet(); got != "" {
			t.Errorf("the program got %q", got)
		}
	}
}

// A key held down has no pause: it gets through in the end.
func TestUnsentKeyHeldDown(t *testing.T) {
	quick(t)
	long := burstMax
	defer func() { burstMax = long }()
	burstGap, burstMax = time.Hour, 50*time.Millisecond
	f := newFake(t)
	f.refuse = errors.New("not yet")
	r := start(t, f, nil)
	typist := newConn(r.Terminal)
	typist.Write([]byte("\x1b[B"))
	f.setRefuse(nil)
	r.live()
	r.wait("a key to get through", func() bool { typist.Write([]byte("\x1b[B")); return get(f, func() int { return f.in.Len() }) > 0 })
}

// What was typed before a window that may ask something isn't typed into it:
// "fix it" and Enter would choose what's marked. The user may still say so.
func TestNotTypedIntoAQuestion(t *testing.T) {
	quick(t)
	for _, c := range []struct {
		keys []string
		want Unsent
	}{{[]string{"o", "k", "\r"}, Unsent{3, true}}, {[]string{"\r", "\r"}, Unsent{}}} {
		f := newFake(t)
		f.refuse = errors.New("not yet")
		told := make(chan Unsent, 9)
		r := start(t, f, func(o *Options) {
			o.OnUnsent = func(u Unsent) { told <- u }
			o.Target = func(context.Context) (Target, error) { return Target{Session: "s", Window: "1", Asks: true}, nil }
		})
		typist := newConn(r.Terminal)
		for _, k := range c.keys {
			typist.Write([]byte(k))
		}
		f.setRefuse(nil)
		r.live()
		if got := r.quiet(); got != "" {
			t.Errorf("%q: the program got %q", c.keys, got)
		}
		select {
		case u := <-told:
			if u != c.want {
				t.Errorf("%q: told %v", c.keys, u)
			}
		default:
			if c.want.Keys > 0 {
				t.Errorf("%q: not told", c.keys)
			}
		}
	}
}
