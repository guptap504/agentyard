package term

import (
	"bytes"
	"io"
	"slices"
	"time"
)

var (
	// earlyFor is how old the first key typed before the window showed may
	// be for it to still get them.
	earlyFor = 10 * time.Second
	// enterWait is the pause around an Enter among them: agents take text
	// with an Enter in it, all at once, for a paste.
	enterWait = 300 * time.Millisecond
)

// early is what the user typed before the terminal first showed its window,
// which takes a moment, on another machine a few: text, Enter and Backspace.
// Any other key's meaning depends on what's on the screen, so with one of
// those nothing is kept, only said (unsent). Guarded by Terminal.mu.
type early struct {
	keys   [][]byte
	since  time.Time // the first one's
	to     *Target   // the window that they were typed for
	asks   bool      // Target.Asks: they're an answer to nothing the user saw
	off    bool      // nothing is kept: the window has shown, or a key says no
	typing bool      // typeEarly hands them over; later keys queue behind
}

// take keeps p, if it's to be kept or has to wait for those before it.
func (e *early) take(p []byte, live bool) bool {
	switch {
	case e.typing:
	case live || e.off:
		return false
	case !plain(p) || len(e.keys) > maxKept:
		return false
	case len(e.keys) == 0:
		e.since = time.Now()
	}
	e.keys = append(e.keys, bytes.Clone(p))
	return true
}

// plain: characters, as they're typed or pasted, one Enter or one Backspace.
func plain(p []byte) bool {
	return len(p) == 1 && (p[0] == '\r' || p[0] == 0x7f) || !bytes.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r >= 0x7f && r < 0xa0 })
}

// goesTo says which window an attach is to: another than the first one's
// doesn't get them (none).
func (e *early) goesTo(t Target) (none [][]byte) {
	e.asks = t.Asks
	t.Addr, t.Asks = "", false // another way to the same one
	if e.to == nil {
		e.to = &t
	} else if *e.to != t {
		return e.drop()
	}
	return nil
}

// drop keeps nothing from now on, and gives what it had.
func (e *early) drop() [][]byte {
	k := e.keys
	e.keys, e.off = nil, true
	return k
}

// ready says, as the window first shows, whether there's something to type,
// or what's too old for it, or an answer to what nobody saw. Enters alone, as
// of a button pressed twice, are nothing to tell of then.
func (e *early) ready() (typing bool, old [][]byte) {
	if !e.off && (e.asks || time.Since(e.since) > earlyFor) {
		if old = e.drop(); !slices.ContainsFunc(old, func(k []byte) bool { return string(k) != "\r" }) {
			old = nil
		}
	}
	e.off = true
	e.typing = len(e.keys) > 0
	return e.typing, old
}

// typeEarly types them, in order, then those typed meanwhile.
func (t *Terminal) typeEarly(in io.Writer) {
	for {
		t.mu.Lock()
		if len(t.early.keys) == 0 {
			t.early.typing = false
			t.mu.Unlock()
			return
		}
		k := t.early.keys[0]
		t.early.keys = t.early.keys[1:]
		t.mu.Unlock()
		enter := len(k) == 1 && k[0] == '\r'
		if enter {
			time.Sleep(enterWait)
		}
		if _, err := in.Write(k); err != nil { // the window is gone again
			t.mu.Lock()
			for _, k := range append([][]byte{k}, t.early.keys...) {
				t.lose(k)
			}
			t.early.keys, t.early.typing = nil, false
			t.mu.Unlock()
			return
		}
		if enter {
			time.Sleep(enterWait)
		}
	}
}
