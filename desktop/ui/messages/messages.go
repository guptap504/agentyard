// Package messages is the Messages view: the tasks agents send each other,
// and the user's own to them. It reads as a chat does, the newest at the end,
// which it follows while it shows: the finished tasks, then the open ones,
// and those that wait for the user last, next to where a new one is written.
//
// Agents write what's shown here. Replies are Markdown without images, whose
// links go through App.OpenLink. A task held for the user shows as its plain
// source, all of it, before it can be approved: Markdown could hide some.
package messages

import (
	"cmp"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// you is who a task sent from here comes from (broker.UserSender).
const you = "the user"

// New is the feature.
func New(a *app.App) app.Feature {
	v := &view{a: a, search: ui.NewSignal(""), open: ui.NewSignalFunc[map[string]bool](nil, nil), waited: map[string]bool{}, full: map[string]*app.Load[core.Task]{},
		seen:  ui.NewSignal(core.Pref(a.Core, seenPref, time.Time{})),
		draft: ui.NewSignal(""), to: ui.NewSignal(""), send: a.NewCall(), goal: ui.NewSignal("")}
	v.md = &markdown.Options{PreserveLineBreaks: true, Theme: &markdown.Theme{FontSize: 14, CodeFont: kit.MonoFamily, Link: kit.Sky, LinkUnderline: true}, OnLink: func(url string) bool {
		if strings.HasPrefix(url, "#") {
			return false // a heading or a footnote of its own
		}
		a.OpenLink(url)
		return true
	}}
	return app.Feature{Name: "messages", Screens: map[app.Kind]app.Screen{app.Messages: {Title: "Messages", Header: v.header, Body: v.body}}, News: v.news, Start: func() {
		if v.seen.Peek().IsZero() { // the first start: what's old isn't news
			v.saw()
		}
	}}
}

type view struct {
	a    *app.App
	seen *ui.Signal[time.Time] // when the user last looked here
	md   *markdown.Options

	search *ui.Signal[string]
	tasks  *ui.Memo[tasks] // while the view shows
	now    func() time.Time
	list   *ui.ListElement[item, string]
	goal   *ui.Signal[string] // the task to scroll to, once it's listed

	// Which rows are open: a task moves between the sections (approved, it
	// goes from Waiting to Open) and stays as it was. One that waited for
	// the user is open to start with.
	open   *ui.Signal[map[string]bool]
	waited map[string]bool
	full   map[string]*app.Load[core.Task] // the open rows' whole tasks

	draft, to *ui.Signal[string]
	send      *app.Call
}

// item is a row: a task, or a section's title.
type item struct{ id, title string }

func (i item) key() string { return i.title + "#" + i.id }

const (
	finished = "Finished"
	open     = "Open"
	waiting  = "Waiting for you"
)

// tasks are the tasks as last seen, in the view's order.
type tasks struct {
	by     map[string]core.Task
	items  []item
	count  map[string]int // of each section, all of it
	paused map[string]bool
}

func section(t core.Task) string {
	switch {
	case t.Held != "":
		return waiting
	case t.Status == "submitted" || t.Status == "working" || t.Status == "awaiting_approval":
		return open
	}
	return finished
}

func sort(m core.Snapshot, search string) tasks {
	x := tasks{by: make(map[string]core.Task, len(m.Tasks)), count: map[string]int{}, paused: map[string]bool{}}
	if m.Paused != nil {
		for _, tr := range m.Paused.Traces {
			x.paused[tr] = true
		}
	}
	all := slices.Clone(m.Tasks)
	slices.SortStableFunc(all, func(p, q core.Task) int { return strings.Compare(p.Created, q.Created) })
	words := strings.Fields(strings.ToLower(search))
	in := map[string][]item{}
	for _, t := range all {
		x.by[t.TaskID] = t
		sec := section(t)
		x.count[sec]++
		if matches(t, words) {
			in[sec] = append(in[sec], item{id: t.TaskID})
		}
	}
	for _, sec := range []string{finished, open, waiting} {
		if len(in[sec]) > 0 {
			x.items = append(append(x.items, item{title: sec}), in[sec]...)
		}
	}
	return x
}

// matches is whether each word is in who sent it to whom, its message, its
// state, or its IDs.
func matches(t core.Task, words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(strings.Join([]string{name(t.From), t.To, t.Message, t.Summary, status(t), heldWords[t.Held], t.TaskID, t.Trace}, "\n"))
	return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) })
}

func (v *view) header() {
	bar := ui.Row()
	width := bar.Size()
	bar.Style(kit.Row, kit.Grow, s.Gap(8)).Children(func() {
		v.bar(func() bool { w := width.Get().Width; return w > 0 && w < 480 })
	})
}

func (v *view) bar(tight func() bool) {
	a := v.a
	ui.Text("Messages").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
	ui.Text("tasks between agents, and yours to them").Style(kit.One, kit.Grow, kit.Small)
	has := func(sec string) func() bool {
		return func() bool {
			return slices.ContainsFunc(a.Snap.Get().Tasks, func(t core.Task) bool { return section(t) == sec })
		}
	}
	ui.Show(func() bool { return len(a.Snap.Get().Tasks) > 0 || v.search.Get() != "" }, func() {
		ui.Column().Style(s.Width(180), s.Shrink(1), s.MinWidth(72)).Children(func() {
			kit.SearchField(v.search, "Search messages", "Search").Style(s.Height(28), s.FontSize(12))
		})
	})
	// In a narrow window the buttons are icons.
	button := func(ic *ui.SVG, label string, look s.Attr, fn func()) {
		ui.DynamicOn(tight, func(small bool) {
			if small {
				kit.IconButton(kit.XS, ic, label, "", fn).Style(look)
			} else {
				kit.Button(kit.Ghost, kit.XS, ic, label, fn).Style(look)
			}
		})
	}
	ui.Show(has(finished), func() {
		button(icon.Trash2, "Clear finished", s.Attr{}, func() {
			a.Confirm(app.Confirm{Title: "Clear the finished tasks?", Action: "Clear", Run: func() { v.forget() },
				Body: "They leave this list. Checkpoints stay (agentyard rollback still works), and a reply an agent hasn't had yet stays until it has."})
		})
	})
	ui.Show(has(open), func() {
		button(icon.Zap, "Cancel all", s.TextColor(kit.Red), func() {
			a.Confirm(app.Confirm{Title: "Cancel every open task?", Action: "Cancel them", Danger: true,
				Body: "Nothing more is typed for them. The agents keep running.",
				Run: func() {
					a.Act("Cancelling every open task", func() error { _, err := a.Core.Kill(""); return err })
				}})
		})
	})
}

// forget takes finished tasks off the list, all of them without ids, and
// says which had to stay.
func (v *view) forget(ids ...string) {
	type result struct{ removed, kept []string }
	app.Go(v.a, func() (result, error) { r, k, err := v.a.Core.Forget(ids...); return result{r, k}, err }, func(r result, err error) {
		if err != nil {
			v.a.Fail("Removing it from the list", err)
		} else if len(r.kept) > 0 {
			title := "Kept it"
			if n := len(r.removed); n > 0 {
				title = "Removed " + count(n) + "; kept " + count(len(r.kept))
			}
			v.a.Toast(ui.Toast{ID: "forget", Type: "warning", Title: title, Description: strings.Join(r.kept, "; ")})
		}
	})
}

// mine are the agents the user can send a task: this computer's.
func (v *view) mine() []core.Agent {
	m := v.a.Snap.Get()
	return slices.DeleteFunc(slices.Clone(m.Agents), func(x core.Agent) bool { return x.Kind == "worker" || x.Host != nil || x.InstanceOf != "" })
}

const seenPref = "messages-seen"

// saw notes that the user looks at the messages there are now.
func (v *view) saw() {
	now := time.Now()
	v.seen.Set(now)
	core.SetPref(v.a.Core, seenPref, now)
}

// news are the replies to the user's own tasks that they haven't seen.
func (v *view) news() (out []app.Note) {
	seen := v.seen.Get()
	for _, t := range v.a.Snap.Get().Tasks {
		if t.From != you || section(t) != finished || t.Status == "canceled" || !at(t.Updated).After(seen) {
			continue
		}
		n := app.Note{ID: "task:" + t.TaskID, Icon: icon.Messages, Title: t.To + " replied", Detail: kit.Calm(cmp.Or(t.Summary, t.Message)), At: at(t.Updated), Run: func() { v.a.Go(app.Target{Task: t.TaskID}) }}
		if t.Error != "" {
			n.Title, n.Detail = "Your task for "+t.To+" failed", kit.Calm(t.Error)
		}
		out = append(out, n)
	}
	return out
}

func (v *view) body() {
	a := v.a
	a.Post(v.saw)
	ui.OnCleanup(func() { a.Post(v.saw) }) // what came meanwhile too
	minutes := kit.Minutes()
	v.now = func() time.Time { // the mesh's last change, or since, a minute's
		if at, m := a.Snap.Get().At, minutes(); at.After(m) {
			return at
		} else {
			return m
		}
	}
	v.tasks = ui.NewMemoFunc(func() tasks {
		x := sort(a.Snap.Get(), v.search.Get())
		for id, t := range x.by {
			if t.Held != "" {
				v.waited[id] = true
			}
		}
		return x
	}, func(tasks, tasks) bool { return false })
	v.list = nil
	// The feature lives longer than its view, and the window: what's made
	// here mustn't stay with it, or the whole window does, closed.
	made := v.tasks
	ui.OnCleanup(func() {
		if v.tasks == made {
			v.now, v.tasks, v.list = nil, nil, nil
		}
	})

	none := func() bool { return a.Loaded.Get() && len(v.tasks.Get().by) == 0 }
	ui.Column().Style(kit.Fill).Children(func() {
		ui.Show(func() bool { return a.Snap.Get().Error != "" }, func() {
			ui.ScrollView().Style(kit.Wide, s.NoShrink(true), s.MaxHeight(s.Percent(35)), s.Padding(12, 24, 0, 24)).Children(func() { kit.ErrorBox(func() string { return a.Snap.Get().Error }) })
		})
		ui.Column().Style(kit.Wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Show(func() bool { return len(v.tasks.Get().items) > 0 }, v.rows, func() {
				ui.Show(none, func() {
					ui.DynamicOn(func() bool { return len(v.mine()) > 0 }, func(can bool) {
						body := "Give an agent a task below. Agents can also ask each other for help, if you let them in Peers: what they ask, and the replies, show here too."
						if !can {
							body = "Add a project on this computer to give its agent tasks from here (your own go to this computer's agents for now). Agents can also ask each other for help, if you let them in Peers: what they ask, and the replies, show here too."
						}
						kit.Empty("messages", "No messages yet", body)
					})
				}, func() {
					ui.Text(func() string {
						if v.search.Get() == "" {
							return ""
						}
						return "No message matches “" + v.search.Get() + "”."
					}).Style(s.FontSize(14), kit.Muted, kit.Wide, s.TextAlign(s.Center), s.Padding(24), s.MaxLines(5))
				})
			})
		})
		ui.Show(func() bool { return len(v.mine()) > 0 }, v.compose)
	})

	// A task to show: a notification's or the launcher's. It's the app's to
	// ask for before the view is there, too.
	ui.Watch(a.Task.Get, func(string, string) { a.Post(v.wanted) })
	ui.Watch(func() bool { _, ok := v.tasks.Get().by[v.goal.Get()]; return ok }, func(bool, bool) { a.Post(v.reach) })
	a.Post(v.wanted)
}

// wanted goes to the task App.Task asks for, opened.
func (v *view) wanted() {
	id := v.a.Task.Peek()
	if id == "" || !v.a.Loaded.Peek() || v.tasks == nil { // posted by a view that's gone: the next one's asks again
		return
	}
	v.a.Task.Set("")
	v.search.Set("")
	if _, ok := v.tasks.Peek().by[id]; !ok {
		v.a.Toast(ui.Toast{ID: "task-gone", Type: "warning", Title: id + " isn't in the list any more"})
		return
	}
	v.set(id, true)
	v.goal.Set(id)
	v.reach()
}

// reach scrolls to the goal once it has a row.
func (v *view) reach() {
	id := v.goal.Peek()
	if id == "" || v.list == nil || !v.list.Valid() {
		return
	}
	if i := slices.Index(v.tasks.Peek().items, item{id: id}); i >= 0 {
		v.goal.Set("")
		v.list.HoldPlace()
		v.list.ScrollTo(max(0, i-1), s.Start) // under its section's title
	}
}

func (v *view) isOpen(id string) bool {
	v.tasks.Get()
	if on, ok := v.open.Get()[id]; ok {
		return on
	}
	return v.waited[id]
}

func (v *view) set(id string, on bool) {
	m := map[string]bool{}
	for k, x := range v.open.Peek() {
		m[k] = x
	}
	m[id] = on
	if !on {
		delete(v.full, id)
	}
	v.open.Set(m)
}

var column = s.Of(kit.Wide, s.MaxWidth(768), s.AlignSelf(s.Center))

func (v *view) rows() {
	v.list = ui.List(func() []item { return v.tasks.Get().items }, item.key, func(i item, _ ui.ListRow) {
		// The list's row is as wide as the window, for its scroll bar.
		ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(0, 24)).Children(func() {
			if i.title != "" {
				ui.Text(func() string { return i.title + " · " + count(v.tasks.Get().count[i.title]) }).Role(ui.RoleHeading).
					Style(column, s.Padding(12, 0, 8, 0), s.FontSize(12), s.FontWeight(s.Medium), kit.Muted, s.Dynamic(func() s.Attr {
						if i.title == waiting {
							return s.TextColor(kit.Amber)
						}
						return s.Attr{}
					}))
				return
			}
			ui.Column().Style(column, s.PaddingBottom(8)).Children(func() { v.row(i.id) })
		}).Style(s.Dynamic(func() s.Attr {
			if i.title != "" {
				return s.Background(s.Palette.Background) // it stays while its section scrolls under it
			}
			return s.Attr{}
		}))
	}).Label("Messages").Header(func(i item) bool { return i.title != "" }).FollowEnd().EstimatedRowHeight(46).RowStyle(s.Of(s.Padding(0), s.Radius(0)))
	v.list.Style(s.Grow(1), s.MinHeight(0), kit.Wide, kit.ListPadding(0, 0, 12, 0))
	v.a.Post(v.reach)
}

// compose writes a task to one of this computer's agents: it's delivered as
// a peer's would be, and its reply shows above.
func (v *view) compose() {
	a := v.a
	// The agent last chosen, while it's there; else the first that runs.
	want := func() string {
		first, to := "", v.to.Get()
		for _, x := range v.mine() {
			if x.Address == to {
				return to
			}
			if x.Running && first == "" {
				first = x.Address
			}
		}
		return first
	}
	// As it is by then: two choices waiting, each set in turn, would each ask
	// for the other again, without end.
	set := func() { v.to.Set(ui.Untrack(want)) }
	ui.Watch(want, func(string, string) { a.Post(set) })
	a.Post(set)

	can := func() bool { return v.to.Get() != "" && strings.TrimSpace(v.draft.Get()) != "" && !v.send.Busy.Get() }
	send := func() {
		to, text := v.to.Peek(), v.draft.Peek()
		if to == "" || strings.TrimSpace(text) == "" {
			return
		}
		var sent core.Task
		v.send.Run(func() (err error) { sent, err = a.Core.Send(to, text); return err }, func() {
			if v.draft.Peek() == text {
				v.draft.Set("")
			}
			v.search.Set("")
			v.goal.Set(sent.TaskID) // its reply shows there
		})
	}
	bar := ui.Column().Role(ui.RoleGroup).Label("New task").Style(kit.Wide, s.NoShrink(true), s.Align(s.Center), s.Padding(12, 24), s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
	kit.Foot(bar, func() bool { return true }) // the view is made only while it shows
	bar.Children(func() {
		ui.Column().Style(column, s.Gap(8)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8), s.FontSize(14)).Children(func() {
				ui.Text("You").Style(s.FontWeight(s.Medium))
				ui.Icon(icon.ArrowRight).Style(kit.I14, kit.Muted)
				kit.Select(v.to, "Send to", func() []kit.Option {
					all := v.mine()
					slices.SortStableFunc(all, func(x, y core.Agent) int { return cmp.Compare(rank(x), rank(y)) })
					var out []kit.Option
					for _, x := range all {
						d := app.StateWords(x)
						if !x.Running {
							d = "stopped: sending starts it"
						}
						out = append(out, kit.Option{Value: x.Address, Label: x.Address, Detail: d})
					}
					return out
				}).Style(s.Width(224), s.Height(28))
			})
			kit.TextArea(v.draft, "New message", "", 3).Placeholder(func() string {
				if to := v.to.Get(); to != "" {
					return "What should " + to + " do? It gets this as a task, like one from a peer, and replies here."
				}
				return "Choose an agent."
			}).OnKey(func(e ui.KeyEvent) bool {
				if e.Key != ui.KeyEnter || e.Mods&(ui.Cmd|ui.Ctrl) == 0 {
					return false
				}
				send()
				return true
			})
			kit.ErrorBox(func() string {
				if e := v.send.Err.Get(); e != "" {
					return "It wasn't sent: " + e
				}
				return ""
			}, 3) // under the list, which takes what room is left: nothing here scrolls
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				chord := "Ctrl+Enter"
				if a.Keys.Mac {
					chord = "⌘↵"
				}
				ui.Text(chord+" sends. It waits for the agent's turn to end, as a peer's task does.").Style(kit.Grow, kit.Small)
				kit.BusyButton(kit.Default, kit.SM, icon.Send, "Send", v.send.Busy, send).Disabled(func() bool { return !can() })
			})
		})
	})
}

func rank(x core.Agent) int {
	if x.Running {
		return 0
	}
	return 1
}
