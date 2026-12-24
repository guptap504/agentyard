package agent

import (
	"regexp"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/config"
)

// folder is a folder of an agent's machine shared into its sandbox, as it's
// edited: the folder there, the path it appears at inside, and whether the
// agent may change it (read-only by default).
type folder struct {
	path, at *ui.Signal[string]
	writable *ui.Signal[bool]
}

func newFolder(m core.Mount) *folder {
	return &folder{ui.NewSignal(m.Path), ui.NewSignal(m.At), ui.NewSignal(m.Writable)}
}

type folders struct{ rows *ui.Signal[[]*folder] }

func newFolders(all []core.Mount) folders {
	f := folders{slice[*folder](nil)}
	for _, m := range all {
		f.add(m)
	}
	return f
}

func (f folders) add(m core.Mount) {
	f.rows.Set(append(f.rows.Peek()[:len(f.rows.Peek()):len(f.rows.Peek())], newFolder(m)))
}

// get are the folders now; a row nothing was typed in isn't one.
func (f folders) get() []core.Mount {
	var out []core.Mount
	for _, r := range f.rows.Get() {
		m := core.Mount{Path: strings.TrimSpace(r.path.Get()), At: strings.TrimSpace(r.at.Get()), Writable: r.writable.Get()}
		if m.Path != "" || m.At != "" {
			out = append(out, m)
		}
	}
	return out
}

func (f folders) problem(r *folder) string {
	at := strings.TrimSpace(r.at.Get())
	if at == "" {
		return ""
	}
	if why := config.MountAtProblem(at); why != "" {
		return "At " + at + ": " + why + "."
	}
	for _, x := range f.rows.Get() {
		if x != r && strings.TrimSpace(x.at.Get()) == at {
			return "At " + at + ": another folder is mounted here."
		}
	}
	return ""
}

// wrong is the first problem of any row.
func (f folders) wrong() string {
	for _, r := range f.rows.Get() {
		if why := f.problem(r); why != "" {
			return why
		}
	}
	return ""
}

// secrets are folders that hold logins and keys: sharing one hands them to
// the agent.
var secrets = regexp.MustCompile(`(^|[\\/])(\.ssh|\.aws|\.gnupg|\.kube|\.docker|\.azure|\.netrc|\.config[\\/](gh|gcloud)|Library[\\/]Keychains)([\\/]|$)`)

func inSandbox(path string) string {
	p := strings.TrimRight(path, `/\`)
	name := strings.TrimPrefix(p[strings.LastIndexAny(p, `/\`)+1:], ".")
	if name == "" {
		name = "data"
	}
	return "/mnt/" + name
}

func (f folders) edit(m *setup) {
	local := m.host == ""
	choose := func(r *folder) {
		m.a.Act("Choosing a folder", func() error {
			p, err := m.a.Sys.PickFolder("Share a folder with the agent", "")
			if err != nil || p == "" {
				return err
			}
			m.a.Post(func() {
				if r == nil {
					f.add(core.Mount{Path: p, At: inSandbox(p)})
					return
				}
				r.path.Set(p)
				if r.at.Peek() == "" {
					r.at.Set(inSandbox(p))
				}
			})
			return nil
		})
	}
	ui.Show(func() bool { return len(f.rows.Get()) == 0 }, func() {
		emptyBox(icon.FolderPlus, "None yet: it sees only its own project, and the projects it reads.")
	})
	ui.For(f.rows, func(r *folder) *folder { return r }, func(r *folder) {
		hint := "~/data"
		if !local {
			hint = "a folder on " + m.host
		}
		ui.Column().Role(ui.RoleGroup).Label("A folder").Style(kit.Wide, s.Gap(6), s.Padding(8), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border)).Children(func() {
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(6)).Children(func() {
				kit.TextField(r.path, "Folder on this machine", hint).Style(kit.Mono, s.FontSize(12), kit.Grow)
				if local {
					kit.IconButton(kit.SM, icon.FolderOpen, "Choose the folder", "", func() { choose(r) })
				}
				kit.IconButton(kit.SM, icon.Trash2, "Remove the folder", "", func() {
					var left []*folder
					for _, x := range f.rows.Peek() {
						if x != r {
							left = append(left, x)
						}
					}
					f.rows.Set(left)
				})
			})
			ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
				ui.Icon(icon.ArrowRight).Style(kit.I14, kit.Muted)
				at := kit.TextField(r.at, "Where it appears in the sandbox", "/data")
				at.Style(kit.Mono, s.FontSize(12), kit.Grow)
				at.Invalid(func() bool { return f.problem(r) != "" })
				kit.Checkbox(r.writable, "Writable", "").Tooltip("Let the agent change files in it")
			})
			ui.Show(func() bool { return f.problem(r) != "" }, func() {
				ui.Text(func() string { return f.problem(r) }).Role(ui.RoleAlert).Style(s.FontSize(12), s.TextColor(s.Palette.Danger))
			})
		})
	})
	ui.Row().Style(kit.Row, s.Gap(8)).Children(func() {
		if local {
			kit.Button(kit.Outline, kit.SM, icon.FolderOpen, "Choose a folder…", func() { choose(nil) })
			kit.Button(kit.Ghost, kit.SM, icon.Plus, "Type a path", func() { f.add(core.Mount{}) })
		} else {
			kit.Button(kit.Outline, kit.SM, icon.Plus, "Add a folder", func() { f.add(core.Mount{}) })
		}
	})
	ui.DynamicOn(func() string {
		var out []string
		for _, x := range f.get() {
			if secrets.MatchString(x.Path) {
				out = append(out, x.Path)
			}
		}
		return strings.Join(out, ", ")
	}, func(which string) {
		if which == "" {
			return
		}
		has := " holds credentials"
		if strings.Contains(which, ", ") {
			has = " hold credentials"
		}
		kit.Note(kit.Bad, icon.KeyRound, which+has, "The agent can read every key and token in it, and send them anywhere its network allows. agentyard keeps its own logins out of sandboxes; this hands yours in.")
	})
	ui.Show(func() bool {
		for _, x := range f.get() {
			if x.Writable {
				return true
			}
		}
		return false
	}, func() {
		kit.Note(kit.Warn, icon.PenLine, "Writable folders are your own files", "The agent can change or delete what's in them. They're outside its project, so git and its checkpoints don't cover them.")
	})
}

// emptyBox stands for a list with nothing in it.
func emptyBox(ic *ui.SVG, text string) {
	ui.Column().Style(kit.Wide, s.Align(s.Center), s.Gap(4), s.Padding(16), s.Radius(10), s.BorderWidth(1), s.BorderStyle(s.Dashed), s.BorderColor(s.Palette.Border)).Children(func() {
		ui.Icon(ic).Style(kit.Square(20), kit.Muted)
		ui.Text(text).Style(kit.Small, s.TextAlign(s.Center))
	})
}
