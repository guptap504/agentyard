package term

import (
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
	if t.o.OnLink != nil {
		t.o.OnLink(t.link(link))
	}
	return true
}

// menu adds the app's items to the context menu.
func (t *Terminal) menu(m *ui.Menu) {
	if t.o.ContextMenu == nil {
		return
	}
	var l Link
	if at := t.term.MenuLink(); at != "" {
		l = t.link(at)
	}
	t.o.ContextMenu(m, l)
}
