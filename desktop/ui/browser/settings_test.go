package browser_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// The browser's versions are in the settings: it's only on this computer.
func TestVersionsInSettings(t *testing.T) {
	r := uitest.New(t)
	r.App.Show(app.View{Kind: app.Browsing})
	r.Settle()
	r.ScrollTo("Versions on " + forms.Here())
	r.Click("Versions on " + forms.Here())
	r.Settle()
	r.Has("browser", "ad blocker", "not installed")
	r.Hasnt("gVisor", "devcontainer CLI")
	r.ScrollTo("Install ad blocker on " + forms.Here())
	r.Shots("settings-browser")
	r.Click("Install ad blocker on " + forms.Here())
	r.Settle()
	r.Called("InstallVersion ublock")
}
