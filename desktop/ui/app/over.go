package app

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Floating is the look of what lies on a terminal or a page: the find bar, a
// note.
var Floating = s.Of(s.Position(s.Absolute), kit.Row, s.Background(kit.Popover), s.BorderWidth(1), s.BorderColor(kit.Ring), s.Radius(8), s.FontSize(12),
	s.Shadow(s.BoxShadow{Y: 4, Blur: 16, Color: s.RGBA(0, 0, 0, 0.2)}))

// LinkNote says where the link under the pointer goes, whatever its text on
// the screen says.
func LinkNote(link string) {
	ui.Row().Role(ui.RoleStatus).Label("Link").PassThrough(true).Style(Floating, s.Bottom(12), s.Right(18), s.Padding(4, 8), s.MaxWidth(s.Percent(80)), kit.Muted).Children(func() {
		ui.Text(place(link)).Style(kit.One)
	})
}

// place is a link from its start, where its host is, with nothing hidden.
func place(link string) string {
	return strings.Join(strings.Fields(kit.Visible(cut(link, 300))), " ")
}

// FindBar searches a terminal or a page: Enter goes to the next match,
// Shift+Enter back, Esc closes it.
type FindBar struct {
	Label string
	Text  *ui.Signal[string]
	Again *ui.Signal[int] // changes for the keys that opened it, pressed again: back to its field
	Found func() TermFind
	Up    bool // the next match is above, as in a terminal: older
	// Search marks a text; Next and Previous go from match to match.
	Search                func(text string)
	Next, Previous, Close func()
}

// FindBar draws it, in the corner of what it searches.
func (a *App) FindBar(f FindBar) {
	ui.Row().Role(ui.RoleSearch).Label(f.Label).Style(Floating, s.Top(10), s.Right(18), s.Gap(2), s.Padding(4)).OnKey(func(e ui.KeyEvent) bool {
		switch {
		case e.Key == ui.KeyEscape:
			f.Close()
		case e.Key == ui.KeyEnter && e.Mods == ui.Shift:
			f.Previous()
		case e.Key == ui.KeyEnter && e.Mods == 0:
			f.Next()
		default:
			return false
		}
		return true
	}).Children(func() {
		in := ui.TextInput(f.Text)
		in.Label("Find").Placeholder("Find").Style(s.Width(200), s.Height(26), s.Padding(0, 6), s.Radius(5), s.FontSize(12), s.BorderWidth(1), s.BorderColor(kit.Input), s.Background(kit.InputFill),
			s.PlaceholderColor(s.Palette.TextMuted), s.Focused(s.BorderColor(kit.InputRing)))
		// What was searched for last is there, and typing replaces it.
		focus := func() bool {
			in.Focus()
			in.SetTextSelection(0, len([]rune(f.Text.Peek())))
			return true
		}
		a.TakeFocus(in.Valid, focus) // made again after a bug, a dialog may be over it
		made := false
		ui.Watch(f.Again.Get, func(int, int) {
			if made {
				focus()
			}
			made = true
		})
		ui.Watch(f.Text.Get, func(q, _ string) { f.Search(q) })
		ui.Text(func() string { return matches(f.Text.Get(), f.Found()) }).Role(ui.RoleStatus).
			Style(s.MinWidth(68), s.Padding(0, 6), kit.Muted, s.TextAlign(s.End), s.SingleLine(true))
		if f.Up {
			kit.IconButton(kit.XS, icon.ArrowUp, "Next match, older", "Enter", f.Next).KeepFocus()
			kit.IconButton(kit.XS, icon.ArrowDown, "Previous match, newer", "Shift+Enter", f.Previous).KeepFocus()
		} else {
			kit.IconButton(kit.XS, icon.ArrowUp, "Previous match", "Shift+Enter", f.Previous).KeepFocus()
			kit.IconButton(kit.XS, icon.ArrowDown, "Next match", "Enter", f.Next).KeepFocus()
		}
		kit.IconButton(kit.XS, icon.X, "Close find", "Esc", f.Close)
	})
}

// matches is what a search found, in words.
func matches(q string, f TermFind) string {
	switch {
	case q == "" || f.Query != q:
		return ""
	case f.Count > 0 && f.Searching:
		return fmt.Sprintf("%d of %d…", f.Active, f.Count)
	case f.Count > 0:
		return fmt.Sprintf("%d of %d", f.Active, f.Count)
	case f.Searching:
		return "Searching…"
	}
	return "No matches"
}
