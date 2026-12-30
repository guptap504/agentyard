// Package problem is the report of a problem with agentyard: a GitHub issue,
// written here, read here in full, and sent by the user from their browser.
// internal/report makes it, and takes their names and keys out.
package problem

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/report"
)

// New is the feature.
func New(a *app.App) app.Feature {
	f := newForm(a)
	return app.Feature{Name: "problem", Overlay: f.dialog, Commands: func() []app.Command {
		return []app.Command{{ID: "report", Group: "agentyard", Title: "Report a problem…", Words: "bug issue github feedback error crash help", Icon: icon.MessageSquareText, Run: func() { a.ReportProblem(nil) }}}
	}}
}

// form is what's written, which stays when the dialog closes by mistake.
type form struct {
	a                         *app.App
	happened, expected, steps *ui.Signal[string]
	agent                     *ui.Signal[string]
	problem                   *ui.Signal[*report.Problem]
	withError, events, all    *ui.Signal[bool]
	facts                     *app.Load[*report.Facts]
	call                      *app.Call
}

func newForm(a *app.App) *form {
	return &form{a: a, happened: ui.NewSignal(""), expected: ui.NewSignal(""), steps: ui.NewSignal(""), agent: ui.NewSignal(""), problem: ui.NewSignal[*report.Problem](nil),
		withError: ui.NewSignal(true), events: ui.NewSignal(true), all: ui.NewSignal(false),
		facts: app.NewLoad(a, func() (*report.Facts, error) { return a.Core.Report(), nil }), call: a.NewCall()}
}

func (f *form) dialog() {
	open := kit.Bind(func() bool { return f.a.Report.Get() != nil }, func(on bool) {
		if !on {
			f.a.Report.Set(nil)
		}
	})
	ui.Watch(f.a.Report.Get, func(ask, _ *app.ReportAsk) {
		if ask == nil {
			return
		}
		f.problem.Set(ask.Problem)
		f.withError.Set(true)
		f.agent.Set(ask.Agent)
		f.facts.Reload()
	})
	kit.Dialog{Title: "Report a problem", Icon: icon.MessageSquareText, Width: 680,
		Description: "This becomes an issue on GitHub, which anyone can read. agentyard sends nothing: your browser opens with it filled in, and you send it there.",
		Keep:        f.call.Busy.Peek,
		Body:        f.body,
		Pinned:      func() { kit.ErrorBox(f.call.Err.Get, 4) },
		Footer: func() {
			kit.Button(kit.Ghost, kit.MD, icon.Save, "Save…", f.save).Disabled(f.empty)
			kit.Button(kit.Outline, kit.MD, icon.Copy, "Copy", f.copy).Disabled(f.empty)
			kit.BusyButton(kit.Default, kit.MD, nil, "Open on GitHub", f.call.Busy, f.file).Disabled(func() bool { return f.empty() || f.call.Busy.Get() })
		},
	}.Show(open)
}

// empty: there's nothing to report yet.
func (f *form) empty() bool {
	return !f.facts.Ready.Get() || f.happened.Get() == "" && (f.problem.Get() == nil || !f.withError.Get())
}

// made is the report as it's now; nil before what's known was read.
func (f *form) made() *report.Report {
	facts, w := f.facts.Value.Get(), report.Words{Happened: f.happened.Get(), Expected: f.expected.Get(), Steps: f.steps.Get(), Agent: f.agent.Get(), NoEvents: !f.events.Get(), AllEvents: f.all.Get()}
	if f.withError.Get() {
		w.Problem = f.problem.Get()
	}
	if facts == nil {
		return nil
	}
	return facts.Make(w)
}

func (f *form) body() {
	kit.Field{Label: "What happened?"}.Show(func() { kit.TextArea(f.happened, "What happened?", "", 3).AutoFocus() })
	kit.Field{Label: "Expected"}.Show(func() { kit.TextArea(f.expected, "Expected", "", 2) })
	kit.Field{Label: "Steps to repeat it"}.Show(func() { kit.TextArea(f.steps, "Steps to repeat it", "", 2) })
	kit.Field{Label: "Agent"}.Show(func() {
		kit.Select(f.agent, "Agent", func() []kit.Option {
			out := []kit.Option{{Value: "", Label: "None in particular"}}
			for _, x := range f.a.Snap.Get().Agents {
				out = append(out, kit.Option{Value: x.Address, Label: x.Address, Icon: icon.Agent})
			}
			return out
		})
	})
	ui.DynamicOn(f.problem.Get, func(p *report.Problem) {
		if p != nil {
			kit.Switch(f.withError, "The error", p.Part+": "+p.Error)
		}
	})
	kit.Switch(f.events, "What agentyard did just before", "Its last steps and warnings. Never what you or agents wrote, files, or pages.")
	ui.Show(f.events.Get, func() {
		kit.Switch(f.all, "More of them", "Up to 300 instead of 30. It may not fit in a link: then you paste the report on GitHub.")
	})
	kit.Field{Label: "The issue", Hint: "The names of agents, machines, folders, addresses and keys are taken out. Read it through before you send it."}.Show(func() {
		text := ui.NewMemo(func() string {
			if r := f.made(); r != nil {
				return r.Issue()
			}
			return "Reading what's known…"
		})
		ui.ScrollView().Label("The issue").Style(kit.Wide, s.Height(240), s.Padding(10), s.Radius(10), s.BorderWidth(1), s.BorderColor(kit.Hairline), s.Background(s.Palette.Background)).Children(func() {
			ui.Text(text.Get).Style(kit.Wide, kit.Mono, s.FontSize(11)).Selectable()
		})
	})
}

func (f *form) copy() {
	f.a.Copy(ui.Untrack(f.made).Issue())
	f.a.Hint("Report copied", "Paste it at "+report.New)
}

func (f *form) save() {
	r := ui.Untrack(f.made)
	app.Go(f.a, func() (string, error) {
		path, err := f.a.Sys.SaveAs("Save the report", "agentyard report "+time.Now().Format("2006-01-02 1504")+".md")
		if path == "" || err != nil {
			return "", err
		}
		return path, f.a.Core.SaveReport(path, r)
	}, func(path string, err error) {
		switch {
		case err != nil:
			f.call.Err.Set(err.Error())
		case path != "":
			f.a.Toast(ui.Toast{ID: "report", Type: "success", Title: "Report saved", Description: path, Action: "Show", OnAction: func() {
				f.a.Act("Showing the file", func() error { return f.a.Sys.Reveal(path) })
			}})
		}
	})
}

func (f *form) file() {
	r := ui.Untrack(f.made)
	var fit report.Fit
	f.call.Run(func() (err error) {
		fit, err = f.a.Core.FileReport(r)
		return err
	}, func() {
		f.a.Report.Set(nil)
		for _, v := range []*ui.Signal[string]{f.happened, f.expected, f.steps} {
			v.Set("")
		}
		f.all.Set(false)
		if fit == report.Whole {
			return
		}
		f.a.Copy(r.Issue())
		text := "It was too long for a link. Paste it on GitHub, in the issue that just opened."
		if fit == report.Shorter {
			text = "It was too long for a link, so GitHub shows a shorter one. That one is enough to go by; paste the whole one over it if you can."
		}
		f.a.Toast(ui.Toast{ID: "report", Title: "The whole report is on your clipboard", Description: text, Timeout: -1})
	})
}
