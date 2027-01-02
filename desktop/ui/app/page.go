package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// OnPage is what a part of a view that isn't an agent's takes of the window's
// while it's on screen, as an agent's terminal does: each may be left out.
type OnPage struct {
	// Do does an app shortcut; false leaves it to the others.
	Do func(act keys.Action) bool
	// Focus gives it the keyboard; false when it has nothing for it now.
	Focus func() bool
	// Front says whether the app is in front.
	Front func(on bool)
}

// Take has p take them until the view that's being made goes. The last one
// made comes first.
func (a *App) Take(p OnPage) {
	x := &p
	a.pages = append([]*OnPage{x}, a.pages...)
	ui.OnCleanup(func() {
		for i, o := range a.pages {
			if o == x {
				a.pages = append(append([]*OnPage{}, a.pages[:i]...), a.pages[i+1:]...)
				return
			}
		}
	})
}

func (a *App) pageDoes(act keys.Action) bool {
	for _, p := range a.pages {
		if p.Do != nil && p.Do(act) {
			return true
		}
	}
	return false
}

// FocusPage gives the page on screen the keyboard, if it has something for it.
func (a *App) FocusPage() bool {
	for _, p := range a.pages {
		if p.Focus != nil && p.Focus() {
			return true
		}
	}
	return false
}

// PageFront tells the page on screen whether the app is in front.
func (a *App) PageFront(on bool) {
	for _, p := range a.pages {
		if p.Front != nil {
			p.Front(on)
		}
	}
}
