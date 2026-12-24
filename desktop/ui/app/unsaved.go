package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/desktop/native"
)

// Unsaved names the files of an agent whose changes aren't saved, fit to
// show. They're only in memory: ask before the agent, or its editor, goes.
func (a *App) Unsaved(agent string) []string {
	var out []string
	for _, f := range a.Features {
		if f.Unsaved != nil {
			out = append(out, f.Unsaved()[agent]...)
		}
	}
	return out
}

// MayQuit says whether the app may quit now. With changes that aren't saved
// it says no and asks; if they may go it runs quit, whose own MayQuit then
// says yes.
func (a *App) MayQuit(quit func()) bool {
	if a.mayQuit {
		a.mayQuit = false
		return true
	}
	var files []string
	for _, f := range a.Features {
		if f.Unsaved == nil {
			continue
		}
		all := f.Unsaved()
		for _, agent := range slices.Sorted(maps.Keys(all)) {
			for _, x := range all[agent] {
				files = append(files, x+" ("+agent+")")
			}
		}
	}
	if len(files) == 0 {
		return true
	}
	if a.asking {
		return false
	}
	a.asking = true
	name := fmt.Sprintf("%d files", len(files))
	if len(files) == 1 {
		name = files[0]
	}
	const most = 8
	if n := len(files) - most; n > 1 {
		files = append(files[:most:most], fmt.Sprintf("%d more", n))
	}
	Go(a, func() (int, error) {
		return a.Sys.Ask(native.Question{Message: "Quit without saving " + name + "?",
			Detail:  "Your changes to " + strings.Join(files, ", ") + " aren't saved, and quitting forgets them.",
			Buttons: []string{"Discard and quit", "Cancel"}, Cancel: 1, Destructive: 0, Warning: true})
	}, func(i int, err error) {
		a.asking = false
		if err != nil {
			a.Fail("Quitting", err)
		} else if i == 0 {
			a.mayQuit = true
			quit()
		}
	})
	return false
}
