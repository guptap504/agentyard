package monkey

import (
	"fmt"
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
			r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
			r.Settle()
			r.App.AddProject.Set(nil)
			r.Settle()
		},
		"settings": func(r *uitest.Rig) {
			r.App.AgentSettings.Set(&app.AgentSettings{Agent: "web"})
			r.Settle()
			r.App.AgentSettings.Set(nil)
			r.Settle()
		},
		"report": func(r *uitest.Rig) {
			r.App.ReportProblem(nil)
			r.Settle()
			r.Fill("What happened?", "x")
			r.App.Report.Set(nil)
			r.Settle()
		},
		"connectors": func(r *uitest.Rig) { // and its editor
			r.App.ShowMachine("", app.Connectors)
			r.Until("the connectors", func() bool { return r.HasText("Gmail") })
			r.ScrollTo("More for the connector GitHub")
			r.Click("More for the connector GitHub")
			if err := r.ChooseMenuItem("Edit its script"); err != nil {
				r.T.Fatal(err)
			}
			r.Until("its text", func() bool { return r.HasText("No mistakes found") })
			r.Click("All connectors")
			r.Settle()
		},
		"connector, in its editor": func(r *uitest.Rig) {
			r.App.ShowMachine("", app.Connectors)
			r.Until("the connectors", func() bool { return r.HasText("Gmail") })
			r.ScrollTo("More for the connector GitHub")
			r.Click("More for the connector GitHub")
			if err := r.ChooseMenuItem("Edit its script"); err != nil {
				r.T.Fatal(err)
			}
			r.Until("its text", func() bool { return r.HasText("No mistakes found") })
			r.Settle()
		},
		"editor":   func(r *uitest.Rig) { r.App.ShowPane("web", app.Editor); r.Settle(); r.Advance(time.Second) },
		"canvas":   func(r *uitest.Rig) { r.App.ShowPane("web", app.Canvas); r.Settle(); r.Advance(time.Second) },
		"find":     func(r *uitest.Rig) { r.Go("web"); r.Press(keys.Find); r.Settle() },
		"palette":  func(r *uitest.Rig) { r.Press(keys.Palette); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"switcher": func(r *uitest.Rig) { r.Press(keys.Agents); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"gofile":   func(r *uitest.Rig) { r.Go("web"); r.Press(keys.GoFile); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"find in files": func(r *uitest.Rig) {
			r.Go("web")
			r.Press(keys.FindInFiles)
			r.Type("login")
			r.Settle()
			r.Key(0, ui.KeyEscape)
			r.Settle()
		},
		"find in files, searching": func(r *uitest.Rig) { // the window closes on a search under way
			r.Go("web")
			r.Press(keys.FindInFiles)
			r.Type("login")
			r.Frame()
		},
		"shortcuts":    func(r *uitest.Rig) { r.Press(keys.Shortcuts); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"settings app": func(r *uitest.Rig) { r.Press(keys.Settings); r.Settle(); r.Key(0, ui.KeyEscape); r.Settle() },
		"results":      func(r *uitest.Rig) { r.Press(keys.ViewResults); r.Settle(); r.Click("Sign-ups by week"); r.Settle() },
		"result page": func(r *uitest.Rig) {
			r.Press(keys.ViewResults)
			r.Settle()
			r.Click("Cost of the cluster, new")
			r.Settle()
		},
		"result, its tab closed": func(r *uitest.Rig) {
			r.App.ShowPane("web", app.Works)
			r.Settle()
			r.Advance(time.Second)
			r.App.CloseTab("web", app.Tab{Pane: app.Works})
			r.Settle()
		},
		"scheduled":       func(r *uitest.Rig) { r.Show(app.Scheduled) },
		"scheduled sheet": func(r *uitest.Rig) { r.Show(app.Scheduled); r.Click("Change Nightly tests"); r.Settle() },
		"messages":        func(r *uitest.Rig) { r.Press(keys.ViewMessages); r.Settle() },
		"activity":        func(r *uitest.Rig) { r.Show(app.Activity) },
		"peers":           func(r *uitest.Rig) { r.Show(app.Peers) },
		"machines":        func(r *uitest.Rig) { r.Show(app.Machines) },
		"machine": func(r *uitest.Rig) {
			r.App.ShowMachine("devbox", app.Overview)
			r.Settle()
			r.App.Show(app.View{Kind: app.Machines})
			r.Settle()
		},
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
	cases["file"] = func(r *uitest.Rig) {
		r.App.ShowPane("web", app.Editor)
		r.Until("the files", func() bool { return r.HasText("README.md") })
		r.Click("README.md")
		r.Until("the file", func() bool { return r.HasText("Markdown") })
		r.Settle()
	}
	cases["file, its tab closed"] = func(r *uitest.Rig) {
		cases["file"](r)
		r.App.CloseTab("web", app.Tab{Pane: app.Editor})
		r.Settle()
	}
	cases["changes"] = func(r *uitest.Rig) {
		r.App.ShowPane("web", app.Editor)
		r.Until("the files", func() bool { return r.HasText("README.md") })
		r.Click("Changes")
		r.Settle()
		r.Advance(time.Second)
		r.App.CloseTab("web", app.Tab{Pane: app.Editor})
		r.Settle()
	}
	cases["canvas, its tab closed"] = func(r *uitest.Rig) {
		r.App.ShowPane("web", app.Canvas)
		r.Settle()
		r.Advance(time.Second)
		r.App.CloseTab("web", app.Tab{Pane: app.Canvas})
		r.Settle()
	}
	browse := func(r *uitest.Rig) *uitest.Page {
		r.App.Browse("web", "https://example.com")
		r.Settle()
		r.App.Browse("web", "https://example.org")
		r.Settle()
		r.Advance(time.Second)
		return r.Engine.Pages[1]
	}
	cases["browser"] = func(r *uitest.Rig) { browse(r) }
	cases["browser, empty"] = func(r *uitest.Rig) { r.App.ShowPane("web", app.Browser); r.Settle() }
	cases["browser, its tab closed"] = func(r *uitest.Rig) {
		browse(r)
		r.App.CloseTab("web", app.Tab{Pane: app.Browser})
		r.Settle()
	}
	cases["browser, asking"] = func(r *uitest.Rig) {
		browse(r).Ask(app.PageQuestion{Kind: "confirm", From: "example.org", Text: "Sure?"})
		r.Settle()
	}
	cases["browser, finding and downloading"] = func(r *uitest.Rig) {
		p := browse(r)
		p.Options.OnDownload(app.Download{ID: 1, Name: "a.zip"})
		r.Settle()
		r.Click("Downloads")
		r.Key(0, ui.KeyEscape)
		r.App.Do(keys.Find)
		r.Settle()
	}
	// The next window makes again what was on screen, and what kept the old
	// one's then keeps the new one's: so each is also left for Home first,
	// which the next window shows, with nothing made again.
	for name, do := range cases {
		for _, home := range []bool{false, true} {
			r := uitest.New(t)
			do(r)
			if home {
				name += ", then Home"
				r.App.Show(app.View{Kind: app.Home})
				r.Settle()
			}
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
			r.Tester.Close() // or the next case has this window's foot too
		}
	}
}

// With two files open in an agent's editor, the one behind the other kept the
// window it was last shown in.
func TestClosedWindowIsLetGoByAFileBehindAnother(t *testing.T) {
	r := uitest.New(t)
	r.App.ShowPane("web", app.Editor)
	r.Until("the files", func() bool { return r.HasText("README.md") })
	r.Click("README.md")
	r.Until("the file", func() bool { return r.HasText("Markdown") })
	r.Click("package.json")
	r.Until("the other file", func() bool { return r.HasText("JSON") })
	r.Settle()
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
		t.Error("the window that closed is still held")
	}
}

// A project is watched while its editor is on screen, and no longer: each
// watch is a goroutine here and, in the app, the system's watch of every
// folder of the project, which an app that's open for days mustn't pile up.
func TestFolderWatchIsLetGo(t *testing.T) {
	r := uitest.New(t)
	watching := func(want int, when string) {
		t.Helper()
		r.Until(fmt.Sprintf("%d watches %s", want, when), func() bool { return r.Sys.Watching() == want })
	}
	watching(0, "before an editor shows")
	for range 30 {
		r.App.ShowPane("web", app.Editor)
		r.Settle()
		watching(1, "with web's editor on screen")
		r.App.ShowPane("api", app.Editor)
		r.Settle()
		watching(1, "with api's on screen instead")
		r.Press(keys.ViewMessages)
		r.Settle()
		watching(0, "on another page")
		r.App.ShowAgent("web")
		r.Settle()
		watching(1, "back on the agent, whose tab is the editor")
		// The window closes, and the app goes on without one.
		r.Tester.Close()
		watching(0, "with no window")
		r.Tester = ui.NewTester(r.Shell.View, 1320, 840)
		r.SetTitleBar(uitest.MacBar)
		r.Settle()
		watching(1, "in the window made again")
		r.App.ShowTab("web", app.Tab{}) // its terminal
		r.Settle()
		watching(0, "on its terminal")
	}
	if n := len(r.Sys.Watched()); n < 90 {
		t.Fatalf("only %d watches were asked for", n)
	}
}
