package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/state"
)

type toneLook struct {
	dot  s.Attr
	text s.Color
}

func ld(light, dark string) s.Color { return s.LightDark(s.Hex(light), s.Hex(dark)) }

func ring(c string) s.Attr { return s.Shadow(s.BoxShadow{Spread: 3, Color: s.Hex(c)}) }

var toneLooks = [...]toneLook{
	ToneUnknown:  {s.Background(s.Hex("#52525b")), s.Palette.TextMuted},
	ToneIdle:     {s.Background(ld("#71717a", "#a1a1aa")), s.Palette.TextMuted},
	ToneWorking:  {s.Of(s.Background(ld("#059669", "#34d399")), ring("#34d39933")), kit.Green},
	ToneBlocked:  {s.Of(s.Background(ld("#d97706", "#fbbf24")), ring("#fbbf2433")), kit.Amber},
	ToneStarting: {s.Background(ld("#0284c7", "#38bdf8")), kit.Sky},
	ToneError:    {s.Background(s.Hex("#ef4444")), ld("#b91c1c", "#f87171")},
	ToneStopped:  {s.Of(s.BorderWidth(1), s.BorderColor(s.Hex("#71717a"))), s.Palette.TextMuted},
}

// KindIcon is what an agent is at a glance: one with a folder, one without, or
// one that manages others. Grey: colours are for how it is.
func (a *App) KindIcon(addr string) ui.Element {
	kind := OfAgent(a, addr, func(x *core.Agent) string { return KindOf(*x) })
	return ui.Box().Style(s.NoShrink(true), s.Size(14, 14)).Tooltip(func() string { return KindWords(a.Snap.Get(), addr) }).Children(func() {
		ui.DynamicOn(kind, func(k string) { ui.Icon(IconOf(k)).Style(kit.I14, s.TextColor(kit.Muted70)) })
	})
}

// Folderless is what stands where an agent with a folder has its path: that
// this has none, or how many it manages, which opens where that's set.
func (a *App) Folderless(addr string) {
	ui.DynamicOn(OfAgent(a, addr, func(x *core.Agent) string { return KindOf(*x) }), func(k string) {
		switch k {
		case KindScratch:
			ui.Text("No folder").Style(kit.One, kit.Small)
		case KindLead:
			ui.ButtonBase().Label("The agents it manages").OnClick(func() { a.AgentSettings.Set(&AgentSettings{Agent: addr}) }).
				Tooltip("Choose the agents it manages").Style(s.Radius(4), s.MinWidth(0), s.Padding(1, 4), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
				ui.Text(func() string { return Manages(a.Snap.Get(), addr) }).Style(kit.One, kit.Small)
			})
		}
	})
}

// IconOf is a kind's icon.
func IconOf(kind string) *ui.SVG {
	switch kind {
	case KindScratch:
		return icon.Scratch
	case KindLead:
		return icon.Lead
	case "worker":
		return icon.Worker
	case KindSub:
		return icon.Subagent
	}
	return icon.Folder
}

// KindWords says what KindIcon shows.
func KindWords(m core.Snapshot, addr string) string {
	x := m.Agent(addr)
	if x == nil {
		return ""
	}
	switch KindOf(*x) {
	case KindSub:
		return "A subagent of " + x.Parent
	case KindScratch:
		return "No folder"
	case KindLead:
		return Manages(m, addr)
	case "worker":
		return "A worker, for one task"
	}
	if x.Path == nil || *x.Path == "" {
		return "Works in a folder"
	}
	return "Works in " + *x.Path
}

// Manages says how many agents an orchestrator has.
func Manages(m core.Snapshot, addr string) string {
	n := len(m.Peers[addr])
	if n == 0 {
		return "Manages no agents yet"
	}
	return "Manages " + kit.Plural(n, "agent")
}

// StateDot is the dot of an agent's state. (It doesn't pulse, as the web
// app's did: a blocked agent would keep the app drawing for hours.)
func StateDot(size float32, st func() state.State) ui.Element {
	return ui.Box().Style(kit.Square(size), s.Radius(size/2), s.NoShrink(true), s.Dynamic(func() s.Attr { return toneLooks[ToneOf(st())].dot }))
}

// StateWords says how an agent is: its state, and what it waits for.
func StateWords(x core.Agent) string {
	if x.State == state.Waiting && x.Awaits > 0 {
		return "waiting for " + kit.Plural(x.Awaits, "subagent")
	}
	if x.Silent != nil {
		return "working, but " + x.Silent.Words()
	}
	return string(x.State)
}

// StateText is words about a state, in its colour.
func StateText(st func() state.State, words func() string) ui.Element {
	return ui.Text(words).Style(s.SingleLine(true), s.NoShrink(true), s.Dynamic(func() s.Attr { return s.TextColor(toneLooks[ToneOf(st())].text) }))
}
