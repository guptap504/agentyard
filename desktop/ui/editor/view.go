package editor

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

const sideWidth = 256

var small = s.FontSize(12)

// onScreen says whether the tab is, in the window. It follows it.
func (x *session) onScreen() bool {
	return x.a.View.Get() == (app.View{Kind: app.Agent, Agent: x.agent}) && x.a.Tabs(x.agent).Pane == app.Editor
}

func (x *session) view() {
	// The project is watched while the tab shows: the open files, the
	// folders and git.
	ui.Watch(x.onScreen, func(on, _ bool) {
		if on {
			ui.OnCleanup(x.a.Core.WatchProject(x.agent, x.at.Look, func() {
				x.a.Post(func() {
					if ui.Untrack(x.onScreen) { // it may have gone since
						x.changed()
					}
				})
			}))
		}
	})
	// Nothing in the project changes as the daemon comes back, but what
	// couldn't be read without it now can.
	ui.Watch(func() bool { sn := x.a.Snap.Get(); return sn.Daemon != nil && sn.Error == "" }, func(up, was bool) {
		if up && !was && ui.Untrack(x.onScreen) {
			x.changed()
		}
	})
	ui.Watch(x.a.OpenFile.Get, func(f, _ *app.OpenFile) {
		if f != nil && f.Agent == x.agent {
			in := f.In
			if in.Look == "" {
				in = app.Place{Agent: x.agent}
			}
			if in != x.at {
				x.a.Post(func() { x.a.LookAt(in) }) // whose view opens it
				return
			}
			x.a.OpenFile.Set(nil)
			x.openAt(f.Path, f.Line, f.Col, f.Len)
		}
	})
	// Whether git may write follows the agent's turns, which change no file.
	ui.Watch(func() string {
		if c := x.a.Agent(x.agent); c != nil && x.onScreen() {
			return fmt.Sprint(c.State, c.Running)
		}
		return ""
	}, func(st, was string) {
		if st != "" && was != "" {
			x.e.git.Refresh(x.at)
		}
	})
	n := 0
	ui.Watch(func() int { x.e.git.Status(x.at); x.current(); n++; return n }, func(_, _ int) {
		if d := ui.Untrack(x.current); d != nil {
			d.look()
		}
	})
	ui.Watch(x.a.Dark.Get, func(dark, _ bool) {
		th := code.Theme(dark)
		for _, d := range x.docs.Peek() {
			if d.st.Theme != th {
				d.st.Theme = th
				d.st.Refresh()
			}
			if c := d.clash.Peek(); c != nil && c.merge.Theme != th {
				c.merge.Theme = th
				c.merge.Refresh()
			}
		}
	})
	ui.Watch(x.a.TermSize.Get, func(n, _ float32) { // the text's size, which code's follows
		for _, d := range x.docs.Peek() {
			d.st.Font = code.FontAt(n)
			d.st.Refresh()
			if c := d.clash.Peek(); c != nil {
				c.merge.Font = d.st.Font
				c.merge.Refresh()
			}
		}
	})
	ui.Watch(x.e.width.Get, func(w, was float32) {
		if was != 0 && w != was {
			core.SetPref(x.a.Core, "editor-side", w)
		}
	})
	ui.Column().Style(kit.Fill).Children(func() {
		if x.looking() {
			x.lookStrip()
		}
		ui.Split(x.e.width, x.mainView, x.sideView).Second().Collapsed(x.e.hidden).Reset(sideWidth).Handle(8).
			Limits(ui.SplitLimits{FirstMin: 320, SecondMin: 180, SecondMax: 560}).Style(kit.Grow, kit.Wide, s.MinHeight(0))
	})
}

// showSide brings the panel back, at its files (0) or the git changes (1).
func (x *session) showSide(i int) {
	x.side.Set(i)
	x.e.hide(false)
}

func (x *session) sideView() {
	// What each tab gives up where the side is too narrow for both: all of
	// it is the folder's name's until none is left, so "Changes" is whole
	// while any of the name shows (a share so small is no change at all).
	give := [2]float32{1e9, 1}
	tab := func(i int, ic *ui.SVG, label, tip string, more func()) {
		// A tab is never narrower than its icon and count: only its name is
		// cut, and the buttons after the tabs keep their room.
		b := ui.ButtonBase().Style(kit.Row, s.Height(24), s.Shrink(give[i]), s.Gap(6), s.Padding(0, 6), s.Radius(4), s.Dynamic(func() s.Attr {
			if x.side.Get() == i {
				return s.Of(s.Background(kit.Accent), s.FontWeight(s.Medium))
			}
			return s.Of(kit.Muted, s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)))
		})).Label(label).OnClick(func() {
			x.side.Set(i)
			if i == 1 {
				x.e.git.Refresh(x.at)
			}
		}).Children(func() {
			ui.Icon(ic).Style(kit.I14)
			ui.Text(label).Style(kit.One)
			more()
		})
		kit.Tip(b, tip, "")
	}
	folder, full := x.agent, x.agent
	if c := x.a.PeekAgent(x.agent); c != nil && c.Path != nil {
		full = code.Name(*c.Path)
		if at := strings.LastIndexAny(strings.TrimRight(full, `/\`), `/\`); true {
			folder = strings.TrimRight(full, `/\`)[at+1:]
		}
	}
	changes := "The folder's git changes"
	if x.looking() {
		changes = "What changed in it"
		folder, full = code.Name(strings.TrimPrefix(x.at.Name, aWorktree)), "The files of "+code.Name(x.at.Name)
	}
	ui.Column().Style(kit.Fill, small).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Height(32), s.NoShrink(true), s.Gap(2), s.Padding(0, 4), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
			tab(0, icon.Files, folder, full, func() {})
			tab(1, icon.GitBranch, "Changes", changes, func() {
				ui.DynamicOn(func() int { return x.e.git.Count(x.at) }, func(n int) {
					if n > 0 {
						kit.Count(fmt.Sprint(n), false)
					}
				})
			})
			ui.Spacer()
			ui.Show(func() bool { return x.side.Get() == 0 }, func() {
				kit.IconButton(kit.XS, icon.Search, "Find a file by its name", x.a.Keys.Label(keys.GoFile), func() { x.a.Do(keys.GoFile) })
				kit.IconButton(kit.XS, icon.RefreshCw, "List the folders again", "", x.relist)
			})
		})
		ui.TabPanels(x.side, x.tree, func() { x.e.git.Panel(x.at, x.openFile) }).Style(kit.Grow, kit.Wide, s.MinHeight(0))
	})
}

// ---- the tree

// entry is a row of the tree: a file, a folder, or a note about one.
type entry struct {
	path, name         string
	dir, link, outside bool
	note               string
	busy, bad          bool
}

func (x *session) entries(p string) []entry {
	d, ok := x.dirs.Get()[p]
	switch {
	case !ok:
		return []entry{{path: p + "/\x00listing", note: "listing…", busy: true}}
	case d.err != "":
		return []entry{{path: p + "/\x00error", note: d.err, bad: true}}
	case len(d.list.Entries) == 0:
		return []entry{{path: p + "/\x00empty", note: "This folder is empty."}}
	}
	out := make([]entry, 0, len(d.list.Entries)+1)
	seen := map[string]bool{}
	for _, e := range d.list.Entries {
		if seen[e.Name] { // two that aren't UTF-8 and look the same: opening the one says so
			continue
		}
		seen[e.Name] = true
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.Contains(e.Name, "/") {
			continue // no file's name, and as a folder inside itself the tree wouldn't end
		}
		out = append(out, entry{path: path.Join(p, e.Name), name: code.Name(e.Name), dir: e.Dir, link: e.Link, outside: e.Outside})
	}
	slices.SortStableFunc(out, func(a, b entry) int { // the folders first
		switch {
		case a.dir == b.dir:
			return 0
		case a.dir:
			return -1
		}
		return 1
	})
	if d.list.Truncated {
		out = append(out, entry{path: p + "/\x00more", note: "… and more, not listed"})
	}
	return out
}

func (x *session) tree() {
	ui.Watch(func() int { return x.open.Len() }, func(_, _ int) { // unfolded by the pointer or the keys
		for _, p := range x.open.PeekKeys() {
			if _, ok := x.dirs.Peek()[p]; !ok {
				x.list(p)
			}
		}
	})
	do := func(e entry, toggle func()) {
		switch {
		case e.note != "":
		case e.outside:
			x.e.git.CloseDiff(x.at)
			name := code.Short(e.path)
			if !e.link {
				x.refuse(e.path, name+" is a git repo of its own (a submodule), so its files aren't in this branch.")
				return
			}
			x.refuse(e.path, name+" is a symlink that leads out of the project's folder (or nowhere), so the editor doesn't open it.")
		case e.dir:
			toggle()
		default:
			x.openFile(e.path)
		}
	}
	t := ui.TreeBase(func() []entry { return x.entries("") }, func(e entry) string { return e.path }, func(e entry) []entry {
		if !e.dir {
			return nil
		}
		if !x.open.Has(e.path) {
			return []entry{{path: e.path + "/\x00", note: "…"}}
		}
		return x.entries(e.path)
	}, func(e entry, r ui.TreeRow) {
		pad := 20 + float32(r.Depth())*12
		if e.dir || e.note != "" && r.Depth() == 0 {
			pad -= 16
		}
		row := s.Of(kit.Row, kit.Wide, s.Height(24), s.Gap(6), s.Padding(0, 8, 0, pad))
		if e.note != "" {
			ui.Row().Style(row, kit.Muted, s.When(e.bad, s.TextColor(kit.Red))).Children(func() {
				if e.busy {
					kit.Spinner(12)
				}
				t := ui.Text(e.note).Style(kit.One)
				if e.bad {
					kit.Tip(t, e.note, "")
				}
			})
			return
		}
		tip := code.Short(e.path)
		el := ui.Row().Style(row, s.Hover(s.Background(kit.AccentHalf)), s.Dynamic(func() s.Attr {
			if d := x.current(); d != nil && d.path == e.path {
				return s.Background(kit.Accent)
			}
			return s.Attr{}
		})).Label(e.name)
		switch {
		case e.outside:
			el.Style(s.TextColor(kit.Muted70), s.Italic(true))
			if e.link {
				tip += ": a symlink that leads out of the project's folder, or nowhere"
			} else {
				tip += ": a git repo of its own (a submodule)"
			}
		case strings.HasPrefix(e.name, "."):
			el.Style(kit.Muted)
		}
		kit.Tip(el, tip, "")
		el.OnClick(func() {
			x.chosen.Set(e.path)
			do(e, r.Toggle)
		}).ContextMenu(kit.Menu(func() []kit.MenuItem {
			open := "Open"
			if e.dir {
				open = map[bool]string{true: "Fold", false: "Unfold"}[x.open.PeekHas(e.path)]
			}
			return []kit.MenuItem{
				{Text: open, Disabled: e.outside, Run: func() { do(e, r.Toggle) }},
				{},
				{Text: "Copy the path", Run: func() { x.copy(e.path) }},
				{Text: "Copy the name", Run: func() { x.copy(path.Base(e.path)) }},
			}
		})).Children(func() {
			if e.dir {
				ui.DynamicOn(r.Expanded, func(open bool) {
					arrow, folder := icon.ChevronRight, icon.Folder
					if open {
						arrow, folder = icon.ChevronDown, icon.FolderOpen
					}
					ui.Icon(arrow).Style(kit.I12)
					ui.Icon(folder).Style(kit.I14, s.TextColor(kit.Sky), s.Opacity(0.8))
				})
			} else if e.outside {
				ui.Icon(icon.File).Style(kit.I14, s.Opacity(0.7))
			} else {
				kit.FileIcon(e.path) // by its name alone
			}
			ui.Text(e.name).Style(kit.One)
			if e.link {
				ui.Icon(icon.Link).Style(kit.I12, s.Opacity(0.6))
			}
			ui.Spacer()
			ui.Show(func() bool {
				for _, d := range x.docs.Get() {
					if d.path == e.path {
						return d.dirty.Get()
					}
				}
				return false
			}, func() { kit.Dot(6, kit.Amber).Label("unsaved") })
		})
	}).Expanded(x.open).Select(x.chosen).RowHeight(24).RowLabel(func(e entry) string { return e.name + e.note }).
		OnActivate(func(e entry) { do(e, func() { x.open.Toggle(e.path) }) }).Label("Files").Style(kit.Fill, s.Overflow(s.Scroll), s.Padding(4, 0))
	x.treeFocus = func() {
		if t.Valid() {
			t.Focus()
		}
	}
	// A folder asked for (reveal) comes into view once it's listed.
	turn := 0
	ui.Watch(func() int { x.dirs.Get(); x.open.Len(); x.wanted.Get(); turn++; return turn }, func(_, _ int) {
		p := x.want
		if p == "" {
			return
		}
		if i := ui.Untrack(func() int { return x.rowOf(p) }); i >= 0 && t.Valid() {
			x.want = ""
			t.ScrollTo(i, s.Center)
		} else if x.gone(p) {
			x.want = "" // it isn't there: the tree isn't moved for it later
		}
	})
	ui.OnCleanup(func() { x.treeFocus = nil })
}

func (x *session) copy(text string) {
	if c := x.a.Window(); c != nil {
		c.WriteClipboard(text)
	}
}

// ---- the files

// area is what's under the tabs.
type area struct {
	diff    string
	d       *doc
	clash   *editor.DiffState
	preview bool
	refused refusal
	opening string
}

func (x *session) mainView() {
	ui.Column().Style(kit.Fill).Children(func() {
		ui.Row().Style(s.Align(s.Stretch), kit.Wide, s.Height(32), s.NoShrink(true), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
			x.tabs()
			ui.DynamicOn(func() [2]bool {
				d := x.shown()
				if d == nil || !d.markdown() || d.clash.Get() != nil {
					return [2]bool{}
				}
				return [2]bool{true, d.preview.Get()}
			}, func(md [2]bool) {
				if !md[0] {
					return
				}
				ui.Row().Style(kit.Row, s.Padding(0, 4), s.NoShrink(true)).Children(func() {
					if md[1] {
						kit.Button(kit.Ghost, kit.XS, icon.PenLine, "Edit", x.togglePreview)
					} else {
						kit.Button(kit.Ghost, kit.XS, icon.FileText, "Preview", x.togglePreview)
					}
				})
			})
			x.menu()
			x.panelButton()
		})
		x.crumbs()
		ui.Column().Style(kit.Grow, kit.Wide, s.MinHeight(0)).Children(func() {
			ui.DynamicOn(func() area {
				if p := x.e.git.Diff(x.at); p != "" {
					return area{diff: p}
				}
				d := x.current()
				if d == nil {
					return area{refused: x.refused.Get(), opening: x.opening.Get()}
				}
				v := area{d: d, preview: d.preview.Get()}
				if c := d.clash.Get(); c != nil {
					v.clash = c.merge
				}
				return v
			}, func(v area) {
				switch {
				case v.diff != "":
					x.e.git.View(x.at, x.openFile)
				case v.clash != nil:
					x.merge(v.d, v.clash)
				case v.d != nil:
					x.file(v.d, v.preview)
				default:
					x.empty(v)
				}
			})
		})
		x.status()
	})
}

func (x *session) file(d *doc, preview bool) {
	ui.DynamicOn(func() [2]string {
		return [2]string{d.problem.Get(), map[bool]string{true: "gone"}[d.gone.Get()]}
	}, func(v [2]string) {
		switch {
		case v[0] != "":
			now := "On disk, "
			if x.looking() {
				now = "Now, "
			}
			kit.Strip(kit.Bad, func() { ui.Text(now + v[0] + ". What's here is how it was.").Style(kit.Grow) })
		case v[1] != "":
			kit.Strip(kit.Info, func() {
				if x.looking() {
					ui.Text(code.Short(d.path) + " isn't there any more. What's here is how it was.").Style(kit.Grow)
					return
				}
				ui.Text(code.Short(d.path) + " was deleted on disk. Saving writes it again.").Style(kit.Grow)
			})
		}
	})
	if preview {
		x.preview(d)
		return
	}
	// How wide the text's part is, as it's laid out: a narrow one has no
	// room to give a minimap.
	ui.Box().Style(kit.Wide, s.Height(0), s.NoShrink(true)).Role(ui.RoleNone).Placer(ruler{x.roomy})
	ui.Row().Style(s.Align(s.Stretch), kit.Grow, kit.Wide, s.MinHeight(0)).Children(func() {
		el := editor.View(d.st).Style(kit.Grow, s.Height(s.Fill), s.MinHeight(0))
		d.el = el
		ui.OnCleanup(func() {
			if d.el == el {
				d.el = ui.Element{} // it would keep the window, once closed
			}
		})
		if x.take {
			x.take = false
			el.Focus()
		}
		// Made only while it shows: off, it costs nothing.
		ui.Show(func() bool { return x.e.minimap.Get() && x.roomy.Get() }, func() {
			editor.Minimap(d.st).Style(s.Width(minimapWidth), s.Height(s.Fill), s.NoShrink(true))
		})
	})
}

const (
	minimapWidth = 86  // MyGo's own
	minimapLeast = 560 // a text's part narrower than this has no minimap
)

// ruler says whether an element is wide enough for a minimap beside the text.
type ruler struct{ roomy *ui.Signal[bool] }

func (ruler) ContentSize() (float32, float32) { return 0, 0 }
func (r ruler) Place(w, _ float32)            { r.roomy.Set(w >= minimapLeast) }

// maxPreview is the longest text shown as a page.
const maxPreview = 1 << 20

func (x *session) preview(d *doc) {
	text := func() string { d.edits.Get(); return d.st.Buffer.String() }
	ui.DynamicOn(func() bool { return len(text()) > maxPreview }, func(long bool) {
		if long {
			ui.Text("It's too long to preview (over 1 MB).").Style(s.Padding(24), kit.Muted, s.FontSize(14))
			return
		}
		// Without LoadImage no picture is fetched: a page an agent wrote
		// can't tell anyone that it was read.
		kit.Scroll(func() {
			ui.Row().Style(kit.Wide, s.Justify(s.Center), s.Padding(24)).Children(func() {
				var page *markdown.ViewElement
				page = markdown.View(func() string { return code.Text(text()) }, x.a.Markdown(&markdown.Options{LinkColor: func(string) (s.Color, bool) { return kit.Sky, true }, OnLink: func(url string) bool {
					frag, ok := strings.CutPrefix(url, "#")
					if ok {
						page.ScrollToAnchor(frag)
					}
					return ok
				}}, core.Link{Agent: x.agent, Dir: path.Join("/workspace", path.Dir(d.path)), Look: x.at.Look}))
				page.Style(kit.Grow, s.MaxWidth(760), s.FontSize(14))
			})
		}).Label("Preview of " + code.Name(d.path))
	})
}

// takeTheirs is the merge view's button on each change.
func takeTheirs(bar ui.Element, h *editor.DiffHunkActions) {
	bar.Children(func() {
		kit.Button(kit.Outline, kit.XS, icon.ArrowRight, "Take theirs", h.Revert).Style(s.Background(s.Palette.Background))
	})
}

// mergeLeast is the least height to merge in.
const mergeLeast = 300

// merge fills the room there is, and scrolls where a low window leaves it
// too little to merge in. What scrolls has no height of its own to fill,
// only one to be no lower than: the room's, and the least.
func (x *session) merge(d *doc, m *editor.DiffState) {
	kit.Scroll(func() {
		ui.Column().Style(kit.Wide, s.MinHeight(s.Fill), s.NoShrink(true)).Children(func() {
			ui.Column().Style(kit.Wide, kit.Grow, s.MinHeight(mergeLeast)).Children(func() { x.mergeView(d, m) })
		})
	})
}

func (x *session) mergeView(d *doc, m *editor.DiffState) {
	kit.Strip(kit.Warn, func() {
		ui.Column().Style(kit.Grow, s.Basis(320)).Children(func() {
			ui.Text(code.Short(d.path) + " changed on disk while you were editing it.").Style(s.FontWeight(s.Medium))
			ui.Text("Theirs (on disk) is on the left, yours on the right: take their changes, edit yours, then save.")
			ui.Show(func() bool { return d.hidden.Get() > 0 }, func() {
				ui.Text("Yours has characters that don't show by themselves (control or text direction ones).")
			})
			if t := m.Old.String(); code.Text(t) != t {
				ui.Text("Theirs has characters that don't show by themselves (control or text direction ones).").Style(s.FontWeight(s.Medium))
			}
		})
		ui.Row().Style(kit.Row, s.Gap(12), s.NoShrink(true)).Children(func() {
			kit.Button(kit.Outline, kit.XS, nil, "Keep theirs", d.keepTheirs).Disabled(d.saving)
			kit.Button(kit.Outline, kit.XS, nil, "Keep yours", d.keepMine).Disabled(d.saving)
			kit.Button(kit.Default, kit.XS, nil, "Save the merge", d.save).Disabled(d.saving)
		})
	}).Style(s.Wrap(true)) // the buttons below the text in a narrow window
	ui.Row().Style(kit.Wide, s.NoShrink(true), s.FontSize(11), kit.Muted).Children(func() {
		side := s.Of(kit.One, s.Grow(1), s.Basis(0), s.Padding(4, 12))
		ui.Text("theirs: on disk now").Style(side, s.BorderWidth(0, 1, 0, 0), s.BorderColor(kit.Hairline))
		ui.Text("yours: what you'll save").Style(side)
	})
	// The app's keys, which the editor's own come after.
	ui.Column().Style(kit.Grow, kit.Wide, s.MinHeight(0)).Children(func() {
		editor.DiffView(m).Style(kit.Fill)
	}).OnKey(func(e ui.KeyEvent) bool {
		if e.Mods == ui.Cmd && e.Key == ui.KeyS {
			d.save()
			return true
		}
		return false
	})
}

func (x *session) empty(v area) {
	kit.Scroll(func() { x.nothing(v) })
}

func (x *session) nothing(v area) {
	ui.Column().Style(kit.Wide, s.MinHeight(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Padding(40), s.Gap(8), kit.Muted, s.FontSize(14), s.TextAlign(s.Center)).Children(func() {
		if v.refused.path != "" {
			kit.Note(kit.Warn, icon.TriangleExclamationPoint, "Not opened", v.refused.why).Style(s.MaxWidth(448), s.TextAlign(s.Start))
			return
		}
		if v.opening != "" {
			ui.Row().Style(kit.Row, s.Gap(6), small).Children(func() {
				kit.Spinner(12)
				ui.Text("reading " + code.Short(v.opening) + "…")
			})
			return
		}
		ui.Show(x.e.hidden, func() {
			kit.Button(kit.Outline, kit.SM, icon.Files, "Show the project's files", func() { x.showSide(0) })
		}, func() {
			ui.Text("Open a file from the folder on the right.")
		})
		if x.looking() {
			return
		}
		ui.Text("A file the agent changes reloads if you haven't changed it too.").Style(small)
		ui.Column().Style(s.Margin(12, 0), s.Gap(6)).Children(func() {
			for _, k := range [][2]string{{x.a.Keys.Mod("S"), "Save"}, {x.e.key(editor.FindReplace), "Find and replace"}, {x.e.key(editor.GoToLine), "Go to line"}, {x.e.key(editor.ToggleComment), "Comment the line"}} {
				if k[0] == "" {
					continue
				}
				ui.Row().Style(kit.Row, s.Gap(16), small, s.Width(260)).Children(func() {
					ui.Row().Style(s.Width(100), s.Justify(s.End)).Children(func() { kit.Kbd(k[0]) })
					ui.Text(k[1])
				})
			}
		})
		ui.Row().Style(kit.Row, s.Gap(4), small).Children(func() {
			ui.Text("Every command and its key is in the")
			ui.Icon(icon.MoreHorizontal).Style(kit.I14)
			ui.Text("menu above.")
		})
	})
}

func (x *session) tabs() {
	tabs := ui.TabsBase(x.active)
	tabs.Reorder(func(from, to int) { x.docs.Set(ui.MoveItems(x.docs.Peek(), []int{from}, to)) })
	at := func(i int, fn func(*doc)) {
		if ds := x.docs.Peek(); i >= 0 && i < len(ds) {
			fn(ds[i])
		}
	}
	tabs.OnClose(func(i int) { at(i, x.close) })
	tabs.List.Label("Open files").Style(s.Direction(s.Horizontal), s.Align(s.Stretch), kit.Grow, small, s.Overflow(s.ScrollX)).
		ScrollbarStyle(ui.ScrollbarStyle{TrackWidth: 3, ThumbWidth: 3}).Children(func() {
		ui.For(x.docs, func(d *doc) *doc { return d }, func(d *doc) {
			tab := tabs.Tab().Group().Label(code.Name(d.path))
			tab.Style(kit.Row, s.NoShrink(true), s.MaxWidth(280), s.Gap(4), s.Padding(0, 4, 0, 12), s.BorderWidth(0, 1, 0, 0), s.BorderColor(kit.Hairline),
				kit.Muted, s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text)), s.Dynamic(func() s.Attr {
					if x.shown() == d {
						return s.Of(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text))
					}
					return s.Attr{}
				})).OnClick(func() {
				x.e.git.CloseDiff(x.at)
				x.opening.Set("")
				x.show(d)
			}).OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerRelease && ev.Button == 2 {
					x.close(d)
				}
			}).ContextMenu(kit.Menu(func() []kit.MenuItem {
				return []kit.MenuItem{{Text: "Save", Disabled: x.looking() || !d.dirty.Peek() && !d.gone.Peek(), Run: d.save}, {Text: "Close", Run: func() { x.close(d) }}, {},
					{Text: "Copy the path", Run: func() { x.copy(d.path) }}}
			}))
			kit.Tip(tab, code.Short(d.path), "")
			tab.Children(func() {
				kit.FileIcon(d.path).Style(s.Margin(0, 2, 0, 0))
				ui.Text(code.Name(path.Base(d.path))).Style(kit.One, s.NoShrink(true), s.MaxWidth(200))
				// Its folder too, while another open file has its name.
				ui.DynamicOn(func() string { return x.tabFolder(d) }, func(in string) {
					if in != "" {
						ui.Text(in).Style(kit.One, s.MinWidth(0), s.FontSize(11), s.Opacity(0.7))
					}
				})
				ui.Show(func() bool { return d.clash.Get() != nil }, func() { ui.Icon(icon.TriangleExclamationPoint).Style(kit.I12, s.TextColor(kit.Amber)) })
				ui.ZStack().Style(s.Size(16, 16), s.NoShrink(true)).Children(func() {
					ui.Show(d.dirty, func() {
						ui.Row().Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.GroupHover(s.Opacity(0))).Children(func() { kit.Dot(8, kit.Amber).Label("unsaved") })
					})
					tabs.CloseButton().Label("Close "+code.Name(d.path)).Style(kit.Row, s.Justify(s.Center), s.Size(16, 16), s.Radius(4), s.Dynamic(func() s.Attr {
						if d.dirty.Get() || x.current() != d {
							return s.Opacity(0)
						}
						return s.Opacity(1)
					}), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(kit.Faint))).Children(func() { ui.Icon(icon.X).Style(kit.I12) })
				})
			})
			ui.Watch(func() bool { return x.current() == d }, func(on, _ bool) {
				if on {
					x.later(func() {
						if tab.Valid() {
							tab.ScrollIntoView(ui.ScrollIntoViewOptions{})
						}
					})
				}
			})
		})
	})
}

// tabFolder is the folder of a file to tell it by, when another open one has
// its name: "" when none has.
func (x *session) tabFolder(d *doc) string {
	n := path.Base(d.path)
	for _, o := range x.docs.Get() {
		if o != d && path.Base(o.path) == n {
			if in := path.Dir(d.path); in != "." {
				return code.Name(in)
			}
			return "./"
		}
	}
	return ""
}

func (x *session) menu() {
	b := ui.ButtonBase().Style(kit.Row, s.Justify(s.Center), s.Width(32), s.NoShrink(true), s.BorderWidth(0, 0, 0, 1), s.BorderColor(kit.Hairline), kit.Muted,
		s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text))).Label("Editor commands").
		Children(func() { ui.Icon(icon.MoreHorizontal).Style(kit.I16) })
	b.Menu(kit.Menu(func() []kit.MenuItem {
		d := x.peekShown()
		off := d == nil
		mods, key := x.a.Keys.Of(keys.CloseWindow)
		items := []kit.MenuItem{
			{Text: "Save", Mods: ui.Cmd, Key: ui.KeyS, Disabled: off || x.looking() || !d.dirty.Peek() && !d.gone.Peek() && d.clash.Peek() == nil, Run: x.saveShown},
			{Text: "Close the file", Mods: mods, Key: key, Disabled: off, Run: func() { x.close(d) }},
			{},
		}
		for _, g := range menu {
			sub := kit.MenuItem{Text: g.title, Disabled: off || x.looking() && g.title == "Edit"}
			for _, it := range g.items {
				m, k := code.KeyOf(x.a.Keys, it.cmd)
				sub.Items = append(sub.Items, kit.MenuItem{Text: it.text, Mods: m, Key: k, Disabled: off || it.cmd == editor.Undo && !d.st.Buffer.CanUndo() || it.cmd == editor.Redo && !d.st.Buffer.CanRedo(), Run: func() { x.run(it.cmd) }})
			}
			items = append(items, sub)
		}
		items = append(items, kit.MenuItem{}, kit.MenuItem{Text: "Wrap long lines", Checked: x.e.wrap.Peek(), Run: func() { x.e.setWrap(!x.e.wrap.Peek()) }},
			kit.MenuItem{Text: "Minimap", Checked: x.e.minimap.Peek(), Run: func() { x.e.setMinimap(!x.e.minimap.Peek()) }})
		if !off && d.markdown() && d.clash.Peek() == nil {
			items = append(items, kit.MenuItem{Text: "Preview the Markdown", Checked: d.preview.Peek(), Run: x.togglePreview})
		}
		return append(items, kit.MenuItem{}, kit.MenuItem{Text: "All keyboard shortcuts", Run: func() { x.a.Shortcuts.Set(true) }})
	}))
	kit.Tip(b, "Editor commands and their keys", "")
}

// panelButton hides the panel, and shows it again with how many files changed.
func (x *session) panelButton() {
	ui.DynamicOn(x.e.hidden.Get, func(hidden bool) {
		label := map[bool]string{true: "Show the files and changes", false: "Hide the files and changes"}[hidden]
		b := ui.ButtonBase().Style(kit.Row, s.Justify(s.Center), s.Gap(4), s.MinWidth(32), s.Height(s.Fill), s.NoShrink(true), s.Padding(0, 6), kit.Muted,
			s.Hover(s.Background(kit.AccentHalf), s.TextColor(s.Palette.Text))).Label(label).OnClick(func() { x.e.hide(!hidden) }).Children(func() {
			if hidden {
				ui.DynamicOn(func() int { return x.e.git.Count(x.at) }, func(n int) {
					if n > 0 {
						kit.Count(fmt.Sprint(n), false)
					}
				})
			}
			ui.Icon(icon.PanelRight).Style(kit.I16)
		})
		kit.Tip(b, label, "")
	})
}

func (x *session) status() {
	bar := ui.Row().Style(kit.Row, kit.Wide, s.Height(24), s.NoShrink(true), s.Gap(12), s.Padding(0, 12), s.FontSize(11), kit.Muted, s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
	kit.Foot(bar, x.onScreen)
	bar.Children(func() {
		ui.DynamicOn(x.shown, func(d *doc) {
			if d == nil {
				ui.Text(func() string {
					if p := x.opening.Get(); p != "" {
						return "opening " + code.Short(p) + "…"
					}
					return "No file open"
				})
				return
			}
			ui.Text(code.Name(d.path)).Style(kit.One, kit.Mono, s.Shrink(8))
			ui.Text(d.lang).Style(s.NoShrink(true))
			ui.DynamicOn(d.hidden.Get, func(n int) {
				if n > 0 {
					kit.Tip(ui.Text("hidden characters: "+fmt.Sprint(n)).Style(s.TextColor(kit.Amber), s.NoShrink(true)),
						"Characters that don't show by themselves, or change the direction of the text around them, are marked in red", "")
				}
			})
			ui.DynamicOn(d.noGit.Get, func(why string) {
				if why != "" {
					kit.Tip(ui.Text("no marks of what changed").Style(kit.One, s.TextColor(kit.Amber)), "What git has of this file couldn't be read: "+why, "")
				}
			})
			ui.Spacer()
			// Where the caret is and how the text is written: one part of the
			// line, which gives way where the room is short, the last two
			// first. A merge has other things to say.
			ui.Show(func() bool { return d.clash.Get() == nil }, func() {
				ui.Row().Style(kit.Row, s.Gap(12), s.MinWidth(0), s.Shrink(1), s.Overflow(s.Clip)).Children(func() {
					ui.Show(func() bool { return !d.preview.Get() }, func() {
						line := ui.ButtonBase().Label("Go to line").Style(s.MinWidth(0), s.Shrink(1), s.Hover(s.TextColor(s.Palette.Text))).OnClick(func() { x.run(editor.GoToLine) }).Children(func() {
							ui.Text(func() string {
								p, sel := d.st.CursorPos(), d.st.Selections()
								t := fmt.Sprintf("Ln %d, Col %d", p.Line+1, column(d.st, p))
								if len(sel) > 1 {
									return t + fmt.Sprintf(" · %d cursors", len(sel))
								}
								if n := utf8.RuneCountInString(d.st.SelectedText()); n > 0 {
									t += fmt.Sprintf(" · %d selected", n)
								}
								return t
							}).Style(kit.One)
						})
						kit.Tip(line, "Go to line", x.e.key(editor.GoToLine))
					})
					least := s.Of(kit.One, s.MinWidth(0), s.Shrink(40))
					kit.Tip(ui.Text(d.indent).Style(least), "What Tab indents with here, as the file's own lines do", "")
					kit.Tip(ui.Text(func() string { d.edits.Get(); return code.LineEnds(d.st.Buffer) }).Style(least), "How the file's lines end", "")
				})
			})
			ui.Text(func() string {
				switch {
				case x.looking():
					return "read only"
				case d.saving.Get():
					return "saving…"
				case d.clash.Get() != nil:
					return "changed on disk too"
				case d.dirty.Get():
					return "unsaved"
				case d.gone.Get():
					return "deleted on disk"
				}
				return "saved"
			}).Style(s.NoShrink(true))
		})
	})
}

// column is a place's column in characters, from 1.
func column(st *editor.State, p editor.Pos) int {
	if p.Col > 1<<16 { // a line that long is no text to count in
		return p.Col + 1
	}
	at := st.Buffer.Offset(p)
	return len([]rune(st.Buffer.Slice(at-p.Col, at))) + 1
}
