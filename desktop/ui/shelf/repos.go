package shelf

import (
	"fmt"
	"path/filepath"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/pluginindex"
)

// Repos is the dialog with the repositories that what's available on a machine
// comes from: agentyard's own, and those the user added.
type Repos struct {
	Kind        string // as "connector"
	Description string
	Host        func() string // the machine, "" this computer; it's followed
	Example     string        // of a repository on GitHub
	All         func() []pluginindex.Repo
	Fixed       func() string // where all comes from whatever the user chose, "" usually
	Add, Drop   func(at string) error
	// Everywhere has all machines use the one at, nil if they can't be told.
	Everywhere func(at string) error
	Then       func() // once that's done

	a   *app.App
	on  *ui.Signal[bool]
	at  *ui.Signal[string] // what's typed
	set *app.Call
}

// New is r, ready to show.
func (r Repos) New(a *app.App) *Repos {
	r.a, r.on, r.at, r.set = a, ui.NewSignal(false), ui.NewSignal(""), a.NewCall()
	return &r
}

// Asks has the app show it alone.
func (r *Repos) Asks() app.Request { return app.Asked(r.on) }

func (r *Repos) change(do func(string) error, at string, then ...func()) {
	r.set.Run(func() error { return do(at) }, func() {
		r.at.Set("")
		r.Then()
		for _, fn := range then {
			fn()
		}
	})
}

func (r *Repos) folder() {
	app.Go(r.a, func() (string, error) {
		return r.a.Sys.PickFolder("A folder with "+r.Kind+"s, such as your clone of a repository", "")
	}, func(dir string, err error) {
		if err != nil {
			r.set.Err.Set(err.Error())
		} else if dir != "" {
			r.at.Set(dir)
		}
	})
}

// local says that a repository is a folder on its machine.
func local(at string) bool { return !web(at) && !pluginindex.IsSSH(at) }

func web(at string) bool { return strings.HasPrefix(at, "https://") }

// menu is what else can be done with one.
func (r *Repos) menu(x pluginindex.Repo) (out []kit.MenuItem) {
	if web(x.At) || local(x.At) && ui.Untrack(r.Host) == "" {
		out = append(out, kit.MenuItem{Text: "Open it", Run: func() { r.open(x.At) }})
	}
	if r.Everywhere != nil && !x.Off && !local(x.At) && r.a.Machines() > 1 {
		out = append(out, kit.MenuItem{Text: "Use on all machines", Run: func() {
			r.change(r.Everywhere, x.At, func() { r.a.Hint("All your machines use "+pluginindex.Called(x.At), "") })
		}})
	}
	return out
}

func (r *Repos) open(at string) {
	if local(at) {
		r.a.Act("Showing the folder", func() error { return r.a.Sys.Reveal(at) })
		return
	}
	r.a.OpenLink(at)
}

// Called is a repository's name where there's little room, "" for agentyard's
// own: its owner's and its own on GitHub, or the folder's.
func Called(at string) string {
	if at == "" {
		return ""
	}
	if filepath.IsAbs(at) {
		return filepath.Base(at)
	}
	name := pluginindex.Called(at)
	if pluginindex.IsSSH(at) {
		return name[strings.LastIndexAny(name, ":@")+1:]
	}
	if rest, ok := strings.CutPrefix(name, "github.com/"); ok {
		return rest
	}
	host, _, _ := strings.Cut(name, "/")
	return host
}

// From says which repositories there are, for a sentence.
func From(all []pluginindex.Repo, fixed string) string {
	if fixed != "" {
		return pluginindex.Called(fixed)
	}
	var on []string
	for _, r := range all {
		if !r.Off {
			on = append(on, pluginindex.Called(r.At))
		}
	}
	switch len(on) {
	case 0:
		return "no repository: choose one under Repositories"
	case 1:
		return on[0]
	case 2:
		return on[0] + " and " + on[1]
	}
	return fmt.Sprintf("%d repositories", len(on))
}

// Button opens it.
func (r *Repos) Button() {
	kit.Button(kit.Outline, kit.SM, icon.FolderGit2, "Repositories…", func() { r.on.Set(true) }).Tooltip("Where these come from. Add your own")
}

// Show makes the dialog.
func (r *Repos) Show() {
	add := func() {
		if at := strings.TrimSpace(r.at.Peek()); at != "" && !r.set.Busy.Peek() {
			r.change(r.Add, at)
		}
	}
	shown := kit.Bind(r.on.Get, func(on bool) {
		if r.on.Set(on); !on {
			r.at.Set("")
			r.set.Err.Set("")
		}
	})
	fixed := func() bool { return r.Fixed() != "" }
	kit.Dialog{Title: "Repositories", Icon: icon.FolderGit2, Width: 600, Description: r.Description,
		Body: func() {
			ui.Show(fixed, func() {
				ui.Text(func() string {
					return "agentyard was started with an environment variable that has them all come from " + pluginindex.Called(r.Fixed()) + ". Start it without that to choose here."
				}).Style(kit.Wide, kit.Small).Selectable()
			})
			ui.Show(func() bool { return !fixed() }, func() {
				ui.Column().Role(ui.RoleGroup).Label("Repositories").Style(kit.Wide, Box).Children(func() {
					type item struct {
						pluginindex.Repo
						first bool
					}
					ui.For(func() (out []item) {
						for i, x := range r.All() {
							out = append(out, item{x, i == 0})
						}
						return out
					}, func(x item) string { return x.At }, func(x item) { r.row(x.Repo, x.first) })
				})
				kit.Field{Label: "Add a repository", HintOf: func() string {
					where := "this computer"
					if h := r.Host(); h != "" {
						where = h + ", by its full path"
					}
					return "One on GitHub, the ssh address of a private one (git@…), the https:// address of its list (index.json), or a folder on " + where + "."
				}}.Show(func() {
					ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
						ui.Column().Style(kit.Grow, s.MinWidth(0)).Children(func() {
							kit.TextField(r.at, "Repository", r.Example).OnSubmit(add)
						})
						ui.Show(func() bool { return r.Host() == "" }, func() {
							kit.Button(kit.Outline, kit.MD, icon.FolderOpen, "Folder…", r.folder).Disabled(r.set.Busy.Get)
						})
						kit.BusyButton(kit.Default, kit.MD, nil, "Add", r.set.Busy, add).Disabled(func() bool { return r.set.Busy.Get() || strings.TrimSpace(r.at.Get()) == "" })
					})
				})
			})
		},
		Pinned: func() { kit.ErrorBox(r.set.Err.Get, 4) },
		Footer: func() { kit.Button(kit.Ghost, kit.MD, nil, "Close", func() { shown.Set(false) }) },
	}.Show(shown)
}

func (r *Repos) row(x pluginindex.Repo, first bool) {
	Row("The repository", pluginindex.Called(x.At), first, func() {
		switch {
		case x.Off:
			ui.Text("Turned off").Style(kit.Small)
		case x.Error != "":
			ui.Text(kit.Calm(x.Error)).Style(kit.Small, s.TextColor(kit.Amber), s.MaxLines(5)).Selectable()
		default:
			ui.Text(kit.Plural(x.Has, r.Kind)).Style(kit.Small)
		}
	}, func() {
		if x.Ours {
			kit.Badge(kit.Neutral, "agentyard's own")
		}
	}, func() {
		if len(r.menu(x)) > 0 {
			kit.IconButton(kit.SM, icon.MoreHorizontal, "More for "+pluginindex.Called(x.At), "", func() {}).Menu(kit.Menu(func() []kit.MenuItem { return r.menu(x) })).Disabled(r.set.Busy.Get)
		}
		switch {
		case x.Off:
			kit.Button(kit.Outline, kit.SM, nil, "Turn on", func() { r.change(r.Add, x.At) }).Label("Turn on " + pluginindex.Called(x.At)).Disabled(r.set.Busy.Get)
		case x.Ours:
			kit.Button(kit.Outline, kit.SM, nil, "Turn off", func() { r.change(r.Drop, x.At) }).Label("Turn off " + pluginindex.Called(x.At)).Disabled(r.set.Busy.Get)
		default:
			kit.Button(kit.Outline, kit.SM, nil, "Remove", func() { r.change(r.Drop, x.At) }).Label("Remove " + pluginindex.Called(x.At)).Disabled(r.set.Busy.Get)
		}
	})
}
