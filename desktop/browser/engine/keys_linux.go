package main

import (
	"unicode"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// CEF names a key by what it types on an American keyboard. Pages are told of
// one that types something else by the DevTools protocol.

// typing are the keys that type, by X11's codes: what they're called by their
// place, and what they type on an American keyboard, also with Shift.
var typing = map[int]struct {
	code        string
	plain, with rune
}{
	49: {"Backquote", '`', '~'}, 20: {"Minus", '-', '_'}, 21: {"Equal", '=', '+'}, 34: {"BracketLeft", '[', '{'}, 35: {"BracketRight", ']', '}'},
	51: {"Backslash", '\\', '|'}, 47: {"Semicolon", ';', ':'}, 48: {"Quote", '\'', '"'}, 59: {"Comma", ',', '<'}, 60: {"Period", '.', '>'}, 61: {"Slash", '/', '?'},
	94: {"IntlBackslash", 0, 0}, 97: {"IntlRo", 0, 0}, 132: {"IntlYen", 0, 0},
}

func init() {
	for y, row := range []struct {
		from int
		keys string
	}{{24, "QWERTYUIOP"}, {38, "ASDFGHJKL"}, {52, "ZXCVBNM"}, {10, "1234567890"}} {
		for i, r := range row.keys {
			x := typing[row.from+i]
			if y < 3 {
				x.code, x.plain, x.with = "Key"+string(r), unicode.ToLower(r), r
			} else {
				x.code, x.plain, x.with = "Digit"+string(r), r, rune("!@#$%^&*()"[i])
			}
			typing[row.from+i] = x
		}
	}
}

// foreign tells a page of a key, if it types what it doesn't in America.
func (e *engine) foreign(p *page, k wire.Command) bool {
	at, ok := typing[k.Native]
	if !ok {
		return false
	}
	name := p.down[k.Native]
	if k.On {
		delete(p.down, k.Native)
		usual := at.plain
		if k.Mods&(1<<1) != 0 {
			usual = at.with
		}
		if c := rune(k.Char); c < ' ' || c == usual || k.Mods&1 != 0 && unicode.ToLower(c) == at.plain {
			return false
		}
		name = string(rune(k.Char))
		if p.down == nil {
			p.down = map[int]string{}
		}
		p.down[k.Native] = name
	}
	if name == "" {
		return false
	}
	if !k.On {
		delete(p.down, k.Native)
	}
	x := strokeOf(k)
	x.Key, x.Code, x.Number = name, at.code, k.VK
	p.send("Input.dispatchKeyEvent", x)
	return true
}
