package app

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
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

// StateDot is the dot of an agent's state. (It doesn't pulse, as the web
// app's did: a blocked agent would keep the app drawing for hours.)
func StateDot(size float32, st func() state.State) ui.Element {
	return ui.Box().Style(kit.Square(size), s.Radius(size/2), s.NoShrink(true), s.Dynamic(func() s.Attr { return toneLooks[ToneOf(st())].dot }))
}

// StateText is the word for it, in its colour.
func StateText(st func() state.State) ui.Element {
	return ui.Text(func() string { return string(st()) }).Style(s.SingleLine(true), s.NoShrink(true), s.Dynamic(func() s.Attr { return s.TextColor(toneLooks[ToneOf(st())].text) }))
}
