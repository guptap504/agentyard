// Package peers is the Peers view: which agent may send tasks to which, one
// row per agent with the agents it's linked to. It grows with the links there
// are, not with every pair there could be.
package peers

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/state"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "peers", Screens: map[app.Kind]app.Screen{app.Peers: {Title: "Peers",
		Header: func() {
			ui.Text("Peers").Role(ui.RoleHeading).Style(s.FontSize(14), s.FontWeight(s.Semibold), s.SingleLine(true), s.NoShrink(true))
			ui.Text("who may send tasks to whom").Style(kit.One, kit.Grow, kit.Small)
		},
		Body: func() { view(a) }}}}
}

// way is a pair's link seen from one of them, me, toward the other: out (I
// may send it tasks), in (it may send me tasks), both or none.
type way int

const (
	none way = 0
	out  way = 1
	in   way = 2
	both     = out | in
)

type link struct {
	peer string
	way  way
	// Of an agent on another machine: the directions its own mesh.yaml
	// doesn't allow, and those it couldn't be asked about. A task needs both
	// machines' leave.
	refused, unknown way
	host             string // that machine
	self             string // what it knows this one as
	offline          bool   // it can't be asked now
}

// open are the directions tasks go in now.
func (l link) open() way { return l.way &^ (l.refused | l.unknown) }

// mesh is what the view shows, worked out once per snapshot.
type mesh struct {
	core.Snapshot
	links map[string][]link
	pairs int
	// Agents by kind: with five hundred, each row looking through them all
	// is slow.
	agents, orchestrators int
}

// more reports whether me may be linked with yet another agent.
func (x *mesh) more(me string) bool {
	left := x.agents - 1 - len(x.links[me])
	if !orchestrator(&x.Snapshot, me) {
		return left > 0
	}
	left -= x.orchestrators - 1 // two of them can't be linked
	for _, l := range x.links[me] {
		if orchestrator(&x.Snapshot, l.peer) {
			left++ // unless mesh.yaml says so
		}
	}
	return left > 0
}

func read(m core.Snapshot) mesh {
	x := mesh{Snapshot: m, links: map[string][]link{}}
	known := map[string]map[string]way{}
	for _, a := range app.Whole(app.Listed(m)) {
		known[a.Address] = map[string]way{}
		x.agents++
		if string(a.Kind) == app.KindLead {
			x.orchestrators++
		}
	}
	for a, bs := range m.Peers {
		for _, b := range bs {
			if a != b && known[a] != nil && known[b] != nil {
				known[a][b] |= out
				known[b][a] |= in
			}
		}
	}
	cards := map[string]*core.Agent{}
	for i := range m.Agents {
		cards[m.Agents[i].Address] = &m.Agents[i]
	}
	for a, by := range known {
		for b, w := range by {
			l := link{peer: b, way: w}
			for _, d := range []struct {
				way      way
				from, to string
			}{{out, a, b}, {in, b, a}} {
				if w&d.way == 0 {
					continue
				}
				switch leave(cards[d.from], cards[d.to]) {
				case refused:
					l.refused |= d.way
				case unknown:
					l.unknown |= d.way
				}
			}
			if l.refused|l.unknown != 0 {
				l.host, l.self = cmp.Or(app.Host(cards[b].Card), app.Host(cards[a].Card)), "this-computer"
				for _, k := range m.Links {
					if k.Host == l.host {
						l.self, l.offline = cmp.Or(k.Self, l.self), !k.Up
					}
				}
			}
			x.links[a] = append(x.links[a], l)
			x.pairs++
		}
		rank := func(w way) int { return [...]int{3, 1, 2, 0}[w] }
		slices.SortFunc(x.links[a], func(p, q link) int {
			return cmp.Or(rank(p.way)-rank(q.way), strings.Compare(p.peer, q.peer))
		})
	}
	x.pairs /= 2
	return x
}

type answer int

const (
	allowed answer = iota
	refused
	unknown
)

// leave is whether the other machine lets from send to tasks, where one of
// them is on another; what this one's mesh.yaml says is the link itself.
func leave(from, to *core.Agent) answer {
	yes := func(ok bool) answer {
		if ok {
			return allowed
		}
		return refused
	}
	there, here := app.Host(from.Card), app.Host(to.Card)
	switch {
	case there == "" && here == "":
		return allowed
	case there == "":
		if to.Allows == nil {
			return unknown
		}
		return yes(slices.Contains(to.Allows.From, from.Address))
	case from.Allows == nil || from.Allows.ToUnknown, here != "" && (here != there || !from.Allows.All):
		return unknown
	}
	return yes(slices.Contains(from.Allows.To, to.Address))
}

// name is an agent's name alone, for where its machine is beside it. In a
// sentence it's the address: another machine may have an agent of that name.
func name(m *core.Snapshot, addr string) string {
	if x := m.Agent(addr); x != nil {
		return x.Name
	}
	return addr
}

func orchestrator(m *core.Snapshot, addr string) bool {
	x := m.Agent(addr)
	return x != nil && string(x.Kind) == app.KindLead
}

// say is what a link between two addresses means, in words.
func say(x, y string, w way) string {
	switch w {
	case out:
		return x + " may send " + y + " tasks"
	case in:
		return y + " may send " + x + " tasks"
	case both:
		return x + " and " + y + " may send each other tasks"
	}
	return x + " and " + y + " can't send each other tasks"
}

// sayLink is what a link comes to, with what the other machine allows of it.
func sayLink(me string, l link) string {
	if l.refused|l.unknown == 0 {
		return say(me, l.peer, l.way)
	}
	x, y := me, l.peer
	switch {
	case l.refused == 0:
		return x + " and " + y + " are linked here; whether " + l.host + " allows it isn't known"
	case l.open() == none:
		return x + " and " + y + " are linked here, but " + l.host + " doesn't allow it yet"
	}
	return say(me, l.peer, l.open()) + "; " + l.host + " doesn't allow the other way yet"
}

// needs is what a link still needs from the other machine: under the row of
// this computer's agent, or of the first of two there.
func needs(a *app.App, me string, l link) {
	m := a.Snap.Peek()
	mine, far := m.Agent(me), m.Agent(l.peer)
	if l.refused|l.unknown == 0 || mine == nil || far == nil || app.Host(mine.Card) != "" && (app.Host(far.Card) == "" || me > l.peer) {
		return
	}
	x, y := me, l.peer
	if l.refused == 0 {
		why := l.host + "'s agentyard is older and doesn't say: update it in Machines."
		if l.offline {
			why = l.host + " can't be asked now."
		}
		kit.Note(kit.Neutral, icon.CircleHelp, "", "It isn't known whether "+l.host+" allows "+x+" and "+y+"'s link: "+why+" Tasks between them need its mesh.yaml to allow them too.")
		return
	}
	now := "it refuses the tasks between " + x + " and " + y
	if l.open() != none {
		now = "only " + say(me, l.peer, l.open())
	}
	var links [][2]string
	if l.refused&out != 0 {
		links = append(links, [2]string{me, l.peer})
	}
	if l.refused&in != 0 {
		links = append(links, [2]string{l.peer, me})
	}
	var theirs []string // that machine's agents: one of ours with such a name is listed there by its address
	for _, x := range app.Whole(m.Agents) {
		if app.Host(x.Card) == l.host {
			theirs = append(theirs, x.Name)
		}
	}
	kit.Note(kit.Warn, icon.TriangleAlert, "", l.host+" doesn't allow it yet: "+now+". Allowing it writes this to its mesh.yaml, there:", func() {
		kit.CodeBox(config.AllowThere(l.self, l.host, theirs, links...))
		kit.Button(kit.Outline, kit.SM, nil, "Allow it on "+l.host, func() {
			a.Act("Allowing "+x+" and "+y+"'s link on "+l.host, func() error { return a.Core.AllowLinks(l.host, l.self, links) })
		}).Style(s.AlignSelf(s.Start))
	})
}

// set moves a pair from what it is to want: a call for each direction that
// changes, those that go first.
func set(a *app.App, x, y string, from, want way) {
	if from == want {
		return
	}
	what := "Linking " + x + " and " + y
	if want == none {
		what = "Unlinking " + x + " and " + y
	}
	a.Act(what, func() error {
		for _, d := range []struct {
			way  way
			a, b string
		}{{out, x, y}, {in, y, x}} {
			if from&d.way == want&d.way {
				continue
			}
			call := a.Core.Unpeer
			if want&d.way != 0 {
				call = a.Core.Peer
			}
			if err := call(d.a, d.b, true); err != nil {
				return err
			}
		}
		return nil
	})
}

func view(a *app.App) {
	q := ui.NewSignal("")
	m := ui.NewMemoFunc(func() mesh { return read(a.Snap.Get()) }, func(mesh, mesh) bool { return false })
	all := func() []core.Agent { return app.Whole(app.Listed(m.Get().Snapshot)) }
	enough := func() bool { return len(all()) >= 2 }
	// shown are the agents of a machine that match, or are linked to one
	// that does.
	shown := func(host string) []string {
		x, f := m.Get(), strings.ToLower(strings.TrimSpace(q.Get()))
		var got []string
		for _, y := range app.Whole(app.Listed(x.Snapshot)) {
			if app.Host(y.Card) == host && (strings.Contains(strings.ToLower(y.Address), f) ||
				slices.ContainsFunc(x.links[y.Address], func(l link) bool { return strings.Contains(strings.ToLower(l.peer), f) })) {
				got = append(got, y.Address)
			}
		}
		return got
	}
	hosts := func(all bool) []string {
		var got []string
		for _, g := range app.Groups(m.Get().Snapshot) {
			if len(g.Agents) > 0 && (all || len(shown(g.Host)) > 0) {
				got = append(got, g.Host)
			}
		}
		return got
	}
	kit.Page(func() {
		ui.Show(func() bool { return a.Loaded.Get() && !enough() }, func() {
			kit.Empty("peers", "Peers need two agents", "Add another project; then choose here which agents may ask which for help.")
		})
		ui.Show(enough, func() {
			ui.Column().Style(kit.Wide, s.Align(s.Center), s.Padding(24)).Children(func() {
				ui.Column().Style(kit.Wide, s.MaxWidth(720), s.Gap(24)).Children(func() {
					ui.Row().Style(kit.Wide, s.Align(s.Start), s.Gap(16)).Children(func() {
						ui.Column().Style(kit.Grow, s.Gap(6)).Children(func() {
							ui.Text("An agent can send tasks only to the agents it's linked to. Link two with + Link; click a link to change its direction or remove it. It's written to this computer's mesh.yaml and applies at once; with an agent on another machine, that machine's mesh.yaml must allow it too.").Style(s.FontSize(14), kit.Muted)
							ui.Row().Style(kit.Row, s.Wrap(true), s.GapX(12), s.GapY(4), kit.Small).Children(func() {
								ui.Text(func() string {
									x := m.Get()
									return kit.Plural(x.pairs, "link") + " among " + kit.Plural(len(all()), "agent")
								})
								for _, l := range []struct {
									w    way
									text string
								}{{both, "both ways"}, {out, "sends to"}, {in, "takes tasks from"}} {
									ui.Row().Style(kit.Row, s.Gap(4)).Children(func() {
										ui.Icon(glyph(l.w)).Style(kit.I12)
										ui.Text(l.text)
									})
								}
							})
						})
						ui.Show(func() bool { return len(all()) > 6 || q.Get() != "" }, func() {
							ui.Column().Style(s.Width(208), s.NoShrink(true)).Children(func() { kit.SearchField(q, "Filter agents", "Filter agents") })
						})
					})
					ui.Show(func() bool { return len(hosts(false)) == 0 }, func() {
						ui.Text(func() string { return "No agent matches “" + q.Get() + "”." }).Style(s.FontSize(14), kit.Muted)
					})
					ui.For(func() []string { return hosts(false) }, func(h string) string { return h }, func(host string) {
						label, ic := host, icon.Machine
						if host == "" {
							label, ic = "This computer", icon.ThisComputer
						}
						ui.Column().Role(ui.RoleGroup).Label("Peers on "+label).Style(kit.Wide, s.Gap(8)).Children(func() {
							ui.Show(func() bool { return len(hosts(true)) > 1 }, func() {
								ui.Row().Style(kit.Row, s.Gap(6), kit.Small, s.FontWeight(s.Medium)).Children(func() {
									ui.Icon(ic).Style(kit.I14)
									ui.Text(label).Role(ui.RoleHeading)
								})
							})
							ui.Column().Style(kit.Wide, s.Radius(14), s.BorderWidth(1), s.BorderColor(kit.Hairline)).Dividers(s.Rule{Width: 1, Color: kit.Hairline}).Children(func() {
								ui.For(func() []string { return shown(host) }, func(x string) string { return x }, func(x string) { row(a, m, x) })
							})
						})
					})
				})
			})
		})
	})
}

func glyph(w way) *ui.SVG {
	return map[way]*ui.SVG{both: icon.ArrowLeftRight, out: icon.ArrowRight, in: icon.ArrowLeft}[w]
}

var chipLook = s.Of(kit.Row, s.Height(28), s.MaxWidth(224), s.Gap(6), s.Padding(0, 8), s.Radius(8), s.FontSize(12))

// row is an agent, its links, and + Link for more.
func row(a *app.App, m *ui.Memo[mesh], addr string) {
	ui.Row().Role(ui.RoleGroup).Label("Links of "+addr).Style(kit.Wide, s.Align(s.Start), s.Gap(16), s.Padding(10, 16)).Children(func() {
		ui.Row().Style(kit.Row, s.Width(176), s.Shrink(1), s.MinWidth(80), s.Height(28), s.AlignSelf(s.Start), s.Gap(8)).Tooltip(addr).Children(func() {
			app.StateDot(8, app.OfAgent(a, addr, func(x *core.Agent) state.State { return x.State }))
			a.KindIcon(addr)
			ui.Text(app.OfAgent(a, addr, func(x *core.Agent) string { return x.Name })).Style(kit.One, s.FontSize(14), s.FontWeight(s.Medium))
		})
		ui.Row().Style(kit.Row, kit.Grow, s.Wrap(true), s.Gap(6)).Children(func() {
			links := func() []link { return m.Get().links[addr] }
			ui.Show(func() bool { return len(links()) == 0 }, func() { ui.Text("No peers").Style(kit.Small, s.PaddingRight(4)) })
			ui.For(links, func(l link) link { return l }, func(l link) { chip(a, addr, l) })
			add(a, m, addr)
			ui.For(links, func(l link) link { return l }, func(l link) { needs(a, addr, l) })
		})
	})
}

// chip is a link: its direction and the peer. Its menu changes it.
func chip(a *app.App, me string, l link) {
	m := a.Snap.Peek()
	look := s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Background(kit.AccentHalf), s.Hover(s.Background(kit.Accent)))
	if l.way == both {
		look = s.Of(s.BorderWidth(1), s.BorderColor(s.Hex("#10b98166")), s.Background(s.Hex("#10b9811a")), s.TextColor(kit.Green), s.Hover(s.Background(s.Hex("#10b98133"))))
	}
	switch {
	case l.refused != 0:
		look = s.Of(s.BorderWidth(1), s.BorderColor(s.Hex("#f59e0b66")), s.Background(s.Hex("#f59e0b1a")), s.TextColor(kit.Amber), s.Hover(s.Background(s.Hex("#f59e0b33"))))
	case l.unknown != 0:
		look = s.Of(s.BorderWidth(1), s.BorderColor(s.Palette.Border), kit.Muted, s.Hover(s.Background(kit.Accent)))
	}
	ui.ButtonBase().Label(sayLink(me, l)).Style(chipLook, look).Tooltip(sayLink(me, l)).
		Menu(kit.Menu(func() []kit.MenuItem { return options(a, me, l) })).Children(func() {
		switch {
		case l.refused != 0:
			ui.Icon(icon.TriangleAlert).Style(kit.I14)
		case l.unknown != 0:
			ui.Icon(icon.CircleHelp).Style(kit.I14)
		}
		ui.Icon(glyph(l.way)).Style(kit.I14)
		ui.Text(name(&m, l.peer)).Style(kit.One)
		if x := m.Agent(l.peer); x != nil && app.Host(x.Card) != "" {
			ui.Text("@"+app.Host(x.Card)).Style(s.FontSize(10), kit.Muted, s.SingleLine(true), s.NoShrink(true))
		}
	})
}

func options(a *app.App, me string, l link) []kit.MenuItem {
	m := a.Snap.Peek()
	x, y := me, l.peer
	item := func(w way, text string) kit.MenuItem {
		return kit.MenuItem{Text: text, Checked: l.way == w, Run: func() { set(a, me, l.peer, l.way, w) }}
	}
	items := []kit.MenuItem{item(both, "Both ways"), item(out, "Only "+x+" sends "+y+" tasks"), item(in, "Only "+y+" sends "+x+" tasks")}
	// An orchestrator takes tasks only from the user: its links go from it.
	coordinates := " tasks, and may start and stop it"
	if orchestrator(&m, me) {
		items = []kit.MenuItem{item(out, x+" coordinates "+y+": sends it"+coordinates)}
	} else if orchestrator(&m, l.peer) {
		items = []kit.MenuItem{item(in, y+" coordinates "+x+": sends it"+coordinates)}
	}
	return append(items, kit.MenuItem{}, kit.MenuItem{Text: "Unlink", Danger: true, Run: func() { set(a, me, l.peer, l.way, none) }})
}

// add links an agent with others, both ways (a chip changes that). Its list
// stays open, to add several in a row.
func add(a *app.App, m *ui.Memo[mesh], me string) {
	others := func() []core.Agent {
		x := m.Get()
		return slices.DeleteFunc(app.Whole(app.Listed(x.Snapshot)), func(y core.Agent) bool {
			return y.Address == me || slices.ContainsFunc(x.links[me], func(l link) bool { return l.peer == y.Address }) ||
				orchestrator(&x.Snapshot, me) && string(y.Kind) == app.KindLead // two of them can't be linked
		})
	}
	ui.Show(func() bool { x := m.Get(); return x.more(me) }, func() {
		open, q := ui.NewSignal(false), ui.NewSignal("")
		ui.Watch(open.Get, func(bool, bool) { q.Set("") })
		b := kit.Button(kit.Ghost, kit.XS, icon.Plus, "Link", func() { open.Set(!open.Peek()) }).Label("Link "+me+" with another agent").Style(s.Height(28), kit.Muted)
		kit.Popup(b, open, 288, func() {
			kit.Pick{Label: "Link " + me + " with", Placeholder: "Link " + me + " with…", Empty: "No agent matches.", Groups: func(find string) []kit.PickGroup {
				var groups []kit.PickGroup
				at := map[string]int{}
				for _, y := range kit.Ranked(others(), find, func(y core.Agent) string { return y.Address }) {
					host := app.Host(y.Card)
					i, ok := at[host]
					if !ok {
						i = len(groups)
						at[host] = i
						groups = append(groups, kit.PickGroup{Title: cmp.Or(host, "This computer")})
					}
					groups[i].Items = append(groups[i].Items, kit.PickItem{ID: y.Address, Title: y.Name, Label: y.Address, Badge: host, DotKey: string(y.State) + string(y.Kind),
						Dot: func() { app.StateDot(8, func() state.State { return y.State }) }, Kind: app.IconOf(string(y.Kind)),
						Run: func() {
							m := a.Snap.Peek()
							want := both
							if orchestrator(&m, me) {
								want = out
							} else if orchestrator(&m, y.Address) {
								want = in
							}
							set(a, me, y.Address, none, want)
							a.Post(func() { q.Set("") }) // choosing put the agent's name there
						}})
				}
				return groups
			}}.Show(q)
		})
	})
}
