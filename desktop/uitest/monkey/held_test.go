package monkey

import (
	"runtime"
	"testing"
	"time"
	"weak"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// A window that closes is let go of, whatever was done in it: on macOS the app
// goes on without one, and makes another. What outlives the window (a form, a
// feature, the shell) mustn't keep an element of it, or all of it stays: its
// elements, texts and pictures.
func TestClosedWindowIsLetGo(t *testing.T) {
	cases := map[string]func(r *uitest.Rig){
		"nothing": func(r *uitest.Rig) {},
		"go web":  func(r *uitest.Rig) { r.Go("web") },
		"add": func(r *uitest.Rig) {
			r.App.AddProject.Set(&app.AddProject{})
			r.Settle()
			r.App.AddProject.Set(nil)
			r.Settle()
		},
		"add devbox": func(r *uitest.Rig) {
			r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
			r.Settle()
			r.App.AddProject.Set(nil)
			r.Settle()
		},
		"orch": func(r *uitest.Rig) {
			r.App.AddOrchestrator.Set(true)
			r.Settle()
			r.App.AddOrchestrator.Set(false)
			r.Settle()
		},
		"settings": func(r *uitest.Rig) {
			r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
			r.Settle()
			r.App.AgentSettings.Set(nil)
			r.Settle()
		},
		"editor":       func(r *uitest.Rig) { r.App.ShowPane("web", app.Editor); r.Settle(); r.Advance(time.Second) },
		"canvas":       func(r *uitest.Rig) { r.App.ShowPane("web", app.Canvas); r.Settle(); r.Advance(time.Second) },
		"find":         func(r *uitest.Rig) { r.Go("web"); r.Press(keys.Find); r.Settle() },
		"palette":      func(r *uitest.Rig) { r.Press(keys.Palette); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"switcher":     func(r *uitest.Rig) { r.Press(keys.Agents); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"gofile":       func(r *uitest.Rig) { r.Go("web"); r.Press(keys.GoFile); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"shortcuts":    func(r *uitest.Rig) { r.Press(keys.Shortcuts); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"settings app": func(r *uitest.Rig) { r.Press(keys.Settings); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"messages":     func(r *uitest.Rig) { r.Press(keys.ViewMessages); r.Settle() },
		"activity":     func(r *uitest.Rig) { r.Press(keys.ViewActivity); r.Settle() },
		"peers":        func(r *uitest.Rig) { r.Press(keys.ViewPeers); r.Settle() },
		"machines":     func(r *uitest.Rig) { r.Press(keys.ViewMachines); r.Settle() },
		"machine":      func(r *uitest.Rig) { r.App.HostSheet.Set("devbox"); r.Settle(); r.App.HostSheet.Set(""); r.Settle() },
		"add machine": func(r *uitest.Rig) {
			r.App.AddMachine.Set(&app.AddMachine{})
			r.Settle()
			r.App.AddMachine.Set(nil)
			r.Settle()
		},
		"toast":     func(r *uitest.Rig) { r.App.Toast(ui.Toast{ID: "x", Title: "x", Timeout: -1}); r.Settle() },
		"notices":   func(r *uitest.Rig) { r.Go("web"); r.Press(keys.Notices); r.Settle() },
		"controls":  func(r *uitest.Rig) { r.Go("web"); r.Press(keys.Controls); r.Settle() },
		"click web": func(r *uitest.Rig) { r.Go("web"); r.Click("web"); r.Settle() },
		"new shell": func(r *uitest.Rig) { r.Go("api"); r.Press(keys.NewShell); r.Settle() },
	}
	for name, do := range cases {
		r := uitest.New(t)
		do(r)
		old := weak.Make(r.App.Window())
		r.Tester.Close()
		r.Tester = ui.NewTester(r.Shell.View, 1320, 840)
		r.SetTitleBar(uitest.MacBar)
		r.Settle()
		r.Advance(3 * time.Second)
		r.Settle()
		for range 3 {
			runtime.GC()
		}
		if old.Value() != nil {
			t.Errorf("after %s, the window that closed is still held", name)
		}
	}
}
