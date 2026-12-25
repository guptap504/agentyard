package rexattach

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// msgFilter takes Rex's own messages, ESC _ rex1;<nonce>;<json> ESC \, out
// of the terminal stream and passes every other byte through, across
// chunk boundaries. An APC with another nonce was printed by the program
// (or is kitty graphics), so it passes.
type msgFilter struct {
	marker []byte
	pend   []byte
}

// maxMsg bounds a pending Rex message: past it, the bytes weren't one.
const maxMsg = 64 << 10

var stringTerminator = []byte("\x1b\\")

func newMsgFilter(nonce uint64) *msgFilter {
	return &msgFilter{marker: []byte("\x1b_rex1;" + strconv.FormatUint(nonce, 10) + ";")}
}

// rexMsg is a Rex message's JSON, and where in the program's bytes it came.
type rexMsg struct {
	json json.RawMessage
	at   int
}

// feed returns the program's bytes in b and the Rex messages between them.
func (f *msgFilter) feed(b []byte) (out []byte, msgs []rexMsg) {
	buf := b
	if len(f.pend) > 0 {
		buf = append(f.pend, b...)
		f.pend = nil
	}
	for {
		i := bytes.Index(buf, f.marker)
		if i < 0 {
			k := partialSuffix(buf, f.marker)
			out = append(out, buf[:len(buf)-k]...)
			if k > 0 {
				f.pend = append([]byte(nil), buf[len(buf)-k:]...)
			}
			return out, msgs
		}
		out = append(out, buf[:i]...)
		rest := buf[i+len(f.marker):]
		before, after, ok := bytes.Cut(rest, stringTerminator)
		if !ok {
			if len(rest) > maxMsg {
				out = append(out, buf[i:]...)
				return out, msgs
			}
			f.pend = append([]byte(nil), buf[i:]...)
			return out, msgs
		}
		msgs = append(msgs, rexMsg{json: append(json.RawMessage(nil), before...), at: len(out)})
		buf = after
	}
}

// partialSuffix is the length of the longest proper prefix of m that b
// ends with.
func partialSuffix(b, m []byte) int {
	for k := min(len(m)-1, len(b)); k > 0; k-- {
		if bytes.HasSuffix(b, m[:k]) {
			return k
		}
	}
	return 0
}

// splitSnapshot cuts the stream's start into the Ghostty snapshot, the
// first Rex message (a resize), which ends it, and the bytes after that
// message. It is ok once it has seen the message whole.
func splitSnapshot(pre []byte, nonce uint64) (snap []byte, first json.RawMessage, rest []byte, ok bool) {
	m := newMsgFilter(nonce).marker
	snap, after, ok := bytes.Cut(pre, m)
	if !ok {
		return nil, nil, nil, false
	}
	first, rest, ok = bytes.Cut(after, stringTerminator)
	return snap, first, rest, ok
}

// screenModes tracks the alternate screen from the program's output, so
// detach leaves it only if the program is in it: ?1049l also restores a
// saved cursor, which would put the detach line in the wrong place.
type screenModes struct{ alt bool }

// altModes are the private modes that turn the alternate screen on (h) and
// off (l).
var altModes = []string{"1049", "1047", "47"}

// see reads each output there is, so it only stops at what may be a mode.
func (m *screenModes) see(b []byte) {
	for {
		_, after, ok := bytes.Cut(b, []byte("\x1b[?"))
		if !ok {
			return
		}
		b = after
		for _, n := range altModes {
			if len(b) > len(n) && string(b[:len(n)]) == n && (b[len(n)] == 'h' || b[len(n)] == 'l') {
				m.alt = b[len(n)] == 'h'
			}
		}
	}
}

// ResetModes turns off what a program may have left on in the user's
// terminal: kitty keyboard flags, mouse reporting, bracketed paste, focus
// events, a hidden cursor, a style, modifyOtherKeys.
const ResetModes = "\x1b[<99u" +
	"\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l\x1b[?1015l" +
	"\x1b[?2004l\x1b[?1004l\x1b[?2026l" +
	"\x1b[?25h\x1b[0m\x1b[>4;0m"

// DetachKey is a Ctrl chord that detaches: its legacy byte, and its kitty
// keyboard protocol code point (for when the program turned that on).
type DetachKey struct {
	Name string
	b    byte
	cp   int
	re   *regexp.Regexp
}

// ParseDetachKey reads ctrl-<c> (or ^<c>) for c in a–z, \ ] ^ _ @ [.
// Keys a shell or editor needs (ctrl-c, ctrl-d, ctrl-z…) are allowed but
// unwise; the default is ctrl-\.
func ParseDetachKey(s string) (DetachKey, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	var c string
	switch {
	case strings.HasPrefix(t, "ctrl-"), strings.HasPrefix(t, "ctrl+"):
		c = t[5:]
	case strings.HasPrefix(t, "^"):
		c = t[1:]
	}
	if utf8.RuneCountInString(c) != 1 {
		return DetachKey{}, fmt.Errorf("detach key %q: want ctrl-<key>, such as ctrl-\\ or ctrl-]", s)
	}
	r := c[0]
	var b byte
	switch {
	case r >= 'a' && r <= 'z':
		b = r - 'a' + 1
	case strings.IndexByte("@[\\]^_", r) >= 0:
		b = r & 0x1f
	default:
		return DetachKey{}, fmt.Errorf("detach key %q: want ctrl-<key>, such as ctrl-\\ or ctrl-]", s)
	}
	// kitty: CSI <code point> [: alternates] ; <mods> [: event] [; text] u,
	// mods 5 = ctrl (1 + 4); a press (1) or repeat (2), not a release.
	re := regexp.MustCompile(`\x1b\[` + strconv.Itoa(int(r)) + `(?::\d*)*;5(?::[12])?(?:;[\d:]*)?u`)
	return DetachKey{Name: "ctrl-" + string(r), b: b, cp: int(r), re: re}, nil
}

// find returns where the detach key starts in b, or -1.
func (k DetachKey) find(b []byte) int {
	i := bytes.IndexByte(b, k.b)
	if loc := k.re.FindIndex(b); loc != nil && (i < 0 || loc[0] < i) {
		i = loc[0]
	}
	return i
}

// splitUTF8 returns b without a trailing incomplete UTF-8 character, and
// that tail, so a character is never split across two writes.
func splitUTF8(b []byte) (whole, tail []byte) {
	for k := 1; k <= utf8.UTFMax && k <= len(b); k++ {
		c := b[len(b)-k]
		if utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-k:]) && c >= 0xc0 {
				return b[:len(b)-k], b[len(b)-k:]
			}
			return b, nil
		}
	}
	return b, nil
}
