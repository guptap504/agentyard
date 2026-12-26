package keys

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestKeys(t *testing.T) {
	mac, pc := Map{Mac: true}, Map{}
	for _, c := range []struct {
		m    Map
		mods ui.Modifiers
		key  ui.Key
		want Action
	}{
		{mac, ui.Super, ui.KeyK, Palette},
		{mac, ui.Super | ui.Shift, ui.KeyK, ""},
		{mac, ui.Super, ui.KeyA, ""}, // select all
		{mac, ui.Super | ui.Shift, ui.KeyA, ViewHome},
		{mac, ui.Super, ui.KeyBackspace, Back},
		{mac, ui.Ctrl, ui.KeyK, ""},
		{mac, ui.Super, ui.KeyP, GoFile},
		{mac, ui.Ctrl, ui.KeyP, ""},
		{pc, ui.Ctrl | ui.Shift, ui.KeyG, GoFile},
		{mac, ui.Super | ui.Shift, ui.KeyF, FindInFiles},
		{mac, ui.Super, ui.KeyF, Find},
		{pc, ui.Ctrl | ui.Shift, ui.KeyR, FindInFiles},
		{pc, ui.Ctrl | ui.Shift, ui.KeyF, Find},
		{pc, ui.Ctrl, ui.KeyR, ""}, // the shell's search of its history
		{mac, ui.Super | ui.Shift, ui.KeyR, ""},
		{pc, ui.Ctrl | ui.Shift, ui.KeyP, ViewPeers},
		{pc, ui.Ctrl, ui.KeyP, ""}, // the line before, in every shell
		{pc, ui.Ctrl | ui.Shift, ui.KeyK, Palette},
		{pc, ui.Ctrl | ui.Shift, ui.KeyA, ViewHome},
		{pc, ui.Ctrl | ui.Shift, ui.KeyBackquote, Back},
		{pc, ui.Ctrl | ui.Shift, ui.KeyBackspace, Back},
		{pc, ui.Ctrl, ui.KeyC, ""},
		{pc, ui.Ctrl | ui.Shift, ui.Key9, WindowAt(8)},
		{pc, ui.Ctrl | ui.Shift, ui.KeyC, ""}, // the terminal's copy
	} {
		if got := c.m.ActionOf(c.mods, c.key); got != c.want {
			t.Errorf("mac %v, %v %v: %q, want %q", c.m.Mac, c.mods, c.key, got, c.want)
		}
	}
	if WindowAt(8).Place() != 8 || Find.Place() != -1 {
		t.Error("places")
	}
	for _, m := range []Map{mac, pc} {
		seen := map[string]Action{}
		m.Each(func(a Action, mods ui.Modifiers, key ui.Key) {
			k := ui.ShortcutText(mods, key)
			if seen[k] != "" {
				t.Errorf("%s is both %s and %s", k, seen[k], a)
			}
			seen[k] = a
			if m.ProgramGets(mods, key) {
				t.Errorf("a program gets %s", k)
			}
		})
	}
	if !pc.ProgramGets(ui.Ctrl, ui.KeyC) || mac.ProgramGets(ui.Super, ui.KeyC) || !mac.ProgramGets(ui.Ctrl, ui.KeyC) {
		t.Error("what a program gets")
	}
	if mac.Label(ViewPeers) != "⌘⇧P" || pc.Label(Back) != "Ctrl+Shift+`" || mac.Label("window-0") != "⌘1" {
		t.Error("labels")
	}
	for _, g := range pc.Sheet() {
		for _, it := range g.Items {
			if s := strings.Join(it.Keys, "") + it.Text; strings.ContainsAny(s, "⌘⇧⌥") {
				t.Errorf("off macOS: %q", s)
			}
		}
	}
}

// What a text field or the editor keeps, the menu mustn't take: its keys
// go first.
func TestAccelerators(t *testing.T) {
	mac, pc := Map{Mac: true}, Map{}
	for a, want := range map[Action][2]string{
		Palette: {"Cmd+K", "Ctrl+Shift+K"}, NextWindow: {"", ""}, Back: {"", ""}, Find: {"", "Ctrl+Shift+F"},
		Shortcuts: {"", "Ctrl+Shift+/"}, ViewHome: {"Cmd+Shift+A", "Ctrl+Shift+A"}, "none": {"", ""},
		GoFile: {"Cmd+P", "Ctrl+Shift+G"}, FindInFiles: {"Cmd+Shift+F", "Ctrl+Shift+R"},
	} {
		if got := [2]string{mac.Accelerator(a), pc.Accelerator(a)}; got != want {
			t.Errorf("%s: %q, want %q", a, got, want)
		}
	}
}

// The sheet says "find" where a file or a text is found, for one who looks
// for the key by that word.
func TestSheetSaysFind(t *testing.T) {
	for _, m := range []Map{{Mac: true}, {}} {
		found := 0
		for _, it := range m.Sheet()[0].Items {
			if len(it.Keys) == 1 && (it.Keys[0] == m.Label(GoFile) || it.Keys[0] == m.Label(FindInFiles)) {
				found++
				if !strings.HasPrefix(it.Text, "Find ") {
					t.Errorf("%s: %q", it.Keys[0], it.Text)
				}
			}
		}
		if found != 2 {
			t.Errorf("mac %v: %d of the two keys that find are under Go to", m.Mac, found)
		}
	}
}
