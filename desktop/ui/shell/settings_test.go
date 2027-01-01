package shell_test

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The settings are pages beside a list of them. They open where they were
// left, and their key goes back to what was on screen before.
func TestSettingsPages(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Press(keys.Settings)
	at := func(k app.Kind) {
		t.Helper()
		r.Settle()
		if got := r.App.View.Peek().Kind; got != k {
			t.Fatalf("on %s, not %s", got, k)
		}
	}
	at(app.General)
	r.Shots("settings-general")
	for _, v := range app.SettingViews {
		r.Click(v.Title)
		at(v.Kind)
		if x, ok := r.AccessByRole(ui.RoleButton, v.Title); !ok || !x.Checked {
			t.Errorf("%s isn't marked in the list: %+v", v.Title, x)
		}
		r.Shots("settings-" + string(v.Kind))
	}
	r.Press(keys.Settings)
	at(app.Agent)
	r.Press(keys.Settings)
	at(app.Background)
	r.Press(keys.Back)
	at(app.Agent)
}

// With little room the list is its icons, which still say what they are.
func TestSettingsNarrow(t *testing.T) {
	r := uitest.New(t, uitest.Options{Width: 720, Height: 560})
	r.Press(keys.Settings)
	r.Settle()
	r.Shots("settings-narrow")
	if nav, ok := r.AccessByRole(ui.RoleNavigation, "Settings"); !ok || nav.Bounds.W > 60 {
		t.Errorf("the list is %+v", nav.Bounds)
	}
	r.Click("Machines")
	r.Settle()
	if got := r.App.View.Peek().Kind; got != app.Machines {
		t.Errorf("on %s", got)
	}
	r.Shots("settings-narrow-machines")
}
