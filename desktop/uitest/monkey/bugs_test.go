package monkey

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// Bugs put into the app, one part after the other, while it's used: the rest
// goes on, and whatever else breaks is one of its own.

const planted = "a bug the monkey planted"

// places are where, "" for none (twice as likely: things get mended).
var places = []string{"", "", "", "", "screen", "header", "pane", "page", "strip", "tools", "over", "menu", "foot", "overlay", "commands", "command", "settings", "key", "drawing", "handler"}

func (w *world) breaks(where string) {
	if w.bug.Get() == where {
		panic(planted)
	}
}

func (w *world) breaksNow(where string) {
	if w.bug.Peek() == where {
		panic(planted)
	}
}

// buggy wraps every part of every feature.
func (w *world) buggy(_ *app.App, all []app.Feature) []app.Feature {
	if !w.Bugs {
		return all
	}
	part := func(where string, fn func()) func() {
		if fn == nil {
			return nil
		}
		return func() {
			w.breaksNow(where)
			ui.Watch(func() bool { w.breaks(where); return true }, func(_, _ bool) {})
			ui.AfterFrame(func() {
				if where == "screen" || where == "pane" {
					w.breaksNow("drawing")
				}
			})
			fn()
		}
	}
	of := func(where string, fn func(string)) func(string) {
		if fn == nil {
			return nil
		}
		return func(agent string) { part(where, func() { fn(agent) })() }
	}
	for i := range all {
		f := &all[i]
		f.Screens, f.Panes, f.Keys = maps.Clone(f.Screens), maps.Clone(f.Panes), maps.Clone(f.Keys)
		for k, x := range f.Screens {
			x.Header, x.Body = part("header", x.Header), part("screen", x.Body)
			f.Screens[k] = x
		}
		for k, x := range f.Panes {
			x.View = of("pane", x.View)
			f.Panes[k] = x
		}
		for k, fn := range f.Keys {
			f.Keys[k] = func() bool { w.breaksNow("key"); return fn() }
		}
		f.AgentPage, f.AgentStrip, f.AgentTools, f.AgentOver = of("page", f.AgentPage), of("strip", f.AgentStrip), of("tools", f.AgentTools), of("over", f.AgentOver)
		f.SidebarFoot, f.Overlay, f.Settings = part("foot", f.SidebarFoot), part("overlay", f.Overlay), part("settings", f.Settings)
		if fn := f.AgentMenu; fn != nil {
			f.AgentMenu = func(agent string) []kit.MenuItem {
				w.breaksNow("menu")
				items := fn(agent)
				for i := range items {
					if run := items[i].Run; run != nil {
						items[i].Run = func() { w.breaksNow("handler"); run() }
					}
				}
				return items
			}
		}
		if fn := f.Commands; fn != nil {
			f.Commands = func() []app.Command {
				w.breaksNow("commands")
				cs := fn()
				for i := range cs {
					if run := cs[i].Run; run != nil {
						cs[i].Run = func() { w.breaksNow("command"); run() }
					}
				}
				return cs
			}
		}
	}
	return all
}

// ownBugs is an error if the app wrote down a bug that nobody planted.
func (w *world) ownBugs() error {
	b, err := os.ReadFile(w.log)
	if err != nil {
		return nil // none yet
	}
	for _, x := range strings.Split(string(b), "\nagentyard ")[1:] {
		if _, what, _ := strings.Cut(x, "\n"); !strings.HasPrefix(what, planted) && !strings.HasPrefix(what, "panic: "+planted) {
			return errors.New("the app hit a bug: " + x)
		}
	}
	return nil
}

// leave puts copies of unsaved text where the last run would have left them.
func leave(dir string, n int, r *rand.Rand) {
	st := recovery.Open(dir)
	for i := range n {
		c := recovery.Copy{Agent: []string{"web", "api", "gone", hostile[r.IntN(len(hostile))]}[r.IntN(4)],
			Path: []string{"README.md", "src/login/Login.tsx", hostile[r.IntN(len(hostile))], fmt.Sprintf("a/%d.txt", i)}[r.IntN(4)],
			Base: recovery.Hash(""), Text: []byte(hostile[r.IntN(len(hostile))])}
		d := st.Draft()
		d.Put(func() recovery.Copy { return c })
		d.Flush()
	}
}
