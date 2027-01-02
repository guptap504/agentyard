package connectors

import (
	"slices"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// nowhere is a move's machine until one is chosen: "" is this computer.
const nowhere = "?"

// elsewhere are the machines an account here could live on: those this
// computer connects to, and itself.
func (v *view) elsewhere() []string {
	out := []string{""}
	for _, l := range v.a.Snap.Get().Links {
		if l.Dials {
			out = append(out, l.Host)
		}
	}
	return slices.DeleteFunc(out, func(h string) bool { return h == v.host })
}

// askWhere opens the dialog for an account. A machine that's the only one is
// chosen.
func (v *view) askWhere(id string) {
	v.moveTo.Set(nowhere)
	if at := ui.Untrack(v.elsewhere); len(at) == 1 && ui.Untrack(func() bool { return v.linked(at[0]) }) {
		v.moveTo.Set(at[0])
	}
	v.moving.Set(id)
}

func (v *view) linked(host string) bool {
	return host == "" || slices.ContainsFunc(v.a.Snap.Get().Links, func(l control.LinkInfo) bool { return l.Host == host && l.Up })
}

// moveDialog has an account live on another machine.
func (v *view) moveDialog() {
	open := kit.Bind(func() bool { return v.moving.Get() != "" }, func(on bool) {
		if !on {
			v.moving.Set("")
			v.move.Err.Set("")
		}
	})
	ready := func() bool { return v.moveTo.Get() != nowhere && v.linked(v.moveTo.Get()) && !v.move.Busy.Get() }
	move := func() {
		id, to, newID := v.moving.Peek(), v.moveTo.Peek(), ""
		v.move.Run(func() (err error) {
			newID, err = v.a.Core.MoveConnector(v.host, id, to)
			return err
		}, func() {
			open.Set(false)
			v.moved(to, newID)
		})
	}
	kit.Dialog{Title: "Move the account", Icon: icon.Plug,
		TitleOf: func() string { return "Move " + kit.Visible(v.got(v.moving.Get()).Called) },
		Keep:    func() bool { return v.move.Busy.Peek() },
		Body: func() {
			kit.Field{Label: "Machine", Hint: "Its sign-in and its agents go with it. Every agent that may use it still can, while that machine is on."}.Show(func() {
				kit.Select(v.moveTo, "Machine", func() []kit.Option {
					var out []kit.Option
					if v.moveTo.Get() == nowhere {
						out = append(out, kit.Option{Value: nowhere, Label: "Choose one…"})
					}
					for _, h := range v.elsewhere() {
						o := kit.Option{Value: h, Label: forms.Where(h)}
						if !v.linked(h) {
							o.Disabled = "It isn't linked now."
						}
						out = append(out, o)
					}
					return out
				})
			})
			if v.peek(v.moving.Peek()).Chat != "" {
				kit.Note(kit.Info, icon.Plug, "It's a chat too", "From there it reaches only the agents of that machine, and it starts new topics. To reach all your agents also while this computer is off, leave it here and choose a stand-in in its settings.")
			}
		},
		Pinned: func() { kit.ErrorBox(v.move.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, nil, "Cancel", func() { open.Set(false) }).Disabled(v.move.Busy)
			kit.BusyButton(kit.Default, kit.MD, nil, "Move", v.move.Busy, move).Disabled(func() bool { return !ready() })
		},
	}.Show(open)
}
