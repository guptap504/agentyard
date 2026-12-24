package add

import (
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// browser picks a folder on another machine, where there's no system picker:
// its subfolders, git repositories first, a level at a time, as its daemon
// lists them.
func browser(a *app.App, host func() string, path *ui.Signal[string]) {
	open := ui.NewSignal(false)
	at, list := ui.NewSignal("~"), app.NewLoad(a, func() (core.Dirs, error) { return core.Dirs{}, nil })
	shown := ui.NewSignalFunc(core.Dirs{}, nil) // the last folder that could be read
	read := func(dir string) {
		at.Set(dir)
		h := host()
		list.Fetch(func() (core.Dirs, error) { return a.Core.Dirs(h, dir) })
	}
	home := false // home is where it starts when the path typed is no folder
	ui.Watch(open.Get, func(on, _ bool) {
		if !on {
			return
		}
		shown.Set(core.Dirs{})
		home = strings.TrimSpace(path.Peek()) == ""
		if home {
			read("~")
		} else {
			read(strings.TrimSpace(path.Peek()))
		}
	})
	ui.Watch(list.Err.Get, func(e, _ string) {
		if e != "" && !home {
			home = true
			read("~")
		}
	})
	ui.Watch(func() string {
		if !list.Ready.Get() {
			return ""
		}
		return at.Get()
	}, func(dir, _ string) {
		if dir != "" {
			home = true
			shown.Set(list.Value.Peek())
		}
	})
	choose := func(dir string) { path.Set(dir); open.Set(false) }

	b := kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "Browse…", func() { open.Set(!open.Peek()) })
	kit.Popup(b, open, 400, func() {
		ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(6)).Children(func() {
			kit.IconButton(kit.XS, icon.CornerLeftUp, "Up a folder", "", func() { read(shown.Peek().Parent) }).Disabled(func() bool { return shown.Get().Parent == "" })
			ui.Text(func() string { return host() + ":" + at.Get() }).Style(kit.Mono, kit.Grow, kit.One, s.FontSize(12))
			ui.Show(list.Busy, func() { kit.Spinner(14) })
		})
		kit.ErrorBox(func() string {
			if e := list.Err.Get(); e != "" {
				return "Couldn't open " + at.Get() + ": " + e
			}
			return ""
		})
		ui.ScrollView().Label("Folders").Style(kit.Wide, s.Height(288)).Children(func() {
			ui.Dynamic(func() {
				d := shown.Get()
				if d.Path == "" {
					return
				}
				if len(d.Dirs) == 0 {
					ui.Text("No folders in here.").Style(kit.Small, s.Padding(12))
				}
				for _, x := range d.Dirs {
					dir := join(d.Path, x.Name)
					ui.Row().Style(kit.Row, kit.Wide, s.Radius(8), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
						ui.ButtonBase().Label("Open "+x.Name).OnClick(func() { read(dir) }).Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Gap(8), s.Padding(6, 8), s.Radius(8), s.FontSize(14)).Children(func() {
							if x.Git {
								ui.Icon(icon.FolderGit2).Style(kit.I16, s.TextColor(kit.Green))
							} else {
								ui.Icon(icon.Folder).Style(kit.I16, kit.Muted)
							}
							ui.Text(x.Name).Style(kit.One)
							if x.Git {
								kit.Badge(kit.Good, "git")
							}
						})
						kit.Button(kit.Ghost, kit.XS, nil, "Choose", func() { choose(dir) }).Label("Choose " + x.Name)
					})
				}
			})
		})
		ui.Dynamic(func() {
			d := shown.Get()
			top, isHome := d.Path == "" || d.Path == "/" || strings.HasSuffix(d.Path, `:\`), d.Path == "~" || d.Path == "~/"
			say, look, v := "Open a folder, or choose one.", s.Of(kit.Small), kit.Default
			switch {
			case d.Path == "" && list.Err.Get() == "":
				say = "Reading " + host() + "'s folders…"
			case top:
				say = "Open a project's folder."
			case isHome:
				say, look, v = "This is the whole home folder: open the project's own. Only an agent with no isolation may have this one.", s.Of(s.FontSize(12), s.TextColor(kit.Amber)), kit.Outline
			case d.Git:
				say = "This folder is a git repository."
			}
			ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(8)).Children(func() {
				ui.Text(say).Style(look, kit.Grow)
				kit.Button(v, kit.XS, nil, "Choose this folder", func() { choose(d.Path) }).Disabled(top)
			})
		})
	})
}

// join is a folder's path in another, in the writing of that machine.
func join(dir, name string) string {
	sep := "/"
	if strings.Contains(dir, `\`) {
		sep = `\`
	}
	return strings.TrimSuffix(dir, sep) + sep + name
}
