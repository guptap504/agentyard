package app

import (
	"cmp"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
)

// Note is a line of Home's: something that's wrong, or that happened, and
// where it's seen to.
type Note struct {
	ID     string // its own among all the features'
	Icon   *ui.SVG
	Title  string
	Detail string
	At     time.Time // when, if that's known
	Action string    // what Run does, on a button; "": the line itself is one
	Run    func()
}

// Problems are what's wrong now, by the features. In a view it follows them.
func (a *App) Problems() []Note { return a.notes(func(f *Feature) func() []Note { return f.Problems }) }

// News is what happened that the user hasn't looked at, by the features, the
// newest first. In a view it follows them.
func (a *App) News() []Note {
	out := a.notes(func(f *Feature) func() []Note { return f.News })
	slices.SortStableFunc(out, func(x, y Note) int { return cmp.Compare(y.At.UnixNano(), x.At.UnixNano()) })
	return out
}

func (a *App) notes(of func(*Feature) func() []Note) (out []Note) {
	for i := range a.Features {
		if fn := of(&a.Features[i]); fn != nil {
			out = append(out, Guard(fn)...)
		}
	}
	return out
}

const (
	recentPref = "recent-agents"
	maxRecent  = 8
)

// used puts an agent first of those the user was at last.
func (a *App) used(agent string) {
	if was := a.Recent.Peek(); agent != "" && (len(was) == 0 || was[0] != agent) {
		now := append([]string{agent}, slices.DeleteFunc(slices.Clone(was), func(x string) bool { return x == agent })...)
		now = now[:min(len(now), maxRecent)]
		a.Recent.Set(now)
		core.SetPref(a.Core, recentPref, now)
	}
}

// Machines is how many the user has that this computer can ask, with itself.
func (a *App) Machines() int {
	n := 1
	for _, l := range a.Snap.Peek().Links {
		if l.Dials {
			n++
		}
	}
	return n
}
