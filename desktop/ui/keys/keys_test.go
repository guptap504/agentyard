package keys

import (
	"slices"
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
		{mac, ui.Super | ui.Shift, ui.KeyA, ""},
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
		{pc, ui.Ctrl | ui.Shift, ui.KeyP, ""}, // the program's, as A, E and H are
		{pc, ui.Ctrl | ui.Shift, ui.KeyM, ViewMessages},
		{pc, ui.Ctrl, ui.KeyP, ""}, // the line before, in every shell
		{pc, ui.Ctrl | ui.Shift, ui.KeyK, Palette},
		{pc, ui.Ctrl | ui.Shift, ui.KeyA, ""},
		{pc, ui.Ctrl | ui.Shift, ui.KeyBackquote, Back},
		{pc, ui.Ctrl | ui.Shift, ui.KeyBackspace, Back},
		{pc, ui.Ctrl, ui.KeyC, ""},
		{pc, ui.Ctrl | ui.Shift, ui.Key9, WindowAt(8)},
		{pc, ui.Ctrl | ui.Shift, ui.KeyC, ""}, // the terminal's copy
		// The text's size: ⌘+ with and without Shift.
		{mac, ui.Super, ui.KeyEqual, TextLarger},
		{mac, ui.Super | ui.Shift, ui.KeyEqual, TextLarger},
		{mac, ui.Super, ui.KeyMinus, TextSmaller},
		{mac, ui.Super | ui.Shift, ui.KeyMinus, ""},
		{mac, ui.Super, ui.Key0, TextUsual},
		{mac, ui.Super, ui.Key1, WindowAt(0)},
		{mac, ui.Ctrl, ui.KeyMinus, ""},
		{pc, ui.Ctrl | ui.Shift, ui.KeyEqual, TextLarger},
		{pc, ui.Ctrl | ui.Shift, ui.KeyMinus, TextSmaller},
		{pc, ui.Ctrl | ui.Shift, ui.Key0, TextUsual},
		{pc, ui.Ctrl | ui.Shift, ui.Key1, WindowAt(0)},
		{pc, ui.Ctrl, ui.KeyMinus, ""}, // a shell's undo, nano's go to a line
		{pc, ui.Ctrl, ui.KeySlash, ""}, // the same
		{pc, ui.Ctrl, ui.KeyEqual, ""},
		{pc, ui.Ctrl, ui.Key0, ""},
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
	if mac.Label(ViewMessages) != "⌘⇧M" || pc.Label(Back) != "Ctrl+Shift+`" || mac.Label("window-0") != "⌘1" {
		t.Error("labels")
	}
	if got := [6]string{mac.Label(TextLarger), mac.Label(TextSmaller), mac.Label(TextUsual), pc.Label(TextLarger), pc.Label(TextSmaller), pc.Label(TextUsual)}; got != [6]string{"⌘+", "⌘-", "⌘0", "Ctrl+Shift+=", "Ctrl+Shift+-", "Ctrl+Shift+0"} {
		t.Errorf("the text's size reads %q", got)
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
		Shortcuts: {"", "Ctrl+Shift+/"}, ViewMessages: {"Cmd+Shift+M", "Ctrl+Shift+M"}, "none": {"", ""},
		GoFile: {"Cmd+P", "Ctrl+Shift+G"}, FindInFiles: {"Cmd+Shift+F", "Ctrl+Shift+R"},
		// The canvas zooms its drawing with them: on macOS the menu would be first.
		TextLarger: {"", "Ctrl+Shift+="}, TextSmaller: {"", "Ctrl+Shift+-"}, TextUsual: {"", "Ctrl+Shift+0"},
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
		i := slices.IndexFunc(m.Sheet(), func(g Group) bool { return g.Title == "Find" })
		for _, it := range m.Sheet()[i].Items {
			if len(it.Keys) == 1 && (it.Keys[0] == m.Label(GoFile) || it.Keys[0] == m.Label(FindInFiles)) {
				found++
				if !strings.HasPrefix(it.Text, "Find ") {
					t.Errorf("%s: %q", it.Keys[0], it.Text)
				}
			}
		}
		if found != 2 {
			t.Errorf("mac %v: %d of the two keys that find are under Find", m.Mac, found)
		}
	}
}

// The keys of the text's size are in the sheet, on each platform, with what
// they change.
func TestSheetHasTheTextSize(t *testing.T) {
	for _, m := range []Map{{Mac: true}, {}} {
		found := false
		for _, g := range m.Sheet() {
			for _, it := range g.Items {
				if len(it.Keys) == 3 && it.Keys[0] == m.Label(TextLarger) && it.Keys[1] == m.Label(TextSmaller) && it.Keys[2] == m.Label(TextUsual) {
					found = strings.Contains(it.Text, "terminals") && strings.Contains(it.Text, "editor")
				}
			}
		}
		if !found {
			t.Errorf("mac %v: the sheet doesn't have them", m.Mac)
		}
	}
	for _, a := range []Action{TextLarger, TextSmaller, TextUsual, Find} {
		if !PageKeeps(a) {
			t.Errorf("the canvas loses %s", a)
		}
	}
	if PageKeeps(Palette) || PageKeeps(FindInFiles) {
		t.Error("the canvas keeps the app's keys")
	}
}

// The browser pane's keys: each does one thing, a page's own typing isn't
// among them, and none is the app's for another thing.
func TestPageKeys(t *testing.T) {
	for _, m := range []Map{{Mac: true}, {}} {
		seen := map[[2]int]Action{}
		m.EachPage(func(a Action, mods ui.Modifiers, key ui.Key) {
			at := [2]int{int(mods), int(key)}
			if was := seen[at]; was != "" {
				t.Errorf("mac %v: one key for %s and %s", m.Mac, was, a)
			}
			seen[at] = a
			if got := m.PageActionOf(mods, key); got != a {
				t.Errorf("mac %v: %s's key does %q", m.Mac, a, got)
			}
			if m.PageLabel(a) == "" {
				t.Errorf("%s has no label", a)
			}
			if mods == 0 && (key < ui.KeyF1 || key > ui.KeyF12) {
				t.Errorf("mac %v: %s is a key without ⌘ or Ctrl", m.Mac, a)
			}
			if shared := a == PageFind || a == PageLarger || a == PageSmaller || a == PageUsual; m.Mac && mods&ui.Super != 0 && (mods&ui.Alt == 0) != shared {
				t.Errorf("%s is %s: on macOS the page's own have ⌥, and only they", a, m.PageLabel(a))
			}
			same := map[Action]Action{Find: PageFind, TextLarger: PageLarger, TextSmaller: PageSmaller, TextUsual: PageUsual}
			if x := m.ActionOf(mods, key); x != "" && same[x] != a {
				t.Errorf("mac %v: %s has the app's key for %s", m.Mac, a, x)
			}
		})
		for _, x := range []ui.Key{ui.KeyA, ui.KeyC, ui.KeyV, ui.KeyX, ui.KeyZ} {
			if a := m.PageActionOf(ui.Cmd, x); a != "" {
				t.Errorf("mac %v: %s takes an editing key of the page's", m.Mac, a)
			}
		}
	}
}

func TestSearch(t *testing.T) {
	for name, m := range map[string]Map{"mac": {Mac: true}, "other": {}} {
		mod := map[bool]string{true: "cmd", false: "ctrl"}[m.Mac]
		for q, want := range map[string]string{
			mod + " left": m.Label(PrevWindow), mod + "+right": m.Label(NextWindow), "arrow down": m.Label(NextAgent), "up": m.Label(PrevAgent), m.Label(PrevWindow): m.Label(PrevWindow),
			mod + " k": m.Label(Palette), "K": m.Label(Palette), "next tab": m.Label(NextWindow), "sidebar hide": m.Label(ToggleSidebar), "NEW shell": m.Label(NewShell),
			m.Label(TextLarger): m.Label(TextLarger), "larger": m.Label(TextLarger), mod + "+": m.Label(Palette), "canvas opens": "",
		} {
			found := Search(m.Sheet(), q)
			ok := false
			for _, g := range found {
				for _, it := range g.Items {
					ok = ok || want == "" || slices.Contains(it.Keys, want)
				}
			}
			if !ok {
				t.Errorf("%s: %q doesn't find %s: %v", name, q, want, found)
			}
		}
		if got := Search(m.Sheet(), mod+"+left"); len(got) != 1 || len(got[0].Items) != 1 {
			t.Errorf("%s: %s+left finds more than its line: %v", name, mod, got)
		}
		if got := Search(m.Sheet(), "zebra"); got != nil {
			t.Errorf("%s: zebra finds %v", name, got)
		}
		if got := Search(m.Sheet(), "  "); len(got) != len(m.Sheet()) {
			t.Errorf("%s: nothing asked finds %d groups", name, len(got))
		}
		for _, q := range []string{"+", "++", "a++b", "⌘", "é", "–", "\xff", "+a+"} {
			Search(m.Sheet(), q) // no panic
		}
	}
}
