package rexattach

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
)

// Typing reports what you type into an agent's own window to the daemon
// (control.MethodKeys), which is how agentyard knows you're at the pane,
// that you left text in its input box unsent, and that you answered a
// prompt: it never reads the screen for those. Report is called with
// whether the last key sent or cleared the input (Enter, Ctrl-C), from one
// goroutine, in order, at most once per Every, the latest always sent.
// What the terminal answers by itself (focus, mouse, replies to queries)
// isn't typing and isn't reported.
type Typing struct {
	report func(ended bool)
	every  time.Duration

	mu     sync.Mutex
	ended  bool // the latest keys' word
	dirty  bool // keys since the last report
	wake   chan struct{}
	done   chan struct{}
	closed bool
}

// NewTyping starts a Typing that calls report at most once per every (0:
// 250 ms). Close stops it.
func NewTyping(report func(ended bool), every time.Duration) *Typing {
	if every <= 0 {
		every = 250 * time.Millisecond
	}
	t := &Typing{report: report, every: every, wake: make(chan struct{}, 1), done: make(chan struct{})}
	crash.Go(t.run)
	return t
}

// Keys takes one chunk of input to the window (Options.Typed).
func (t *Typing) Keys(b []byte) {
	typed, ended := Classify(b)
	if !typed {
		return
	}
	t.mu.Lock()
	t.ended, t.dirty = ended, true
	t.mu.Unlock()
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

// Close stops reporting; keys typed since the last report are dropped.
func (t *Typing) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.closed {
		t.closed = true
		close(t.done)
	}
}

func (t *Typing) run() {
	for {
		select {
		case <-t.done:
			return
		case <-t.wake:
		}
		t.mu.Lock()
		ended, dirty := t.ended, t.dirty
		t.dirty = false
		t.mu.Unlock()
		if dirty {
			t.report(ended)
		}
		select {
		case <-t.done:
			return
		case <-time.After(t.every):
		}
	}
}

// Classify says whether b, input to a terminal, holds keys a person typed,
// and whether the last of them sends or clears the input line: Enter or
// Ctrl-C, as plain bytes or kitty keyboard protocol sequences. Focus
// reports, mouse reports and the terminal's answers to queries (device
// attributes, cursor position, mode reports, colors, kitty's flags) are
// not keys.
func Classify(b []byte) (typed, ended bool) {
	s := string(b)
	key := func(e bool) { typed, ended = true, e }
	for i := 0; i < len(s); {
		c := s[i]
		if c != 0x1b {
			key(c == '\r' || c == '\n' || c == 0x03)
			i++
			continue
		}
		if i+1 >= len(s) { // Esc alone
			key(false)
			i++
			continue
		}
		switch s[i+1] {
		case '[':
			j := i + 2
			if strings.HasPrefix(s[j:], "M") && j+4 <= len(s) { // X10 mouse: CSI M and three bytes
				i = j + 4
				continue
			}
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			if j >= len(s) {
				i = len(s)
				continue
			}
			params, final := s[i+2:j], s[j]
			i = j + 1
			if isKey, e := csiKey(params, final); isKey {
				key(e)
			}
		case ']', 'P', '_', '^', 'X': // OSC, DCS, APC, PM, SOS: the terminal's answers
			end := strings.Index(s[i+2:], "\x1b\\")
			bel := strings.IndexByte(s[i+2:], 0x07)
			switch {
			case bel >= 0 && (end < 0 || bel < end):
				i += 2 + bel + 1
			case end >= 0:
				i += 2 + end + 2
			default:
				i = len(s)
			}
		case 'O': // SS3: F1–F4, arrows in application mode
			key(false)
			i += min(3, len(s)-i)
		default: // Alt and a key
			key(false)
			i += 2
		}
	}
	return typed, ended
}

// csiKey says whether CSI params final is a key, and whether it's Enter or
// Ctrl-C.
func csiKey(params string, final byte) (isKey, ended bool) {
	if params != "" && strings.ContainsAny(params[:1], "?<>=") {
		return false, false // answers (DA, DECRPM, kitty's flags) and SGR mouse
	}
	switch final {
	case 'u': // kitty keyboard protocol: code[:alternates];mods[:event]
		f := strings.Split(params, ";")
		code, _ := strconv.Atoi(strings.Split(f[0], ":")[0])
		mods := 1
		if len(f) > 1 {
			mods, _ = strconv.Atoi(strings.Split(f[1], ":")[0])
		}
		if len(f) > 1 && strings.Contains(f[1], ":3") {
			return false, false // a key's release
		}
		ctrl := mods > 0 && (mods-1)&4 != 0
		return true, code == 13 && !ctrl || code == 99 && ctrl
	case '~', 'A', 'B', 'C', 'D', 'H', 'F', 'P', 'Q', 'S', 'Z':
		return true, false // function keys, arrows, Home/End, Delete, paste marks
	}
	return false, false // focus (I, O), cursor position (R), window reports (t) and the rest
}
