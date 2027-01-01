package term

import (
	"context"
	"errors"
	"testing"
	"time"
)

// What's typed in the first moments, before the window shows, gets there in
// order, with what's typed right after; not what was typed for another
// window, too long ago, or with a key that needs the screen.
func TestTypedBeforeTheWindowShows(t *testing.T) {
	wait := enterWait
	defer func() { enterWait = wait }()
	enterWait = 20 * time.Millisecond
	for _, c := range []struct {
		name  string
		keys  []string
		other bool          // another window by the time it connects
		wait  time.Duration // how long earlyFor is
		want  string
	}{
		{name: "in order", keys: []string{"h", "e", "y", "\x7f", "\r"}, want: "hey\x7f\rlater"},
		{name: "nothing", want: "later"},
		{name: "another window", keys: []string{"a", "\r"}, other: true, want: "later"},
		{name: "long ago", keys: []string{"a", "\r"}, wait: time.Nanosecond, want: "later"},
		{name: "an arrow", keys: []string{"a", "\x1b[A", "\r"}, want: "later"},
		{name: "pasted lines", keys: []string{"rm a\rrm b\r"}, want: "later"},
	} {
		t.Run(c.name, func(t *testing.T) {
			quick(t)
			long := earlyFor
			defer func() { earlyFor = long }()
			if c.wait > 0 {
				earlyFor = c.wait
			}
			f := newFake(t)
			f.refuse = errors.New("not yet")
			window := "1"
			r := start(t, f, func(o *Options) {
				o.Target = func(context.Context) (Target, error) {
					return Target{Session: "s", Window: get(f, func() string { return window })}, nil
				}
			})
			r.wait("a try", func() bool { return get(f, func() int { return f.attaches }) > 0 })
			typist := newConn(r.Terminal)
			for _, k := range c.keys {
				typist.Write([]byte(k))
			}
			if c.other {
				f.mu.Lock()
				window = "2"
				n := f.attaches
				f.mu.Unlock()
				// The next try may have looked before that.
				r.wait("a try of the other", func() bool { return get(f, func() int { return f.attaches }) >= n+2 })
			}
			f.setRefuse(nil)
			r.live()
			typist.Write([]byte("later"))
			if got := r.sent("later"); got != c.want {
				t.Errorf("the program got %q, want %q", got, c.want)
			}
		})
	}
}
