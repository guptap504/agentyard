package term

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
)

// keybinds are the keys the terminal keeps from programs: the clipboard's
// and Select All. On a Mac no ⌘ key reaches a program; elsewhere plain
// Ctrl+C and Ctrl+V are the program's, and Ctrl+Shift+C too while nothing
// is selected (one without the kitty keyboard protocol gets nothing of it).
func keybinds(goos string) []terminal.Keybind {
	if goos == "darwin" {
		return []terminal.Keybind{
			{Mods: ui.Cmd, Key: ui.KeyC, Action: terminal.ActionCopy},
			{Mods: ui.Cmd, Key: ui.KeyV, Action: terminal.ActionPaste},
			{Mods: ui.Cmd, Key: ui.KeyA, Action: terminal.ActionSelectAll},
		}
	}
	return []terminal.Keybind{
		{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyC, Action: terminal.ActionCopy, Performable: true},
		{Mods: ui.Ctrl | ui.Shift, Key: ui.KeyV, Action: terminal.ActionPaste},
		{Mods: ui.Ctrl, Key: ui.KeyInsert, Action: terminal.ActionCopy, Performable: true},
		{Mods: ui.Shift, Key: ui.KeyInsert, Action: terminal.ActionPaste},
	}
}

// key sees a key press before the terminal: the app's shortcuts, then
// Shift+Enter, which goes as ESC CR, a new line to agents' prompts, unless
// the program has the kitty keyboard protocol tell it the key itself.
func (t *Terminal) key(mods ui.Modifiers, key ui.Key) bool {
	if t.o.AppKey != nil && t.o.AppKey(mods, key) {
		return true
	}
	if mods == ui.Shift && key == ui.KeyEnter && t.term.KittyKeyboardFlags() == 0 {
		t.term.ClearSelection()
		t.term.ScrollToBottom()
		t.term.Send([]byte("\x1b\r"))
		return true
	}
	return false
}

// open takes a ⌘-clicked link. It always reports it opened it, so that
// nothing else does: a program can print any scheme.
func (t *Terminal) open(link string) bool {
	if u := openable(link); u != "" {
		if t.o.OnLink != nil {
			t.o.OnLink(u)
			return true
		}
		return false // the system's browser
	}
	if t.o.OnPath != nil && !hasScheme(link) {
		t.o.OnPath(link, t.term.Dir())
	}
	return true
}

// menu adds the app's items to the context menu.
func (t *Terminal) menu(m *ui.Menu) {
	if t.o.ContextMenu != nil {
		t.o.ContextMenu(m, openable(t.term.MenuLink()))
	}
}

// openable is link when it's one of the web or mail, else "".
func openable(link string) string {
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host != "" {
			return link
		}
	case "mailto":
		if u.Opaque != "" {
			return link
		}
	}
	return ""
}

// scheme is a URL's: two letters or more, so not a Windows drive, before
// what isn't a :line suffix.
var scheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+-]+:(?:[^0-9]|$)`)

func hasScheme(link string) bool { return scheme.MatchString(link) }
