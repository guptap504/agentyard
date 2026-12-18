package rexattach

import (
	"strconv"
	"strings"
	"unicode/utf8"
)

// match returns where the key starts in b and how many bytes it takes,
// or -1: its legacy byte, or its kitty keyboard protocol encoding.
func (k DetachKey) match(b []byte) (i, n int) {
	i, n = -1, 0
	for j, c := range b {
		if c == k.b {
			i, n = j, 1
			break
		}
	}
	if k.re != nil {
		if loc := k.re.FindIndex(b); loc != nil && (i < 0 || loc[0] < i) {
			i, n = loc[0], loc[1]-loc[0]
		}
	}
	return i, n
}

// is reports whether a decoded key name is this ctrl chord.
func (k DetachKey) is(name string) bool {
	return k.Name != "" && name == "ctrl+"+string(rune(k.cp))
}

// DecodeKey reads the first key in b from a terminal in raw mode, in the
// names rexattach binds ("n", "N", "?", "tab", "esc", "up", "ctrl+]"…; ""
// for a key with no name here). n is how many bytes it took, 0 if b holds
// only the start of a key. A kitty key release is reported as such.
func DecodeKey(b []byte) (name string, n int, release bool) {
	k, n := decodeKey(b)
	return k.name, n, k.release
}

// keyEvent is one key read from the user's terminal, in either encoding.
type keyEvent struct {
	name    string // "n", "N", "1", "?", "tab", "esc", "up", "ctrl+]"…; "" unknown
	release bool   // a kitty key release: not a press
}

// decodeKey reads the first key in b: a legacy byte or escape sequence, or
// a kitty keyboard protocol CSI … u. It returns how many bytes it took; 0
// means b holds only the start of a sequence (read more).
func decodeKey(b []byte) (keyEvent, int) {
	if len(b) == 0 {
		return keyEvent{}, 0
	}
	c := b[0]
	switch {
	case c == 0x1b:
		if len(b) == 1 {
			return keyEvent{name: "esc"}, 1
		}
		switch b[1] {
		case '[':
			return decodeCSI(b)
		case 'O': // SS3: arrows in application cursor mode
			if len(b) < 3 {
				return keyEvent{}, 0
			}
			return keyEvent{name: arrow(b[2])}, 3
		case 0x1b:
			return keyEvent{name: "esc"}, 1
		}
		_, n := decodeKey(b[1:]) // alt+key: not a binding
		if n == 0 {
			return keyEvent{}, 0
		}
		return keyEvent{}, 1 + n
	case c == '\t':
		return keyEvent{name: "tab"}, 1
	case c == '\r' || c == '\n':
		return keyEvent{name: "enter"}, 1
	case c == ' ':
		return keyEvent{name: "space"}, 1
	case c == 0x7f || c == 0x08:
		return keyEvent{name: "backspace"}, 1
	case c >= 1 && c <= 26:
		return keyEvent{name: "ctrl+" + string(rune(c+0x60))}, 1
	case c < 0x20:
		return keyEvent{name: "ctrl+" + string(rune(c|0x40))}, 1
	case c < 0x80:
		return keyEvent{name: string(rune(c))}, 1
	}
	if !utf8.FullRune(b) {
		return keyEvent{}, 0
	}
	r, n := utf8.DecodeRune(b)
	return keyEvent{name: string(r)}, n
}

// decodeCSI reads ESC [ params final: a kitty key (final u), an arrow, or
// shift-tab (Z); anything else is an unknown key of the right length.
func decodeCSI(b []byte) (keyEvent, int) {
	i := 2
	for i < len(b) && b[i] >= 0x20 && b[i] <= 0x3f {
		i++
	}
	if i >= len(b) {
		return keyEvent{}, 0
	}
	final, params, n := b[i], string(b[2:i]), i+1
	if final < 0x40 || final > 0x7e {
		return keyEvent{}, n // not a CSI after all: drop what was read
	}
	fields := strings.Split(params, ";")
	mods, event := 1, 1
	if len(fields) > 1 {
		mm := strings.Split(fields[1], ":")
		mods, _ = strconv.Atoi(mm[0])
		if len(mm) > 1 {
			event, _ = strconv.Atoi(mm[1])
		}
	}
	ev := keyEvent{release: event == 3}
	switch final {
	case 'u':
		cps := strings.Split(fields[0], ":")
		cp, err := strconv.Atoi(cps[0])
		if err != nil {
			return ev, n
		}
		shifted := 0
		if len(cps) > 1 && cps[1] != "" {
			shifted, _ = strconv.Atoi(cps[1])
		}
		ev.name = kittyName(cp, shifted, max(0, mods-1))
	case 'A', 'B', 'C', 'D':
		if mods <= 1 {
			ev.name = arrow(final)
		}
	case 'Z':
		ev.name = "shift+tab"
	}
	return ev, n
}

func arrow(c byte) string {
	switch c {
	case 'A':
		return "up"
	case 'B':
		return "down"
	case 'C':
		return "right"
	case 'D':
		return "left"
	}
	return ""
}

// usShift is what shift makes of a key on a US layout, for kitty's "all
// keys as escape codes" mode without alternate keys.
var usShift = map[rune]rune{
	'1': '!', '2': '@', '3': '#', '4': '$', '5': '%', '6': '^', '7': '&', '8': '*', '9': '(', '0': ')',
	'-': '_', '=': '+', '[': '{', ']': '}', '\\': '|', ';': ':', '\'': '"', ',': '<', '.': '>', '/': '?', '`': '~',
}

// kittyName names a kitty key: its code point, the shifted key if the
// terminal reported it, and the modifier bits (1 shift, 2 alt, 4 ctrl).
func kittyName(cp, shifted, mods int) string {
	const shift, alt, ctrl = 1, 2, 4
	switch cp {
	case 9:
		if mods&shift != 0 {
			return "shift+tab"
		}
		return "tab"
	case 13:
		return "enter"
	case 27:
		return "esc"
	case 32:
		if mods&^shift == 0 {
			return "space"
		}
	case 127:
		return "backspace"
	}
	if cp < 0x20 || cp > utf8.MaxRune || (cp >= 57344 && cp <= 63743) { // functional keys (private use)
		return ""
	}
	if mods&alt != 0 {
		return ""
	}
	r := rune(cp)
	if mods&shift != 0 {
		switch {
		case shifted > 0:
			r = rune(shifted)
		case r >= 'a' && r <= 'z':
			r -= 32
		case usShift[r] != 0:
			r = usShift[r]
		}
	}
	if mods&ctrl != 0 {
		return "ctrl+" + string(r)
	}
	return string(r)
}
