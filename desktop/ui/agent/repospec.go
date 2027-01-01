package agent

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// repoSpec is the question before a start: what the project's own
// .agentyard.yaml asks for that the user hasn't allowed (App.Ask).
func (v *view) repoSpec() {
	a := v.a
	now := ui.NewSignal[*app.RepoAsk](nil) // kept as it closes, for its way out
	open := follow(func() bool { return a.RepoSpec.Get() != nil }, func(on bool) {
		if q := a.RepoSpec.Peek(); !on && q != nil {
			q.Cancel()
		}
	})
	ui.Watch(a.RepoSpec.Get, func(q, _ *app.RepoAsk) {
		if q != nil {
			now.Set(q)
		}
	})
	with := func(fn func(*app.RepoAsk)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(q *app.RepoAsk) {
				if q != nil {
					fn(q)
				}
			})
		}
	}
	kit.Dialog{Title: "What the project asks for", Icon: icon.ShieldAlert, Width: 680,
		TitleOf: func() string {
			q := now.Get()
			switch {
			case q == nil:
				return ""
			case q.Look:
				return "What " + q.Agent + " asks for"
			case q.Restart:
				return "Restart " + q.Agent + " with what it asks for?"
			}
			return "Start " + q.Agent + " with what it asks for?"
		},
		DescriptionOf: func() string {
			q := now.Get()
			if q == nil {
				return ""
			}
			return kit.Visible(q.Review.Get().File) + " asks for what you haven't allowed. The agent can write that file itself, so none of it applies until you say so."
		},
		Body:   with(askBody),
		Pinned: with(askPinned),
		Footer: with(askFooter),
	}.Show(open)
}

func askBody(q *app.RepoAsk) {
	ui.Show(q.Changed.Get, func() {
		kit.Note(kit.Warn, icon.TriangleAlert, "The file changed while you read it", "Nothing was allowed. This is what it asks for now.")
	})
	ui.DynamicOn(func() string { return ids(q.Review.Get()) }, func(string) { forms.RepoChanges(q.Review.Peek()) })
}

func ids(r core.RepoReview) string {
	var out strings.Builder
	for _, c := range r.Changes {
		out.WriteString(c.ID())
	}
	return out.String()
}

func askPinned(q *app.RepoAsk) {
	ui.Column().Style(kit.Wide, s.Gap(8), s.Padding(10, 16)).Children(func() {
		kit.ErrorBox(func() string {
			if why := q.Review.Get().TooMuch; why != "" {
				return "It can't be allowed: " + why
			}
			return ""
		})
		kit.ErrorBox(q.Call.Err.Get)
		ui.Text(func() string {
			if n := len(q.Review.Get().Asks()); n != 1 {
				return "It asks for " + strconv.Itoa(n) + " things, all listed above."
			}
			return "It asks for this one thing."
		}).Style(kit.Small)
	})
}

func askFooter(q *app.RepoAsk) {
	verb := "start"
	if q.Restart {
		verb = "restart"
	}
	ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8), s.Justify(s.End)).Children(func() {
		kit.Button(kit.Ghost, kit.MD, nil, "Cancel", q.Cancel).AutoFocus() // Enter, pressed once too often, allows nothing
		no := forms.Upper(verb) + " without the changes"
		if q.Look {
			no = "Don't allow it"
		}
		kit.Button(kit.Outline, kit.MD, nil, no, func() { q.Answer(false) }).Disabled(q.Call.Busy)
		kit.BusyButton(kit.Default, kit.MD, nil, "Allow and "+verb, q.Call.Busy, func() { q.Answer(true) }).Disabled(func() bool {
			return q.Call.Busy.Get() || q.Fresh.Get() || q.Review.Get().TooMuch != ""
		})
	})
}

// left says what an agent runs or starts without, on its page and in its
// strip.
func left(x *core.Agent) string {
	if n := len(x.Held); n != 1 {
		return "its .agentyard.yaml asks for " + strconv.Itoa(n) + " things you haven't allowed"
	}
	return "its .agentyard.yaml asks for something you haven't allowed: " + kit.Visible(forms.ChangeWords(x.Held[0]))
}

// heldNote is on the page of an agent that isn't running.
func (v *view) heldNote(agent string) {
	ui.DynamicOn(app.OfAgent(v.a, agent, func(x *core.Agent) string {
		if len(x.Held) == 0 {
			return ""
		}
		return forms.Upper(left(x)) + "."
	}), func(text string) {
		if text == "" {
			return
		}
		ui.Column().Style(kit.Wide, s.Margin(0, 0, 16, 0)).Children(func() {
			kit.Note(kit.Warn, icon.ShieldAlert, "It starts without what the project asks for", text, func() {
				kit.Button(kit.Outline, kit.XS, nil, "Review…", func() { v.a.Look(agent) }).Style(s.AlignSelf(s.Start), s.Margin(4, 0, 0, 0))
			})
		})
	})
}

// heldStrip is under the header of one that runs.
func (v *view) heldStrip(agent string) {
	ui.DynamicOn(app.OfAgent(v.a, agent, func(x *core.Agent) string {
		if len(x.Held) == 0 || !x.Running {
			return ""
		}
		return forms.Upper(left(x))
	}), func(text string) {
		if text == "" {
			return
		}
		kit.Strip(kit.Warn, func() {
			ui.Column().Style(kit.Grow, s.Gap(2)).Children(func() {
				ui.Text(text).Style(s.FontWeight(s.Medium), kit.Wide)
				ui.Text("It runs without. The agent can write that file itself, so it applies only if you allow it.").Style(s.Opacity(0.8))
			})
			kit.Button(kit.Outline, kit.XS, icon.ShieldAlert, "Review…", func() { v.a.Look(agent) })
		})
	})
}
