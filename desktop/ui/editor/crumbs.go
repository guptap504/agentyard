package editor

import (
	"path"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
)

// crumbFolders is how many folders the line names: of a file deeper in, the
// nearest.
const crumbFolders = 4

// crumbs is the line under the tabs: where the file on screen is, each
// folder a way to it in the tree, and what the caret is in.
func (x *session) crumbs() {
	ui.DynamicOn(x.shown, func(d *doc) {
		if d == nil {
			return
		}
		sep := func() { ui.Icon(icon.ChevronRight).Style(kit.I12, s.NoShrink(true), s.Opacity(0.5)) }
		ui.Row().Style(kit.Row, kit.Wide, s.Height(24), s.NoShrink(true), s.Gap(2), s.Padding(0, 12), small, kit.Muted,
			s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
			var folders []string // each as its path
			for i := 1; i < len(d.path); i++ {
				if d.path[i] == '/' && d.path[i-1] != '/' {
					folders = append(folders, d.path[:i])
				}
			}
			if len(folders) > crumbFolders {
				folders = folders[len(folders)-crumbFolders:]
				ui.Text("…").Style(s.NoShrink(true))
				sep()
			}
			for _, p := range folders {
				b := ui.ButtonBase().Label("Show "+code.Short(p)+" in the files").Style(s.MinWidth(0), s.Shrink(1), s.MaxWidth(180), s.Hover(s.TextColor(s.Palette.Text))).
					OnClick(func() { x.reveal(p) }).Children(func() { ui.Text(code.Name(path.Base(p))).Style(kit.One) })
				kit.Tip(b, "Show "+code.Short(p)+" in the files", "")
				sep()
			}
			kit.FileIcon(d.path).Style(s.Margin(0, 2))
			ui.Text(code.Name(path.Base(d.path))).Style(kit.One, s.MinWidth(40), s.TextColor(s.Palette.Text))
			ui.DynamicOn(func() string {
				if d.clash.Get() != nil || d.preview.Get() {
					return ""
				}
				return d.scopeAt()
			}, func(in string) {
				if in == "" {
					return
				}
				ui.Row().Style(kit.Row, s.Gap(2), s.MinWidth(0), s.Shrink(4), s.Overflow(s.Clip)).Label("In " + in).Children(func() {
					for name := range strings.SplitSeq(in, scopeSep) {
						sep()
						ui.Text(name).Style(kit.One, s.NoShrink(true))
					}
				})
			})
		})
	})
}

// scopeSep is between the names of what a line is in.
const scopeSep = " › "

// scope is what a line of a file is in, kept while the caret stays on the
// line and the text as it is.
type scope struct {
	known   bool
	line    int
	version uint64
	in      string
}

// scopeAt is what the caret is in: "Reading › show". It follows the caret
// and the text.
func (d *doc) scopeAt() string {
	d.edits.Get()
	line, v := d.st.CursorPos().Line, d.st.Buffer.Version()
	if c := d.scope; !c.known || c.line != line || c.version != v {
		d.scope = scope{true, line, v, strings.Join(code.Scope(d.st.Buffer, line), scopeSep)}
	}
	return d.scope.in
}

// reveal shows a folder in the tree: the files' side, the folders around it
// unfolded, its row chosen and, once it's listed, in view.
func (x *session) reveal(p string) {
	if p = path.Clean(p); p == "." || p == "/" || p == ".." || strings.HasPrefix(p, "../") {
		return
	}
	x.side.Set(0)
	for i := 1; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			x.open.Add(p[:i])
		}
	}
	x.chosen.Set(p)
	x.want = p
	x.later(func() { x.wanted.Set(x.wanted.Peek() + 1) }) // the tree may only now be made
}

// gone says that a file or a folder isn't in the project as listed: the
// nearest folder around it that is listed doesn't have it.
func (x *session) gone(p string) bool {
	dirs := x.dirs.Peek()
	for q := p; q != "." && q != "" && q != "/"; q = path.Dir(q) {
		in := path.Dir(q)
		if in == "." {
			in = ""
		}
		if d, ok := dirs[in]; ok {
			return d.err != "" || !slices.ContainsFunc(d.list.Entries, func(e control.FileEntry) bool { return e.Name == path.Base(q) })
		}
	}
	return false
}

// rowOf is which row of the tree a file or a folder is, from 0: -1 while
// it has none.
func (x *session) rowOf(p string) int {
	if p == "" {
		return -1
	}
	n := 0
	var in func(dir string) bool
	in = func(dir string) bool {
		for _, e := range x.entries(dir) {
			if e.path == p {
				return true
			}
			n++
			if e.dir && strings.HasPrefix(p, e.path+"/") && x.open.PeekHas(e.path) {
				return in(e.path)
			}
			if e.dir && x.open.PeekHas(e.path) {
				n += x.rows(e.path)
			}
		}
		return false
	}
	if in("") {
		return n
	}
	return -1
}

// rows is how many rows an unfolded folder has under it.
func (x *session) rows(dir string) int {
	n := 0
	for _, e := range x.entries(dir) {
		n++
		if e.dir && x.open.PeekHas(e.path) {
			n += x.rows(e.path)
		}
	}
	return n
}
