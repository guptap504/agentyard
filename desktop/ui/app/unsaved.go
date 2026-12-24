package app

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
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

// Discard forgets an agent's unsaved changes: the user said they may go.
func (a *App) Discard(agent string) {
	for _, f := range a.Features {
		if f.Discard != nil {
			f.Discard(agent)
		}
	}
}

// Files is a list of files for a sentence, its first few.
func Files(names []string) string {
	const most = 8
	if n := len(names) - most; n > 1 {
		names = append(names[:most:most], fmt.Sprintf("%d more", n))
	}
	return strings.Join(names, ", ")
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
	Go(a, func() (int, error) {
		return a.Sys.Ask(native.Question{Message: "Quit without saving " + name + "?",
			Detail:  "Your changes to " + Files(files) + " aren't saved, and quitting forgets them.",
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

// Quitting has the features finish before the app quits (Feature.Quit).
func (a *App) Quitting(ending bool) {
	for _, f := range a.Features {
		if f.Quit != nil {
			ui.Catch(func() { f.Quit(ending) })
		}
	}
}
