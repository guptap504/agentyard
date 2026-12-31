// Package results shows what agents published for the user: every agent's in
// a view of the window, and an agent's own in a tab beside its terminal.
// Both are the list on the left and the one chosen on the right (view.go).
//
// Agents write all of it, so it's shown as what it is: a page in a web view
// with no network and no way to the app, Markdown with only its own pictures,
// and anything unknown not at all.
package results

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/progress"
)

// New is the feature.
func New(a *app.App) app.Feature {
	f := &feature{a: a, shelves: map[string]*shelf{}, told: map[string]int{}}
	f.list = app.NewLoad(a, func() (l listing, err error) {
		l.all, l.missing, err = a.Core.Results()
		return l, err
	})
	a.NewResults = func() int { return f.fresh("") }
	return app.Feature{
		Name:    "results",
		Screens: map[app.Kind]app.Screen{app.Results: {Title: "Results", Header: f.header, Body: func() { f.view(f.shelf("")) }}},
		Panes: map[app.Pane]app.PaneOf{app.Works: {
			Title: "Results", Words: "reports documents pages pictures files published output", Icon: icon.Result, View: func(agent string) { f.view(f.shelf(agent)) },
		}},
		News: func() (out []app.Note) {
			for _, r := range f.list.Value.Get().all {
				if r.New() {
					out = append(out, app.Note{ID: "result:" + r.ID, Icon: icon.Result, Title: r.Title, Detail: "by " + r.Agent, At: r.Last().At, Run: func() {
						f.shelf("").choose(r.ID)
						a.Show(app.View{Kind: app.Results})
					}})
				}
			}
			return out
		},
		Start: func() {
			app.On(a, func(e core.Progress) {
				if e.Op == progress.OpResult {
					f.list.Reload()
				}
			})
			app.On(a, func(core.HostBack) { f.list.Reload() })
			running := false
			app.On(a, func(e core.SnapshotChanged) {
				if now := e.Snapshot.Daemon != nil; now != running {
					if running = now; now {
						f.list.Reload() // the one that just started may know more
					}
				}
			})
			f.list.Reload()
		},
	}
}

type listing struct {
	all     []core.Result
	missing map[string]string // by machine
}

type feature struct {
	a       *app.App
	list    *app.Load[listing]
	shelves map[string]*shelf // by agent, "" the view of all; they outlive the window
	told    map[string]int    // the version of each the daemon was told is seen
}

// shelf is one place results show in, and what's chosen there.
type shelf struct {
	agent        string // "": every agent's
	search, only *ui.Signal[string]
	at           *ui.Signal[string]  // the one that shows, by its id
	version      *ui.Signal[int]     // 0: its newest
	width        *ui.Signal[float32] // the list's
	ask          *ui.Signal[string]
	send         *app.Call
}

const listWidth = 280

func (f *feature) shelf(agent string) *shelf {
	x := f.shelves[agent]
	if x == nil {
		x = &shelf{agent: agent, search: ui.NewSignal(""), only: ui.NewSignal(""), at: ui.NewSignal(""), version: ui.NewSignal(0), width: ui.NewSignal[float32](listWidth), ask: ui.NewSignal(""), send: f.a.NewCall()}
		f.shelves[agent] = x
	}
	return x
}

// fresh is how many the user hasn't looked at, of an agent ("" all).
func (f *feature) fresh(agent string) (n int) {
	for _, r := range f.list.Value.Get().all {
		if r.New() && (agent == "" || r.Agent == agent) {
			n++
		}
	}
	return n
}

// shown are a shelf's results, as its search has them.
func (f *feature) shown(x *shelf) []core.Result {
	words, only := strings.Fields(strings.ToLower(x.search.Get())), cmp.Or(x.agent, x.only.Get())
	var out []core.Result
	for _, r := range f.list.Value.Get().all {
		text := strings.ToLower(r.Title + "\n" + r.Agent + "\n" + r.Last().Note)
		if (only == "" || r.Agent == only) && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
			out = append(out, r)
		}
	}
	return out
}

// chosen is the one that shows: kept while it's there, whatever the search
// leaves in the list.
func (f *feature) chosen(x *shelf) (core.Result, bool) {
	id := x.at.Get()
	for _, r := range f.list.Value.Get().all {
		if r.ID == id && (x.agent == "" || r.Agent == x.agent) {
			return r, true
		}
	}
	return core.Result{}, false
}

// choose puts one on screen.
func (x *shelf) choose(id string) {
	if x.at.Peek() != id {
		x.version.Set(0)
		x.ask.Set("")
		x.send.Reset()
	}
	x.at.Set(id)
}

// settle has something chosen while there's something to choose. As the shelf
// comes on screen that's the newest one the user hasn't seen, unless the one
// that was there is new itself.
func (f *feature) settle(x *shelf, opening bool) {
	r := ui.Untrack(func() core.Result { r, _ := f.chosen(x); return r })
	ok := r.ID != ""
	if ok && (!opening || r.New()) {
		return
	}
	rs := ui.Untrack(func() []core.Result { return f.shown(x) })
	if i := slices.IndexFunc(rs, core.Result.New); opening && i >= 0 {
		x.choose(rs[i].ID)
	} else if !ok && len(rs) > 0 {
		x.choose(rs[0].ID)
	} else if !ok {
		x.choose("")
	}
}

// onScreen says whether the shelf is what the user looks at.
func (f *feature) onScreen(x *shelf) bool {
	v := f.a.View.Get()
	if x.agent == "" {
		return v.Kind == app.Results
	}
	return v == app.View{Kind: app.Agent, Agent: x.agent} && f.a.Tabs(x.agent).Pane == app.Works
}

func (f *feature) header() {
	a, x := f.a, f.shelf("")
	ui.Text("Results").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
	ui.Text("what your agents published for you").Style(kit.One, kit.Grow, kit.Small)
	ui.Show(func() bool { return len(f.list.Value.Get().all) > 0 }, func() {
		kit.Select(x.only, "Agent", func() []kit.Option {
			out := []kit.Option{{Label: "every agent"}}
			var names []string
			for _, r := range f.list.Value.Get().all {
				names = append(names, r.Agent)
			}
			slices.Sort(names)
			for _, n := range slices.Compact(names) {
				out = append(out, kit.Option{Value: n, Label: n})
			}
			return out
		}).Style(s.Width(180), s.Shrink(1), s.MinWidth(80), s.Height(28), s.FontSize(12))
		if n := x.only.Peek(); n != "" && !slices.ContainsFunc(f.list.Value.Peek().all, func(r core.Result) bool { return r.Agent == n }) {
			a.Post(func() { x.only.Set("") }) // its last one was deleted
		}
	})
}

func (f *feature) view(x *shelf) {
	a := f.a
	if !f.list.Ready.Peek() || x.agent == "" {
		a.Post(f.list.Reload) // another client may have deleted some, on a machine that doesn't say
	}
	a.Post(func() { f.settle(x, true) })
	ui.Watch(func() bool { return f.onScreen(x) }, func(on, _ bool) {
		if on {
			a.Post(func() { f.settle(x, true) })
		}
	})
	ui.WatchFunc(f.list.Value.Get, func(_, _ listing) { a.Post(func() { f.settle(x, false) }) }, func(_, _ listing) bool { return false })
	// What's on screen has been seen.
	type seen struct {
		id string
		n  int
	}
	see := func() (at seen) {
		if r, ok := f.chosen(x); ok && a.Snap.Get().Daemon != nil && r.New() && f.onScreen(x) && x.version.Get() == 0 {
			at = seen{r.ID, r.Last().N}
		}
		return at
	}
	note := func(at seen) {
		if at.id != "" && f.told[at.id] < at.n {
			f.told[at.id] = at.n
			app.Go(a, func() (struct{}, error) { return struct{}{}, a.Core.SeeResult(at.id, at.n) }, func(_ struct{}, err error) {
				if err == nil {
					f.list.Reload()
				} else {
					delete(f.told, at.id)
				}
			})
		}
	}
	ui.Watch(see, func(at, _ seen) { note(at) })
	a.Post(func() { note(ui.Untrack(see)) })

	mine := func() bool {
		return slices.ContainsFunc(f.list.Value.Get().all, func(r core.Result) bool { return x.agent == "" || r.Agent == x.agent })
	}
	ui.Column().Style(kit.Fill).Children(func() {
		f.problems(x)
		ui.Column().Style(kit.Wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Show(mine, func() {
				ui.Split(x.width, func() { f.side(x) }, func() { f.main(x) }).Reset(listWidth).Handle(8).
					Limits(ui.SplitLimits{FirstMin: 160, FirstMax: 480, SecondMin: 280}).Style(kit.Fill)
			}, func() {
				ui.Show(f.list.Ready.Get, func() {
					who := "An agent"
					if x.agent != "" {
						who = x.agent
					}
					kit.Empty("messages", "No results yet", who+" can publish a report, a page, a picture or a file for you, and it stays here, even once the agent is gone. Ask for it: “write that up and publish it as a result”. An agent that was already running learns how once it's restarted.")
				})
			})
		})
	})
}

// problems says why results are missing.
func (f *feature) problems(x *shelf) {
	ui.DynamicOn(func() string {
		if e := f.list.Err.Get(); e != "" {
			return "The results couldn't be read: " + e
		}
		var out []string
		for m, why := range f.list.Value.Get().missing {
			if x.agent == "" || strings.HasSuffix(x.agent, "@"+m) {
				out = append(out, "Those on "+m+" are missing: "+why)
			}
		}
		slices.Sort(out)
		return strings.Join(out, "\n")
	}, func(why string) {
		if why != "" {
			kit.Strip(kit.Warn, func() {
				ui.Text(why).Role(ui.RoleAlert).Style(kit.Grow, s.MaxLines(6)).Selectable()
				kit.Button(kit.Outline, kit.XS, icon.RefreshCw, "Try again", f.list.Reload)
			})
		}
	})
}

// side is the list.
func (f *feature) side(x *shelf) {
	now := kit.Minutes()
	ui.Column().Style(kit.Fill, s.BorderWidth(0, 1, 0, 0), s.BorderColor(kit.Hairline)).Children(func() {
		ui.Row().Style(kit.Wide, s.NoShrink(true), s.Padding(8)).Children(func() {
			kit.SearchField(x.search, "Search results", "Search").Style(kit.Grow, s.Height(28), s.FontSize(12))
		})
		rows := func() []core.Result { return f.shown(x) }
		ui.Show(func() bool { return len(rows()) > 0 }, func() {
			by := func(id string) core.Result {
				rs := f.list.Value.Get().all
				if i := slices.IndexFunc(rs, func(r core.Result) bool { return r.ID == id }); i >= 0 {
					return rs[i]
				}
				return core.Result{}
			}
			ui.List(rows, func(r core.Result) string { return r.ID }, func(r core.Result, _ ui.ListRow) {
				id, agent := r.ID, r.Agent
				el := ui.ButtonBase().Checked(func() bool { return x.at.Get() == id }).OnClick(func() { x.choose(id) }).
					Label(func() string {
						r := by(id)
						return kit.Calm(r.Title) + map[bool]string{true: ", new"}[r.New()]
					}).
					Style(kit.Row, kit.Wide, s.Align(s.Start), s.Gap(8), s.Padding(8), s.Radius(8), s.Hover(s.Background(kit.AccentHalf)), s.Checked(s.Background(kit.Accent)))
				el.Children(func() {
					ui.DynamicOn(func() string { return shows(by(id).Last()) }, func(name string) {
						ui.Row().Style(s.Height(20), s.Align(s.Center), s.NoShrink(true)).Children(func() { kit.FileIcon(name) })
					})
					ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
						ui.Text(func() string { return kit.Calm(by(id).Title) }).Style(s.FontSize(13), s.LineHeight(20.0/13), s.FontWeight(s.Medium), s.MaxLines(2)).TooltipTruncated()
						ui.Text(func() string {
							v := by(id).Last()
							parts := []string{kit.Ago(v.At, now())}
							if x.agent == "" {
								parts = append([]string{agent}, parts...)
							}
							if v.N > 1 {
								parts = append(parts, "version "+strconv.Itoa(v.N))
							}
							return strings.Join(parts, " · ")
						}).Style(kit.Small, kit.One)
					})
					ui.Show(func() bool { return by(id).New() }, func() {
						ui.Row().Style(s.Height(20), s.Align(s.Center), s.NoShrink(true)).Children(func() { kit.Dot(8, kit.Sky) })
					})
				})
				el.ContextMenu(kit.Menu(func() []kit.MenuItem {
					r := ui.Untrack(func() core.Result { return by(id) })
					return []kit.MenuItem{
						{Text: "Save a copy…", Run: func() { f.save(r, r.Last()) }},
						{},
						{Text: "Delete…", Danger: true, Run: func() { f.remove(r) }},
					}
				}))
			}).Label("Results").EstimatedRowHeight(56).RowStyle(s.Padding(1, 8)).Style(s.Grow(1), s.MinHeight(0), kit.Wide, kit.ListPadding(0, 0, 0, 0))
		}, func() {
			ui.Text("Nothing matches.").Style(kit.Small, kit.Wide, s.Padding(16), s.TextAlign(s.Center))
		})
	})
}
