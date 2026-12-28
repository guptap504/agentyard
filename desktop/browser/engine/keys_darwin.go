package main

import (
	"encoding/json"
	"strings"
	"unsafe"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// named are the keys that type nothing, by macOS's codes: their name and
// number on the web.
var named = map[int]struct {
	key    string
	number int
}{
	0x24: {"Enter", 13}, 0x4c: {"Enter", 13}, 0x30: {"Tab", 9}, 0x33: {"Backspace", 8}, 0x35: {"Escape", 27}, 0x75: {"Delete", 46},
	0x73: {"Home", 36}, 0x77: {"End", 35}, 0x74: {"PageUp", 33}, 0x79: {"PageDown", 34},
	0x7b: {"ArrowLeft", 37}, 0x7c: {"ArrowRight", 39}, 0x7d: {"ArrowDown", 40}, 0x7e: {"ArrowUp", 38},
}

// command presses a key for which the system has commands in a text, as ⌘←.
// The page hears of the key first, and may keep it. CEF's own way to press
// one takes no commands; the DevTools protocol's does.
func (e *engine) command(p *page, k wire.Command) {
	type params struct {
		Type      string   `json:"type"`
		Modifiers int      `json:"modifiers"`
		Key       string   `json:"key"`
		Code      string   `json:"code"`
		Number    int      `json:"windowsVirtualKeyCode"`
		Native    int      `json:"nativeVirtualKeyCode"`
		Repeat    bool     `json:"autoRepeat"`
		Commands  []string `json:"commands"`
	}
	x := params{Type: "rawKeyDown", Native: k.Native, Repeat: k.Mods&(1<<13) != 0, Commands: k.Commands}
	for bit, m := range map[uint32]int{1 << 3: 1, 1 << 2: 2, 1 << 7: 4, 1 << 1: 8} { // alt, control, command, shift
		if k.Mods&bit != 0 {
			x.Modifiers |= m
		}
	}
	if n, ok := named[k.Native]; ok {
		x.Key, x.Code, x.Number = n.key, n.key, n.number
	} else {
		x.Key = strings.ToLower(string(rune(k.Plain)))
		if k.Plain|0x20 >= 'a' && k.Plain|0x20 <= 'z' {
			up := strings.ToUpper(x.Key)
			x.Code, x.Number = "Key"+up, int(up[0])
		}
	}
	p.sent++
	b, err := json.Marshal(map[string]any{"id": p.sent, "method": "Input.dispatchKeyEvent", "params": x})
	if err != nil {
		return
	}
	c.Call(p.host, c.CefBrowserHost_SendDevToolsMessage, uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
}
