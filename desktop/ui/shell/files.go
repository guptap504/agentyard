package shell

import (
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/ui/switcher"
)

// files is a project's files to go through by name: the last one's, read
// again each time it's opened and shown as it was meanwhile.
type files struct {
	at    app.Place
	all   *switcher.Files // nil: not read yet
	more  bool
	err   string
	last  []string // opened from here, the latest first
	enter bool     // pressed before the list was there: the best match opens as it comes
}

// shownFiles is how many are listed: a longer list is searched further.
const shownFiles = 100

// goFile is ⌘P, "Find a file": a file of the project of the agent on screen,
// by its name.
func (sh *Shell) goFile() {
	a := sh.a
	turn := ui.NewSignal(0) // sh.files changed
	changed := func() { turn.Set(turn.Peek() + 1) }
	sh.files = &files{}
	search := "" // as it's typed
	read := func() {
		at := a.PeekPlace(app.MainOf(a.View.Peek().Agent))
		if sh.files.at != at {
			sh.files = &files{at: at}
		}
		x := sh.files
		x.err, x.enter = "", false
		changed()
		type got struct {
			all  *switcher.Files
			more bool
		}
		app.Go(a, func() (got, error) {
			l, err := a.Core.FileNames(at.Agent, at.Look)
			return got{switcher.NewFiles(l.Files), l.More}, err
		}, func(g got, err error) {
			if err != nil {
				x.err = err.Error()
			} else {
				x.all, x.more = g.all, g.more
			}
			changed()
			if name, line := switcher.Line(search); x.enter && x == sh.files && a.Files.Peek() && x.all != nil {
				if best := x.all.Find(name, 1); len(best) > 0 {
					a.Files.Set(false)
					sh.openFile(x, best[0], line)
				}
			}
			x.enter = false
		})
	}
	ui.Watch(a.Files.Get, func(open, _ bool) {
		if open {
			read()
		}
	})
	// The list is asked for twice as it changes: found once.
	var was struct {
		q    string
		turn int
		out  []kit.PickGroup
	}
	pick := kit.Pick{Label: "Find a file", PlaceholderOf: func() string {
		return "Find a file in " + a.Place(app.MainOf(a.View.Get().Agent)).Title() + " by its name…"
	}, Key: func(mods ui.Modifiers, key ui.Key) bool {
		if x := sh.files; mods == 0 && key == ui.KeyEnter && x.all == nil && x.err == "" && search != "" {
			x.enter = true
			return true
		}
		return sh.pickKey(mods, key)
	},
		Groups: func(q string) []kit.PickGroup {
			search = q
			if n := turn.Get(); was.turn != n || was.q != q || was.out == nil {
				was.q, was.turn, was.out = q, n, sh.fileGroups(q)
			}
			return was.out
		},
		EmptyOf: func() string {
			turn.Get()
			switch x := sh.files; {
			case x.err != "":
				return "The files couldn't be listed: " + x.err
			case x.all == nil:
				return "Listing the project's files…"
			case x.all.Len() == 0:
				return "There are no files in " + x.at.Title() + " yet."
			}
			return "No file matches."
		},
		Footer: func() {
			ui.Text("↵ open")
			ui.Text("name:12 opens it at line 12")
			ui.Spacer()
			ui.Text(func() string {
				turn.Get()
				switch x := sh.files; {
				case x.all == nil:
					return ""
				case x.more:
					return "only the first " + kit.Thousands(x.all.Len()) + " files"
				case x.all.Len() == 1:
					return "1 file"
				default:
					return kit.Thousands(x.all.Len()) + " files"
				}
			})
		}}
	pick.Dialog(a.Files)
}

func (sh *Shell) fileGroups(q string) []kit.PickGroup {
	x := sh.files
	if x.all == nil {
		return []kit.PickGroup{}
	}
	name, line := switcher.Line(q)
	item := func(id, p string) kit.PickItem {
		dir := path.Dir(p)
		if dir == "." {
			dir = ""
		}
		return kit.PickItem{ID: id + p, Title: code.Name(path.Base(p)), Detail: code.Name(dir), Dot: func() { kit.FileIcon(p) }, Run: func() { sh.openFile(x, p, line) }}
	}
	out := []kit.PickGroup{}
	if strings.TrimSpace(q) == "" && len(x.last) > 0 {
		g := kit.PickGroup{Title: "Opened from here"}
		for _, p := range x.last {
			g.Items = append(g.Items, item("last:", p))
		}
		out = append(out, g)
	}
	g := kit.PickGroup{Title: "Files"}
	for _, p := range x.all.Find(name, shownFiles) {
		g.Items = append(g.Items, item("file:", p))
	}
	if len(g.Items) > 0 {
		out = append(out, g)
	}
	return out
}

func (sh *Shell) openFile(x *files, p string, line int) {
	x.last = append([]string{p}, without(x.last, p)...)
	x.last = x.last[:min(len(x.last), 5)]
	sh.a.ShowPane(x.at.Agent, app.Editor)
	sh.a.OpenFile.Set(&app.OpenFile{Agent: x.at.Agent, In: x.at, Path: p, Line: line})
}

func without(xs []string, not string) (out []string) {
	for _, x := range xs {
		if x != not {
			out = append(out, x)
		}
	}
	return out
}
