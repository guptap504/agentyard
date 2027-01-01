// Package launcher is a panel over every app that goes to an agent: its
// shortcut shows it, wherever the user is, while agentyard runs.
//
// It follows App.Launcher, lets go of the shortcut while App.Recording, and
// says in App.LauncherError why one couldn't be had. The panel is
// native.Panel, its contents switcher.Pick's. Until the shortcut is first
// pressed there is no panel, and while it's hidden it has no contents: it
// follows nothing and draws nothing.
//
// agentyard is an ordinary app: no tray icon, no accessory policy, no start at
// login. What the panel can do is go somewhere; a held task opens in
// Messages, where all of it can be read, and is never approved from here.
package launcher

import (
	"math"

	"github.com/egoist/mygo/ui"

	s "github.com/egoist/mygo/style"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/switcher"
)

const width, height, least = 640, 420, 120

// New is the feature.
func New(a *app.App) app.Feature {
	l := &launcher{a: a, open: ui.NewSignal(false)}
	return app.Feature{Name: "launcher", Start: l.start, Sheet: func() []keys.Group {
		p := a.Launcher.Peek()
		if !p.On {
			return nil
		}
		return []keys.Group{{Title: "In any app", Items: []keys.Item{{Keys: []string{label(p.Keys)}, Text: "Find an agent or one of its windows (Settings changes the key, or turns it off)"}}}}
	}}
}

type launcher struct {
	a     *app.App
	panel native.Panel     // from the first press on
	open  *ui.Signal[bool] // it shows, and has contents

	keys string // the shortcut held now, "" none
	off  func() // lets go of it
	last string // the last one that could be had
}

func (l *launcher) start() {
	a := l.a
	type want struct {
		app.LauncherPrefs
		recording bool
	}
	ui.Watch(func() want { return want{a.Launcher.Get(), a.Recording.Get()} }, func(w, _ want) {
		a.Post(l.follow)
	})
}

// follow holds the shortcut the preferences say. A new one is had before the
// old is let go, so that one that's taken leaves the launcher as it was.
func (l *launcher) follow() {
	a, p := l.a, l.a.Launcher.Peek()
	switch {
	case a.Recording.Peek():
		l.release() // else its keys would open the panel, not be recorded
		return
	case !p.On || p.Keys == "":
		l.release()
		a.LauncherError.Set("")
		return
	case p.Keys == l.keys:
		return
	}
	err := l.take(p.Keys)
	if err == nil {
		a.LauncherError.Set("")
		return
	}
	why := label(p.Keys) + " can't be used (" + err.Error() + ")"
	if l.last == "" || l.last == p.Keys {
		a.LauncherError.Set(why + ". Record another.")
		if a.View.Peek().Kind == app.General {
			return // it shows there
		}
		a.ToastGo(ui.Toast{ID: "launcher", Type: "warning", Title: "The launcher has no shortcut", Description: why + ".", Action: "Settings", OnAction: func() { a.Show(app.View{Kind: app.General}) }})
		return
	}
	if l.keys == "" { // let go for the recording
		if err := l.take(l.last); err != nil {
			a.LauncherError.Set(why + ", and " + label(l.last) + " neither. Record another.")
			return
		}
	}
	a.LauncherError.Set(why + ". " + label(l.keys) + " still opens the launcher.")
	p.Keys = l.keys
	a.SetLauncher(p)
}

func (l *launcher) take(k string) error {
	off, err := l.a.Sys.GlobalShortcut(k, l.toggle, func(got string) {
		if l.keys != k {
			return
		}
		switch {
		case got == "":
			l.a.LauncherError.Set("Your desktop gave the launcher no keys. Choose some in its keyboard settings.")
		default:
			l.a.LauncherError.Set("")
		}
	})
	if err != nil {
		return err
	}
	l.release()
	l.keys, l.off, l.last = k, off, k
	return nil
}

func (l *launcher) release() {
	if l.off != nil {
		l.off()
	}
	l.keys, l.off = "", nil
}

// toggle is the shortcut.
func (l *launcher) toggle() {
	if l.panel == nil {
		l.panel = l.a.Sys.NewPanel(native.PanelOptions{Title: "Go to an agent", Width: width, Height: height, View: l.view, OnHide: func() { l.open.Set(false) }})
	}
	if l.panel.Visible() {
		l.panel.Hide()
		return
	}
	l.a.Core.Wake() // the mesh is read less often behind other apps
	l.open.Set(true)
	l.panel.Show()
}

// view is the panel's; it lasts as long as the panel, its contents only
// while it shows.
func (l *launcher) view() {
	a, c := l.a, ui.Current()
	c.SetThemes(kit.Light, kit.Dark)
	vibrant := c.Vibrancy()
	c.Root().Style(s.Dynamic(func() s.Attr {
		if vibrant.Get() {
			return s.Background(s.Transparent)
		}
		return s.Background(kit.Popover)
	}))
	ui.Shortcut(0, ui.KeyEscape, func() { l.panel.Hide() }) // with nothing in it that has the keyboard
	ui.Show(l.open, func() {
		q := ui.NewSignal("")
		// The panel is as high as what was found.
		all := ui.Column()
		at := all.Size()
		ui.Watch(func() float32 { return at.Get().Height }, func(h, _ float32) {
			if h > 0 {
				a.Post(func() { l.panel.SetHeight(int(math.Ceil(float64(h)))) })
			}
		})
		all.Style(kit.Wide, s.MinHeight(least), s.MaxHeight(height), s.Padding(8), s.Gap(4), s.FontSize(14)).OnKey(func(e ui.KeyEvent) bool {
			if e.Key != ui.KeyEscape {
				return false
			}
			if q.Peek() != "" {
				q.Set("")
			} else {
				l.panel.Hide()
			}
			return true
		}).Children(func() {
			a.Part("The launcher", app.RoomFill, func() { l.pick(q) })
		})
	})
}

func (l *launcher) pick(q *ui.Signal[string]) {
	a := l.a
	switcher.Pick(switcher.Options{
		Mesh:    a.Snap.Get,
		Windows: func(agent string) []core.Window { return a.Tabs(agent).Windows },
		// The panel first: the app the user was in has the keyboard back
		// before the main window takes it.
		Choose: func(t app.Target) { l.panel.Hide(); a.Go(t) },
		Footer: func() { ui.Text("esc close") },
	}).Show(q)
}

// label writes an accelerator as menus do: ⌥⇧Space.
func label(accelerator string) string {
	k, err := ui.ParseKeyShortcut(accelerator)
	if err != nil {
		return accelerator
	}
	return k.String()
}
