// Package settings is the app's own settings (Settings…, ⌘,): how it looks,
// keeping the computer awake, its updates, the launcher's shortcut. The other
// sections (app.SettingViews) are with the features they're about.
package settings

import (
	"errors"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// New is the feature.
func New(a *app.App) app.Feature {
	return app.Feature{Name: "settings", Overlay: func() { importDialog(a) }, Screens: map[app.Kind]app.Screen{
		app.General: {Title: "General", Body: func() { kit.Settings(func() { general(a) }) }},
		app.Updates: {Title: "Updates", Body: func() { kit.Settings(func() { updates(a) }) }},
	}, Commands: func() []app.Command {
		return []app.Command{
			{ID: "backup", Title: "Back up settings…", Words: "export save copy agents machines file", Icon: icon.Save, Run: func() { back(a) }},
			{ID: "import", Title: "Import settings…", Words: "restore backup load new computer file", Icon: icon.FolderOpen, Run: a.PickBackup},
		}
	}}
}

// section is a kit.Section that breaks alone.
func section(a *app.App, ic *ui.SVG, title, detail string, fn func()) {
	a.Part("“"+title+"”", app.RoomSection, func() { kit.Section(ic, title, detail, fn) })
}

func general(a *app.App) {
	section(a, icon.SunMoon, "Appearance", "", func() {
		kit.Field{Label: "Theme"}.Show(func() {
			kit.Segments(kit.Bind(a.Theme.Get, a.SetTheme), "Theme", []kit.Option{
				{Value: "system", Label: "System", Icon: icon.Monitor}, {Value: "light", Label: "Light", Icon: icon.Sun}, {Value: "dark", Label: "Dark", Icon: icon.Moon}})
		})
		kit.Switch(kit.Bind(a.TermDark.Get, a.SetTermDark), "Dark terminal in light mode", "")
	})
	lid := a.Core.HasLid()
	awake := "So that agents go on while you're away. The screen stays on too, so it doesn't lock by itself. Closing the lid can still put the computer to sleep."
	if lid {
		awake = "So that agents go on while you're away. The screen stays on too, so it doesn't lock by itself."
	}
	section(a, icon.Coffee, "Keep this computer awake", awake, func() {
		mode := kit.Bind(func() string { return string(a.Awake.Get().Mode) }, func(m string) { a.Core.SetKeepAwake(core.KeepAwake(m)) })
		kit.Select(mode, "Keep this computer awake", func() []kit.Option {
			return []kit.Option{
				{Value: string(core.AwakeOff), Label: "Off"},
				{Value: string(core.AwakeWorking), Label: "While agents are working", Detail: "On any machine, until all have been idle for 2 minutes. One that waits, for background work or for you, isn't idle. One that stopped or failed is."},
				{Value: string(core.AwakeAlways), Label: "Always while agentyard is open"},
			}
		})
		ui.Show(func() bool { return lid && a.Awake.Get().Mode != core.AwakeOff }, func() {
			kit.Switch(kit.Bind(func() bool { return a.Awake.Get().Closed }, a.Core.SetKeepAwakeClosed), "Also with the lid closed",
				"Don't carry it in a bag like that: it gets hot. On battery, it goes to sleep once 20% is left.")
		})
		ui.DynamicOn(func() string { return a.Awake.Get().Reason }, func(why string) {
			if why != "" {
				ui.Text("Awake now: " + why + ".").Style(kit.Small)
			}
		})
	})
	section(a, icon.Zap, "Launcher", "A key that finds an agent from any app, while agentyard runs.", func() {
		on := kit.Bind(func() bool { return a.Launcher.Get().On }, func(on bool) { p := a.Launcher.Peek(); p.On = on; a.SetLauncher(p) })
		kit.Switch(on, "Use the launcher", "")
		kit.Field{Label: "Shortcut", Why: func() string {
			if on.Get() {
				return ""
			}
			return "The launcher is off."
		}, Error: a.LauncherError.Get}.Show(func() {
			rec := ui.ShortcutRecorder(kit.Bind(func() ui.KeyShortcut {
				k, _ := ui.ParseKeyShortcut(a.Launcher.Get().Keys)
				return k
			}, func(k ui.KeyShortcut) {
				p := a.Launcher.Peek()
				if k.IsZero() {
					p.On = false // it keeps the shortcut for when it's back on
				} else {
					p.Keys = k.Accelerator()
				}
				a.SetLauncher(p)
			}))
			rec.Validate(func(k ui.KeyShortcut) error {
				if a.Keys.ActionOf(k.Mods, k.Key) != "" {
					return errors.New("agentyard uses it in its own window")
				}
				return nil
			}).OnRecording(a.Recording.Set)
			rec.Label("The launcher's shortcut")
		})
	})
	for _, f := range a.Features {
		if f.General != nil {
			a.Part("This section", app.RoomSection, f.General)
		}
	}
	section(a, icon.Terminal, "Command line", "The agentyard command, in your own terminal.", func() {
		ui.Row().Style(kit.Row, kit.Wide).Children(func() {
			kit.Button(kit.Outline, kit.SM, nil, "Add agentyard to PATH", func() { addCommand(a) })
		})
	})
	section(a, icon.Save, "Backup", "Your agents, machines, links, scheduled tasks and the choices here in one file, for when this computer is erased or you get another. Not in it: "+core.NotInBackup+".", func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Wrap(true), s.Gap(8)).Children(func() {
			kit.Button(kit.Outline, kit.SM, icon.Save, "Back up settings…", func() { back(a) })
			kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "Import settings…", a.PickBackup)
		})
	})
	if a.Update.Peek().Store {
		section(a, icon.Trash2, "Removing agentyard", "Windows removes the app alone: its agents stop a few minutes later, and agentyard's data stays in the .agentyard folder of your user folder. To remove that too, do it here first.", func() {
			ui.Row().Style(kit.Row, kit.Wide).Children(func() {
				kit.Button(kit.Outline, kit.SM, nil, "Delete agentyard's data…", func() {
					a.DeleteData.Set(true)
					a.StopAgentyard.Set(true)
				})
			})
		})
	}
}

func updates(a *app.App) {
	kit.Alone("", func() {
		if a.Update.Peek().Store {
			ui.Row().Style(kit.Row, kit.Wide).Children(func() {
				ui.Text("This is agentyard "+a.Update.Peek().Current+", from the Microsoft Store, which updates it. Agents keep running.").Style(kit.Small, kit.Grow)
				kit.Button(kit.Outline, kit.SM, nil, "Check for updates…", a.Core.CheckForUpdates)
			})
			return
		}
		set := func(f func(check, download *bool)) {
			u := a.Update.Peek()
			f(&u.AutoCheck, &u.AutoDownload)
			a.Core.SetAutoUpdate(u.AutoCheck, u.AutoDownload)
		}
		kit.Switch(kit.Bind(func() bool { return a.Update.Get().AutoCheck }, func(on bool) { set(func(c, _ *bool) { *c = on }) }),
			"Check for updates by itself", "A few times a day")
		kit.Switch(kit.Bind(func() bool { return a.Update.Get().AutoDownload }, func(on bool) { set(func(_, d *bool) { *d = on }) }),
			"Install them without asking", "They run once the app restarts; agents keep running")
		ui.Row().Style(kit.Row, kit.Wide).Children(func() {
			ui.Text(func() string { return line(a.Update.Get(), time.Now()) }).Style(kit.Small, kit.Grow)
			ui.DynamicOn(func() string { text, _ := a.NextUpdate(); return text }, func(text string) {
				kit.Button(kit.Outline, kit.SM, nil, text, func() {
					_, do := a.NextUpdate()
					do()
				})
			})
		})
	})
}

// addCommand has agentyard work in the user's terminals, and says how.
func addCommand(a *app.App) {
	const doing = "Adding agentyard to PATH"
	app.Go(a, a.Core.AddCommand, func(file string, err error) {
		if err != nil {
			a.Fail(doing, err)
			return
		}
		a.CloseToast("act:" + doing)
		t := ui.Toast{ID: "command", Type: "success", Title: "agentyard is on your PATH", Description: "Type agentyard in a new terminal."}
		if file != "" {
			t.Description = "Added to " + file + ". Open a new terminal to use it."
		}
		a.Toast(t)
	})
}

// line says where the updater is.
func line(u core.UpdateInfo, now time.Time) string {
	out := "This is agentyard " + u.Current
	switch {
	case u.Installed:
		return out + "; a newer one runs once the app restarts."
	case u.Available != "":
		return out + "; " + u.Available + " is available."
	case u.Checked.IsZero():
		return out + "."
	}
	d := now.Sub(u.Checked)
	switch {
	case d < 2*time.Minute:
		return out + ", the latest as of now."
	case d < 2*time.Hour:
		return out + ", the latest " + kit.Plural(int(d/time.Minute), "minute") + " ago."
	case d < 48*time.Hour:
		return out + ", the latest " + kit.Plural(int(d/time.Hour), "hour") + " ago."
	}
	return out + ", the latest on " + u.Checked.Format("2 January") + "."
}
