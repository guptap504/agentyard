package drive

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"unicode/utf8"
)

// named are the keys that have a name: their number on the web, and what they
// type.
var named = map[string]struct {
	key    string
	number int
	text   string
}{
	"enter": {"Enter", 13, "\r"}, "tab": {"Tab", 9, ""}, "escape": {"Escape", 27, ""}, "esc": {"Escape", 27, ""}, "backspace": {"Backspace", 8, ""},
	"delete": {"Delete", 46, ""}, "space": {" ", 32, " "}, "home": {"Home", 36, ""}, "end": {"End", 35, ""}, "pageup": {"PageUp", 33, ""}, "pagedown": {"PageDown", 34, ""},
	"arrowleft": {"ArrowLeft", 37, ""}, "arrowup": {"ArrowUp", 38, ""}, "arrowright": {"ArrowRight", 39, ""}, "arrowdown": {"ArrowDown", 40, ""},
	"left": {"ArrowLeft", 37, ""}, "up": {"ArrowUp", 38, ""}, "right": {"ArrowRight", 39, ""}, "down": {"ArrowDown", 40, ""},
	"f1": {"F1", 112, ""}, "f2": {"F2", 113, ""}, "f3": {"F3", 114, ""}, "f4": {"F4", 115, ""}, "f5": {"F5", 116, ""}, "f6": {"F6", 117, ""},
	"f7": {"F7", 118, ""}, "f8": {"F8", 119, ""}, "f9": {"F9", 120, ""}, "f10": {"F10", 121, ""}, "f11": {"F11", 122, ""}, "f12": {"F12", 123, ""},
}

const (
	alt     = 1
	control = 2
	command = 4
	shift   = 8
)

// stroke is a key with its modifiers, as "Control+Shift+K".
type stroke struct {
	key, code, text string
	number, mods    int
	commands        []string
}

func parse(keys string) (stroke, error) {
	var k stroke
	rest := keys
	for {
		name, after, ok := strings.Cut(rest, "+")
		if !ok || after == "" { // "+" itself, and "Control++"
			break
		}
		switch strings.ToLower(name) {
		case "alt", "option":
			k.mods |= alt
		case "control", "ctrl":
			k.mods |= control
		case "meta", "cmd", "command", "super":
			k.mods |= command
		case "shift":
			k.mods |= shift
		case "mod", "controlormeta": // the one that shortcuts have here
			if runtime.GOOS == "darwin" {
				k.mods |= command
			} else {
				k.mods |= control
			}
		default:
			return k, fmt.Errorf("no key %q", keys)
		}
		rest = after
	}
	if n, ok := named[strings.ToLower(rest)]; ok {
		k.key, k.code, k.number, k.text = n.key, n.key, n.number, n.text
		if n.key == " " {
			k.code = "Space"
		}
	} else if utf8.RuneCountInString(rest) == 1 {
		r := []rune(rest)[0]
		k.key, k.text = rest, rest
		switch up := strings.ToUpper(rest); {
		case up[0] >= 'A' && up[0] <= 'Z' && len(up) == 1:
			k.code, k.number = "Key"+up, int(up[0])
			if k.mods&shift != 0 {
				k.key, k.text = up, up
			}
		case r >= '0' && r <= '9':
			k.code, k.number = "Digit"+rest, int(r)
		}
	} else {
		return k, fmt.Errorf("no key %q: use names as Enter, Tab, Escape, ArrowDown, or one character, with Control+, Shift+, Alt+, Meta+ before it", keys)
	}
	if k.mods&(alt|control|command) != 0 {
		k.text = ""
	}
	// On a Mac the system does these, not Chromium.
	if runtime.GOOS == "darwin" && k.mods == command {
		if c := map[string]string{"a": "selectAll", "z": "undo"}[k.key]; c != "" {
			k.commands = []string{c}
		}
	}
	return k, nil
}

// Press presses a key and lets it go: "Enter", "a", "Control+Shift+K".
func Press(ctx context.Context, p Page, keys string) error {
	k, err := parse(keys)
	if err != nil {
		return err
	}
	down := m{"type": "rawKeyDown", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.number, "modifiers": k.mods}
	if k.text != "" {
		down["type"], down["text"] = "keyDown", k.text
	}
	if k.commands != nil {
		down["commands"] = k.commands
	}
	if err := p.Call(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return p.Call(ctx, "Input.dispatchKeyEvent", m{"type": "keyUp", "key": k.key, "code": k.code, "windowsVirtualKeyCode": k.number, "modifiers": k.mods}, nil)
}
