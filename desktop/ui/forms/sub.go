package forms

import (
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// OpenSub fills the form with what one of main's subagents has of its own.
// Whatever is left out is main's.
func (f *Form) OpenSub(main core.Agent, x core.Subagent) {
	f.main = &main
	f.Open("", app.Host(main.Card), core.Settings{Harness: x.Harness, Model: x.Model, Description: x.Description, Instructions: x.Instructions})
}

// Sub is what the form says, in a handler.
func (f *Form) Sub() core.Subagent {
	v := f.Settings()
	return core.Subagent{Harness: v.Harness, Model: v.Model, Description: v.Description, Instructions: strings.TrimSpace(v.Instructions)}
}

// SubFields are a subagent's own settings.
func (f *Form) SubFields() {
	ui.Show(func() bool { return f.Machine.Err() != "" }, f.waiting)
	kit.Field{Label: "What it's for", Icon: icon.FileText, Hint: "Other agents see this, so they know what to send it."}.Show(func() {
		kit.TextField(f.Description, "What it's for", "e.g. reviews each change before it's committed")
	})
	f.harness()
	f.model()
	kit.Field{Label: "Instructions", Icon: icon.MessageSquareText, Hint: "Extra text for its system prompt. The project's own instructions are still read as usual."}.Show(func() {
		kit.TextArea(f.Instructions, "Instructions", "e.g. Look for bugs and missing tests. Don't change files.", 3)
	})
}

// SubProblem is why a subagent can't be as the form says. It's followed.
func (f *Form) SubProblem() string {
	if strings.ContainsAny(strings.TrimSpace(f.Model.Get()), " \t") {
		return "A model ID has no spaces."
	}
	return ""
}

// otherHarness says what a harness that isn't the main agent's takes.
func (f *Form) otherHarness() string {
	if h := f.Harness.Get(); f.main == nil || h == "" || h == f.main.Harness {
		return ""
	}
	return "If " + f.main.Address + " runs in a sandbox, restart " + f.main.Address + " once after you save this: its sandbox has to have this one too."
}

// harnessNow is the harness that's chosen, or that the agent gets with none
// chosen: a subagent has its main agent's.
func (f *Form) harnessNow(m core.Machine, chosen string) string {
	if chosen == "" && f.main != nil {
		return f.main.Harness
	}
	return HarnessOf(m, chosen)
}

// modelDefault is what it uses with no model chosen. It's followed.
func (f *Form) modelDefault() string {
	if h := f.Harness.Get(); f.main != nil && (h == "" || h == f.main.Harness) && f.main.Model != nil && *f.main.Model != "" {
		return "the same as " + f.main.Address + ", " + *f.main.Model
	}
	return HarnessName(f.Machine.Get(), f.harnessNow(f.Machine.Get(), f.Harness.Get())) + "'s own default"
}
