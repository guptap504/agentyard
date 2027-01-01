package term

import (
	"bytes"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/crash"
)

// Unsent is what the user typed that didn't get to the window, as the
// connection was gone or the window didn't show yet: Keys of them. The first
// may have arrived all the same. Again says that Resend can type them now.
type Unsent struct {
	Keys  int
	Again bool
}

var (
	// burstGap is the pause that ends typing which began before the window
	// showed: until then the rest of it is lost too. An Enter that came
	// through without the arrow before it would choose something else.
	burstGap = 700 * time.Millisecond
	// burstMax is how long that lasts at most: a key held down has no pause.
	burstMax = 3 * time.Second
	// seenAfter is how long a question has to be on screen for a key to be an
	// answer to it. One coding agent drops an arrow in the first 0.1 to 0.2
	// seconds of its question, in any terminal, and takes the Enter after it.
	seenAfter = 400 * time.Millisecond
)

// maxKept is how many writes of typed keys are kept.
const maxKept = 1000

// unsent is Unsent as it's gathered. Guarded by Terminal.mu.
type unsent struct {
	keys  [][]byte // as typed, unless blind
	n     int
	blind bool // some mean something only with the screen of then
	told  bool // the user knows of them
	last  time.Time
}

// lose takes p, typed and not sent. mu is held.
func (t *Terminal) lose(p []byte) {
	u := &t.unsent
	switch {
	case t.closed || t.state == Ended || report(p):
		return
	case u.told:
		*u = unsent{}
	}
	u.last = time.Now()
	if u.blind = u.blind || !plain(p) || len(u.keys) >= maxKept; u.blind {
		u.keys = nil
	} else {
		u.keys = append(u.keys, bytes.Clone(p))
	}
	if plain(p) {
		u.n += utf8.RuneCount(p)
	} else {
		u.n++
	}
}

// report: the terminal's own word on the mouse or the focus, that nobody typed.
func report(p []byte) bool {
	return bytes.HasPrefix(p, []byte("\x1b[<")) || bytes.HasPrefix(p, []byte("\x1b[M")) || string(p) == "\x1b[I" || string(p) == "\x1b[O"
}

// goesOn says that what's typed now, with the window on screen, goes on from
// keys that were lost. mu is held.
func (t *Terminal) goesOn() bool { return t.unsent.n > 0 && !t.unsent.told }

// unseen says that the window may ask something and has only just shown. mu is
// held.
func (t *Terminal) unseen() bool { return t.early.asks && time.Since(t.liveAt) < seenAfter }

// tellUnsent says what was lost, now that the window shows and the typing
// that began before has paused.
func (t *Terminal) tellUnsent() {
	t.mu.Lock()
	u := &t.unsent
	if t.closed || t.in == nil || !t.goesOn() { // away again: told once it's back
		t.mu.Unlock()
		return
	}
	if wait := min(burstGap-time.Since(u.last), burstMax-time.Since(t.liveAt)); wait > 0 {
		t.mu.Unlock()
		crash.AfterFunc(wait, t.tellUnsent)
		return
	}
	is := Unsent{Keys: u.n, Again: !u.blind}
	u.told = true
	t.mu.Unlock()
	if t.o.OnUnsent != nil {
		t.o.OnUnsent(is)
	}
}

// typedOn: the user goes on typing, so what was lost has its place no more.
// It says whether to tell that (Again is false from now on). mu is held.
func (t *Terminal) typedOn(p []byte) (is Unsent, tell bool) {
	u := &t.unsent
	if !u.told || u.blind || report(p) {
		return Unsent{}, false
	}
	u.keys, u.blind = nil, true
	return Unsent{Keys: u.n}, true
}

// Resend types what OnUnsent told of into the window, or with again false
// forgets it.
func (t *Terminal) Resend(again bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	keys, in := t.unsent.keys, t.typist
	switch {
	case !again:
		t.unsent = unsent{}
		return
	case len(keys) == 0:
		return
	case t.in == nil:
		t.unsent.told = false // it dropped again: ask again
		return
	}
	t.unsent = unsent{}
	t.early.keys = append(t.early.keys, keys...)
	if !t.early.typing {
		t.early.typing = true
		crash.Go(func() { t.typeEarly(in) })
	}
}
