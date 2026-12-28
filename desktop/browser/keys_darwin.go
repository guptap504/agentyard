package browser

import (
	"unicode"

	"github.com/egoist/mygo/ui"
)

// macOS's keys that type nothing, by their codes (Carbon's kVK_*).
var codes = map[uint16]ui.Key{
	0x24: ui.KeyEnter, 0x4c: ui.KeyEnter, 0x30: ui.KeyTab, 0x31: ui.KeySpace, 0x33: ui.KeyBackspace, 0x35: ui.KeyEscape,
	0x75: ui.KeyDelete, 0x73: ui.KeyHome, 0x77: ui.KeyEnd, 0x74: ui.KeyPageUp, 0x79: ui.KeyPageDown,
	0x7b: ui.KeyLeft, 0x7c: ui.KeyRight, 0x7d: ui.KeyDown, 0x7e: ui.KeyUp,
	0x7a: ui.KeyF1, 0x78: ui.KeyF2, 0x63: ui.KeyF3, 0x76: ui.KeyF4, 0x60: ui.KeyF5, 0x61: ui.KeyF6, 0x62: ui.KeyF7, 0x64: ui.KeyF8,
	0x65: ui.KeyF9, 0x6d: ui.KeyF10, 0x67: ui.KeyF11, 0x6f: ui.KeyF12,
}

var signs = map[rune]ui.Key{
	'-': ui.KeyMinus, '_': ui.KeyMinus, '=': ui.KeyEqual, '+': ui.KeyEqual, ',': ui.KeyComma, '.': ui.KeyPeriod, '/': ui.KeySlash, '?': ui.KeySlash,
	';': ui.KeySemicolon, '\'': ui.KeyQuote, '[': ui.KeyBracketLeft, '{': ui.KeyBracketLeft, ']': ui.KeyBracketRight, '}': ui.KeyBracketRight,
	'\\': ui.KeyBackslash, '`': ui.KeyBackquote,
}

// keyOf is a key as the app's shortcuts know it; typed is what it types
// without its modifiers.
func keyOf(code uint16, typed string) ui.Key {
	if k, ok := codes[code]; ok {
		return k
	}
	for _, r := range typed {
		r = unicode.ToLower(r)
		switch {
		case r >= 'a' && r <= 'z':
			return ui.KeyA + ui.Key(r-'a')
		case r == '0':
			return ui.Key0
		case r >= '1' && r <= '9':
			return ui.Key1 + ui.Key(r-'1')
		}
		return signs[r]
	}
	return ui.KeyUnknown
}

// NSEvent's modifier flags.
const (
	flagCaps    = 1 << 16
	flagShift   = 1 << 17
	flagControl = 1 << 18
	flagOption  = 1 << 19
	flagCommand = 1 << 20
	flagKeypad  = 1 << 21
)

func modifiers(flags uint64) ui.Modifiers {
	var m ui.Modifiers
	for bit, x := range map[uint64]ui.Modifiers{flagShift: ui.Shift, flagControl: ui.Ctrl, flagOption: ui.Alt, flagCommand: ui.Cmd} {
		if flags&bit != 0 {
			m |= x
		}
	}
	return m
}

// CEF's flags (cef_event_flags_t).
const (
	cefLeft    = 1 << 4
	cefMiddle  = 1 << 5
	cefRight   = 1 << 6
	cefKeypad  = 1 << 9
	cefRepeat  = 1 << 13
	cefPrecise = 1 << 14
)

func cefFlags(flags uint64) uint32 {
	var m uint32
	for bit, x := range map[uint64]uint32{flagCaps: 1 << 0, flagShift: 1 << 1, flagControl: 1 << 2, flagOption: 1 << 3, flagCommand: 1 << 7, flagKeypad: cefKeypad} {
		if flags&bit != 0 {
			m |= x
		}
	}
	return m
}

// cursors are AppKit's for Chromium's (cef_cursor_type_t); the arrow for the
// rest.
var cursors = map[int]string{
	1: "crosshairCursor", 2: "pointingHandCursor", 3: "IBeamCursor",
	6: "resizeLeftRightCursor", 13: "resizeLeftRightCursor", 15: "resizeLeftRightCursor", 18: "resizeLeftRightCursor",
	7: "resizeUpDownCursor", 10: "resizeUpDownCursor", 14: "resizeUpDownCursor", 19: "resizeUpDownCursor",
	29: "openHandCursor", 41: "openHandCursor", 42: "closedHandCursor", 30: "IBeamCursorForVerticalLayout", 32: "contextualMenuCursor", 33: "dragLinkCursor",
	35: "operationNotAllowedCursor", 38: "operationNotAllowedCursor", 36: "dragCopyCursor", 39: "zoomInCursor", 40: "zoomOutCursor",
}

const noCursor = 37 // the page draws its own
