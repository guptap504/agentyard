package changes

import (
	"cmp"
	"fmt"
	"path"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
)

// sections splits a status as the pane shows it; a file may be staged and
// changed since.
func sections(st control.GitStatus) (conflicts, staged, rest []vcs.File) {
	for _, f := range st.Files {
		if f.Conflict {
			conflicts = append(conflicts, f)
			continue
		}
		if f.Index != " " && f.Index != "?" {
			staged = append(staged, f)
		}
		if f.Work != " " {
			rest = append(rest, f)
		}
	}
	return conflicts, staged, rest
}

// mark is how a change shows: git's letter, U for untracked, ! for a
// conflict; and in words.
func mark(f vcs.File, staged bool) (letter string, c s.Color, word string) {
	if f.Conflict {
		return "!", kit.Red, "a merge conflict"
	}
	x := f.Work
	if staged {
		x = f.Index
	}
	switch x {
	case "?":
		return "U", kit.Green, "untracked"
	case "A":
		return "A", kit.Green, "added"
	case "D":
		return "D", kit.Red, "deleted"
	case "R":
		if f.Orig != "" {
			return "R", kit.Sky, "renamed from " + code.Name(f.Orig)
		}
		return "R", kit.Sky, "renamed"
	case "C":
		return "C", kit.Sky, "copied"
	case "T":
		return "T", kit.Amber, "type changed"
	}
	return "M", kit.Amber, "modified"
}

// row is a line of the list: a section's head, or one of its files.
type row struct {
	section string
	n       int
	open    bool
	staged  bool
	since   bool
	f       vcs.File
}

type rowKey struct {
	section, path string
}

const (
	conflictsTitle = "Merge conflicts"
	stagedTitle    = "Staged"
	changesTitle   = "Changes"
	sinceTitle     = "Committed since "
)

func (r *repo) rows() []row {
	now := r.status.Value.Get()
	c, st, un := sections(now)
	since, rest := sinceTitle+code.Name(now.Base), changesTitle
	if r.looking() {
		rest = "Not committed"
	}
	var out []row
	for _, x := range []struct {
		title string
		files []vcs.File
	}{{conflictsTitle, c}, {stagedTitle, st}, {rest, un}, {since, now.Since}} {
		if len(x.files) == 0 {
			continue
		}
		open := !r.closed.Has(x.title)
		out = append(out, row{section: x.title, n: len(x.files), open: open, staged: x.title == stagedTitle})
		if open {
			for _, f := range x.files {
				out = append(out, row{section: x.title, staged: x.title == stagedTitle, since: x.title == since, f: f})
			}
		}
	}
	return out
}

// files are a section's now.
func (r *repo) files(section string) []vcs.File {
	c, st, un := sections(r.status.Value.Peek())
	switch section {
	case conflictsTitle:
		return c
	case stagedTitle:
		return st
	}
	return un
}

var small = s.FontSize(12)

// Panel is a place's git pane; open opens a file in the editor.
func (c *Changes) Panel(at app.Place, open func(path string)) {
	r := c.repo(at)
	ui.DynamicOn(func() string {
		switch {
		case !r.status.Ready.Get() && r.status.Err.Get() == "":
			return "reading"
		case !r.status.Ready.Get():
			return "error"
		case !r.status.Value.Get().Repo:
			return "none"
		}
		return ""
	}, func(state string) {
		line := s.Of(kit.Row, s.Gap(6), s.Padding(8, 12), small, kit.Muted)
		switch state {
		case "reading":
			ui.Row().Style(line).Children(func() {
				kit.Spinner(12)
				ui.Text("reading the repo…")
			})
		case "error":
			ui.Text(r.status.Err).Selectable().Role(ui.RoleAlert).Style(s.Padding(8, 12), small, s.TextColor(kit.Red))
		case "none":
			ui.Text("This folder isn't in a git repository.").Style(line)
		default:
			ui.Column().Style(kit.Fill, small).Children(func() { r.pane(open) })
		}
	})
}

func (r *repo) pane(open func(string)) {
	if r.looking() {
		r.lookHead()
	} else {
		r.head()
		ui.Show(r.naming, r.nameBranch)
		r.notes()
		r.commitBox()
	}
	ui.Show(func() bool { return len(r.now().Files)+len(r.now().Since) == 0 }, func() {
		ui.Text(func() string {
			switch st := r.now(); {
			case !r.looking():
				return "No changes."
			case st.NoBase != "": // which is said above
				return ""
			default:
				return "Nothing changed since " + code.Name(st.Base) + "."
			}
		}).Style(kit.Grow, s.Padding(8, 12), kit.Muted)
	}, func() {
		ui.List(ui.NewMemoFunc(r.rows, slices.Equal[[]row]).Get, func(x row) rowKey { return rowKey{x.section, x.f.Path} }, func(x row, _ ui.ListRow) {
			if x.f.Path == "" {
				r.sectionRow(x)
			} else {
				r.fileRow(x, open)
			}
		}).RowHeight(24).Label("Changed files").Style(kit.Grow, kit.Wide, s.MinHeight(0), s.Padding(4, 0))
	})
	ui.Show(func() bool { return r.now().Truncated || r.now().SinceMore }, func() {
		ui.Text(fmt.Sprintf("… and more: only the first %d changed files are listed.", vcs.MaxFiles)).Style(s.Padding(4, 12), kit.Muted)
	})
	ui.Show(func() bool { return r.status.Err.Get() != "" }, func() {
		ui.Text(r.status.Err).Selectable().Role(ui.RoleAlert).Style(kit.Wide, s.NoShrink(true), s.Padding(4, 12), s.TextColor(kit.Red), s.MaxLines(6),
			s.BorderWidth(1, 0, 0, 0), s.BorderColor(kit.Hairline))
	})
}

// now is the repo as last read.
func (r *repo) now() control.GitStatus { return r.status.Value.Get() }

// looking says that the repo is only to read: it isn't the project's folder.
func (r *repo) looking() bool { return r.at.Look != "" }

// branchButton is the branch's name, with what there is to do about it.
func (r *repo) branchButton(label string) ui.Element {
	b := ui.ButtonBase().Label(label).
		Style(kit.Row, s.MinWidth(0), s.Gap(4), s.Padding(2, 4), s.Radius(4), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
		ui.Icon(icon.GitBranch).Style(kit.I14)
		ui.Text(func() string {
			if st := r.now(); st.Branch != "" {
				return code.Name(st.Branch)
			} else {
				return "detached at " + st.Head
			}
		}).Style(kit.One, s.FontWeight(s.Medium))
		ui.Icon(icon.ChevronDown).Style(kit.I12, s.Opacity(0.6))
	})
	kit.Tip(b, label, "")
	return b
}

const headHeight = 32

// lookHead is the branch that's looked at, which leads to the others, and why
// what it changed can't be told.
func (r *repo) lookHead() {
	ui.Row().Style(kit.Row, kit.Wide, s.Height(headHeight), s.NoShrink(true), s.Padding(0, 4, 0, 8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		r.branchButton("Look at another branch").OnClick(func() { r.a.Branches.Set(true) })
	})
	ui.DynamicOn(func() string { return r.now().NoBase }, func(why string) {
		if why != "" {
			kit.Strip(kit.Info, func() { ui.Text(code.Text(why)).Style(kit.Grow) })
		}
	})
}

func (r *repo) head() {
	ui.Row().Style(kit.Row, kit.Wide, s.Height(headHeight), s.NoShrink(true), s.Gap(2), s.Padding(0, 4, 0, 8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		// It opens at any time, as looking disturbs nobody; what changes the
		// folder waits for the agent.
		r.branchButton("Branches: look at one, or switch").Menu(kit.Menu(func() []kit.MenuItem {
			st, off := r.status.Value.Peek(), !r.peekCan()
			items := []kit.MenuItem{{Text: "Look at another branch or worktree…", Run: func() { r.a.Branches.Set(true) }}, {}}
			if off {
				why := "git is at work"
				if !st.Writable {
					why, _, _ = strings.Cut(code.Text(st.Why), ": ") // the rest says that changes wait
				}
				items = append(items, kit.MenuItem{Text: "To switch, wait: " + why, Disabled: true})
			}
			items = append(items, kit.MenuItem{Text: "New branch…", Disabled: off, Run: func() { r.name.Set(""); r.naming.Set(true) }}, kit.MenuItem{})
			for _, x := range st.Branches {
				items = append(items, kit.MenuItem{Text: "Switch to " + code.Short(x), Checked: x == st.Branch, Disabled: off || x == st.Branch, Run: func() { r.switchTo(x, false) }})
			}
			return items
		}))
		ui.Spacer()
		num := func(arrow, what string, n func(control.GitStatus) int) {
			ui.DynamicOn(func() int { return n(r.now()) }, func(n int) {
				if n > 0 {
					kit.Tip(ui.Text(fmt.Sprint(arrow, n)).Style(kit.Muted, s.NoShrink(true), s.Padding(0, 2)), fmt.Sprint(n, " to ", what), "")
				}
			})
		}
		num("↑", "push", func(st control.GitStatus) int { return st.Ahead })
		num("↓", "pull", func(st control.GitStatus) int { return st.Behind })
		sync := func(op, name string, ic *ui.SVG, off func(control.GitStatus) bool, tip func(control.GitStatus) string, run func()) {
			ui.DynamicOn(func() [2]string {
				return [2]string{r.busy.Get(), tip(r.now())}
			}, func(x [2]string) {
				b := ui.ButtonBase().Label(name).OnClick(run).Disabled(func() bool { return !r.can() || off(r.now()) }).
					Style(kit.Row, s.Justify(s.Center), s.Size(24, 24), s.Radius(8), s.NoShrink(true), kit.Muted, s.Hover(s.Background(kit.Accent), s.TextColor(s.Palette.Text))).Children(func() {
					if x[0] == op {
						kit.Spinner(12)
					} else {
						ui.Icon(ic).Style(kit.I12)
					}
				})
				kit.Tip(b, x[1], "")
			})
		}
		sync(control.GitFetch, "Fetch", icon.RefreshCw, func(st control.GitStatus) bool { return st.Remote == "" },
			func(control.GitStatus) string { return "Fetch (with your git login " + r.where() + ")" },
			func() { r.do(control.GitDoParams{Op: control.GitFetch}, "") })
		sync(control.GitPull, "Pull", icon.ArrowDown, func(st control.GitStatus) bool { return st.Upstream == "" }, func(st control.GitStatus) string {
			if st.Upstream == "" {
				return "Pull: the branch has no upstream"
			}
			return "Pull from " + code.Name(st.Upstream)
		}, func() {
			r.do(control.GitDoParams{Op: control.GitPull, Seen: &vcs.Seen{Branch: r.status.Value.Peek().Branch}}, "Pulled")
		})
		sync(control.GitPush, "Push", icon.ArrowUp, func(st control.GitStatus) bool { return st.Remote == "" || st.Branch == "" }, func(st control.GitStatus) string {
			switch {
			case st.Remote == "":
				return "Push: the repo has no remote"
			}
			return "Push to " + code.Name(cmp.Or(st.PushTo, st.Upstream, st.Remote))
		}, r.push)
	})
}

func (r *repo) nameBranch() {
	made := func() {
		b := strings.TrimSpace(r.name.Peek())
		if b == "" || !r.peekCan() {
			return
		}
		r.naming.Set(false)
		r.switchTo(b, true)
	}
	ui.Row().Style(kit.Row, kit.Wide, s.NoShrink(true), s.Gap(4), s.Padding(6, 8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		in := kit.TextField(r.name, "New branch", "new branch, from here").OnSubmit(made)
		in.Style(kit.Grow, s.Height(24), small, s.Radius(6), s.Padding(0, 6)).OnKey(func(e ui.KeyEvent) bool {
			if e.Key == ui.KeyEscape {
				r.naming.Set(false)
				return true
			}
			return false
		}).Focus()
		kit.Button(kit.Default, kit.XS, nil, "Make", made).Disabled(func() bool { return strings.TrimSpace(r.name.Get()) == "" || !r.can() })
	})
}

// notes say why nothing may be written now, and what git was left in.
func (r *repo) notes() {
	note := func(t kit.Tone, ic *ui.SVG, text string, more ...func()) {
		kit.Strip(t, func() {
			if ic != nil {
				ui.Icon(ic).Style(kit.I12, s.AlignSelf(s.Start), s.Margin(2, 0, 0, 0))
			}
			ui.Column().Style(kit.Grow, s.Align(s.Start), s.Gap(4)).Children(func() {
				ui.Text(text)
				for _, fn := range more {
					fn()
				}
			})
		}).Style(s.Align(s.Start), s.Gap(6))
	}
	ui.DynamicOn(func() string {
		if st := r.now(); !st.Writable {
			return st.Why
		}
		return ""
	}, func(why string) {
		if why != "" {
			note(kit.Info, nil, code.Text(why)+".")
		}
	})
	// While the app itself writes, the lock is its own.
	ui.Show(func() bool { return r.now().Locked && r.busy.Get() == "" }, func() {
		note(kit.Warn, icon.Lock, "Another git is using the repo (it has an index.lock).", func() {
			ui.Show(func() bool { return r.now().Writable }, func() {
				kit.Button(kit.Outline, kit.XS, nil, "Remove it…", r.unlock).Disabled(func() bool { return !r.can() })
			})
		})
	})
	ui.DynamicOn(func() string { return r.now().Op }, func(op string) {
		switch op {
		case "":
		case "merge":
			note(kit.Warn, icon.TriangleExclamationPoint, "A merge is in progress: fix the conflicts, stage them and commit, or abort it in a terminal (git merge --abort).")
		default:
			note(kit.Warn, icon.TriangleExclamationPoint, "A "+op+" is in progress: finish it or abort it in a terminal there.")
		}
	})
}

func (r *repo) commitBox() {
	ui.Column().Style(kit.Wide, s.NoShrink(true), s.Gap(6), s.Padding(8), s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
		ui.TextAreaBase(r.message).Lines(2, 8).OnSubmit(r.commit).Placeholder(func() string {
			if committable(r.now()) {
				return "Message (" + ui.ShortcutText(ui.Cmd, ui.KeyEnter) + " to commit)"
			}
			return "Stage changes to commit them"
		}).Label("Commit message").Disabled(func() bool { return !r.now().Writable }).
			Style(kit.Wide, s.Padding(6, 8), s.Radius(8), s.BorderWidth(1), s.BorderColor(kit.Input), s.Background(kit.InputFill), small, s.LineHeight(1.43),
				s.PlaceholderColor(s.Palette.TextMuted), s.Focused(s.BorderColor(kit.InputRing)))
		ui.Row().Style(kit.Row, kit.Wide, s.Gap(8)).Children(func() {
			kit.Tip(kit.Checkbox(r.amend, "Amend", "").Disabled(func() bool { return r.now().Head == "" }).Style(kit.Muted),
				"Replace the last commit with what's staged (and this message, if you give one)", "")
			ui.Spacer()
			ui.DynamicOn(func() [2]bool { return [2]bool{r.amend.Get(), r.busy.Get() == control.GitCommit} }, func(x [2]bool) {
				name := "Commit"
				if x[0] {
					name = "Amend"
				}
				if x[1] {
					name = "Committing…"
				}
				b := kit.Button(kit.Default, kit.XS, icon.Check, name, r.commit).Disabled(r.commitOff)
				if x[0] {
					b.Label("Amend the commit")
				}
			})
		})
	})
}

// act is one of a row's buttons; a write waits for the daemon's leave.
func (r *repo) act(ic *ui.SVG, label string, write bool, fn func()) {
	b := kit.IconButton(kit.XS, ic, label, "", fn)
	if write {
		b.Disabled(func() bool { return !r.can() })
	}
}

// hover shows a row's buttons while the pointer or the keyboard is on it.
var hover = s.Of(kit.Row, s.NoShrink(true), s.Opacity(0), s.GroupHover(s.Opacity(1)), s.GroupFocusWithin(s.Opacity(1)))

func (r *repo) sectionRow(x row) {
	ui.Row().Group().Style(kit.Row, kit.Wide, s.Height(24), s.Gap(4), s.Padding(0, 6, 0, 4), s.Hover(s.Background(kit.AccentHalf))).Children(func() {
		ui.ButtonBase().Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Gap(4), s.FontWeight(s.Medium), kit.Muted).Label(x.section).Expanded(x.open).
			OnClick(func() { r.closed.Toggle(x.section) }).Children(func() {
			ic := icon.ChevronRight
			if x.open {
				ic = icon.ChevronDown
			}
			ui.Icon(ic).Style(kit.I12)
			ui.Text(x.section).Style(kit.One)
			kit.Count(fmt.Sprint(x.n), false)
		})
		if r.looking() {
			return
		}
		ui.Row().Style(hover).Children(func() {
			all := func(fn func(...vcs.File)) func() { return func() { fn(r.files(x.section)...) } }
			switch x.section {
			case conflictsTitle:
				r.act(icon.Plus, "Stage them all (marks them resolved)", true, all(r.stage))
			case stagedTitle:
				r.act(icon.Minus, "Unstage them all", true, all(r.unstage))
			default:
				r.act(icon.Undo2, "Discard them all…", true, all(r.discard))
				r.act(icon.Plus, "Stage them all", true, all(r.stage))
			}
		})
	})
}

func (r *repo) fileRow(x row, open func(string)) {
	f := x.f
	letter, col, word := mark(f, x.staged || x.since)
	name, full := code.Name(path.Base(f.Path)), code.Name(f.Path)
	gone := f.Work == "D" || (x.staged || x.since) && f.Index == "D"
	sel := selection{Path: f.Path, Staged: x.staged, Since: x.since}
	if x.staged || x.since {
		sel.Orig = f.Orig
	}
	ui.Row().Group().Style(kit.Row, kit.Wide, s.Height(24), s.Gap(6), s.Padding(0, 6, 0, 20), s.Hover(s.Background(kit.AccentHalf)), s.Dynamic(func() s.Attr {
		if r.sel.Get() == sel {
			return s.Background(kit.Accent)
		}
		return s.Attr{}
	})).Children(func() {
		b := ui.ButtonBase().Style(kit.Row, kit.Grow, s.Justify(s.Start), s.Height(24), s.Gap(6)).Label(full + ", " + word).OnClick(func() { r.show(sel) }).Children(func() {
			ui.Text(name).Style(kit.One, s.Strikethrough(gone), s.When(gone, s.Opacity(0.7)))
			if d := path.Dir(f.Path); d != "." {
				ui.Text(code.Name(d)).Style(kit.One, s.FontSize(11), kit.Muted, s.Shrink(100))
			}
		})
		kit.Tip(b, code.Short(f.Path)+": "+word, "")
		ui.Row().Style(hover).Children(func() {
			if !gone {
				r.act(icon.FileText, "Open the file", false, func() { open(f.Path) })
			}
			switch {
			case r.looking():
			case x.staged:
				r.act(icon.Minus, "Unstage it", true, func() { r.unstage(f) })
			case f.Conflict:
				r.act(icon.Plus, "Stage it (marks it resolved)", true, func() { r.stage(f) })
			default:
				undo := "Discard the changes…"
				if f.Work == "?" {
					undo = "Delete it…"
				}
				r.act(icon.Undo2, undo, true, func() { r.discard(f) })
				r.act(icon.Plus, "Stage it", true, func() { r.stage(f) })
			}
		})
		ui.Text(letter).Style(s.Width(12), s.NoShrink(true), s.TextAlign(s.Center), kit.Mono, s.FontWeight(s.Semibold), s.TextColor(col))
	})
}

// ---- the diff

// file is the selected file's entry in the status, nil once it's no longer
// changed.
func (r *repo) file(sel selection) *vcs.File {
	c, staged, un := sections(r.now())
	in := append(c, un...)
	switch {
	case sel.Staged:
		in = staged
	case sel.Since:
		in = r.now().Since
	}
	for _, f := range in {
		if f.Path == sel.Path {
			return &f
		}
	}
	return nil
}

// before names a diff's left side; base is the branch that Since is against.
func before(sel selection, f *vcs.File, base string) string {
	switch {
	case sel.Since && f != nil && f.Index == "A":
		return "nothing: a new file"
	case sel.Since && sel.Orig != "":
		return code.Name(base) + " (" + code.Name(sel.Orig) + ")"
	case sel.Since:
		return code.Name(base) + ", where this left it"
	case sel.Staged && sel.Orig != "":
		return "HEAD (" + code.Name(sel.Orig) + ")"
	case sel.Staged && f != nil && f.Index == "A":
		return "nothing: a new file"
	case !sel.Staged && f != nil && f.Work == "?":
		return "nothing: an untracked file"
	case !sel.Staged && f != nil && !f.Conflict && f.Index != " ":
		return "staged"
	}
	return "HEAD"
}

// View is the diff that's open, over the files.
func (c *Changes) View(at app.Place, open func(path string)) {
	r := c.repo(at)
	ui.DynamicOn(r.sel.Get, func(sel selection) {
		if sel.Path != "" {
			r.diffView(sel, open)
		}
	})
}

// shape is how a diff's area looks but for the texts, which change in place.
type shape struct {
	message       string // in place of the texts
	reading       bool
	unified, wrap bool
}

func (r *repo) shape() shape {
	d := r.diff.Value.Get()
	sh := shape{unified: r.c.unified.Get(), wrap: r.c.wrap.Get(), reading: !r.diff.Ready.Get()}
	lf := func(x string) string { return strings.ReplaceAll(x, "\r\n", "\n") }
	switch {
	case sh.reading:
	case d.Binary:
		sh.message = "It's a binary file, so the diff isn't shown."
	case d.Note != "":
		sh.message = "The diff isn't shown: " + code.Text(d.Note) + "."
	case d.Original == d.Modified && r.sel.Get().Orig != "":
		sh.message = "Renamed from " + code.Name(r.sel.Get().Orig) + ". The text is the same."
	case d.Original == d.Modified:
		sh.message = "The text is the same on both sides."
	case lf(d.Original) == lf(d.Modified):
		sh.message = "Only the line endings differ."
	}
	return sh
}

func (r *repo) diffView(sel selection, open func(string)) {
	// The diff again with each status: shown anew where it changed.
	n := 0
	ui.Watch(func() int { r.status.Value.Get(); n++; return n }, func(_, prev int) {
		if prev != 0 {
			r.diff.Reload()
		}
	})
	file := func() *vcs.File { return r.file(sel) }
	state := ui.NewSignal[*editor.DiffState](nil)
	ui.OnCleanup(func() { r.shown = nil })
	line := s.Of(s.Padding(6, 12), small, kit.Muted)
	ui.Column().Style(kit.Fill).Role(ui.RoleGroup).Label("Diff of " + code.Name(sel.Path)).Children(func() {
		ui.Row().Style(kit.Row, kit.Wide, s.Height(32), s.NoShrink(true), s.Gap(4), s.Padding(0, 4, 0, 12), small, s.BorderWidth(0, 0, 1, 0), s.BorderColor(kit.Hairline)).Children(func() {
			kit.Tip(ui.Text(code.Name(sel.Path)).Style(kit.One, kit.Mono, s.Shrink(0.2)), code.Short(sel.Path), "") // the last to go
			ui.Text(func() string {
				switch f := file(); {
				case sel.Since:
					return "committed since " + code.Name(r.now().Base)
				case sel.Staged:
					return "staged change"
				case f != nil && f.Conflict:
					return "conflict"
				}
				return "unstaged change"
			}).Style(kit.One, kit.Muted, s.Shrink(8)).TooltipTruncated() // before the buttons do
			ui.DynamicOn(state.Get, func(d *editor.DiffState) {
				if d == nil {
					return
				}
				ui.Text(func() string {
					if d.Comparing() {
						return "comparing…"
					}
					added, deleted := d.Stats()
					return fmt.Sprintf("+%d −%d", added, deleted)
				}).Style(kit.One, kit.Muted, s.Shrink(8)).TooltipTruncated()
			})
			ui.Spacer()
			ui.DynamicOn(state.Get, func(d *editor.DiffState) {
				if d == nil {
					return
				}
				kit.IconButton(kit.XS, icon.ArrowUp, "Previous change", "", func() { i, _ := d.CurrentHunk(); d.GoToHunk(max(0, i-1)) })
				kit.IconButton(kit.XS, icon.ArrowDown, "Next change", "", func() { i, _ := d.CurrentHunk(); d.GoToHunk(i + 1) })
			})
			kit.IconButton(kit.XS, icon.SlidersHorizontal, "How the diff shows", "", nil).Menu(kit.Menu(func() []kit.MenuItem {
				uni, wrap := r.c.unified.Peek(), r.c.wrap.Peek()
				set := func(sig *ui.Signal[bool], key string, on bool) func() {
					return func() { sig.Set(on); core.SetPref(r.a.Core, key, on) }
				}
				return []kit.MenuItem{
					{Text: "Side by side", Checked: !uni, Run: set(r.c.unified, "diff-unified", false)},
					{Text: "Unified", Checked: uni, Run: set(r.c.unified, "diff-unified", true)},
					{},
					{Text: "Wrap long lines", Checked: wrap, Run: set(r.c.wrap, "diff-wrap", !wrap)},
				}
			}))
			ui.DynamicOn(func() [2]bool {
				f := file()
				return [2]bool{f != nil, f == nil || f.Work != "D" && !((sel.Staged || sel.Since) && f.Index == "D")}
			}, func(x [2]bool) {
				if x[1] {
					kit.IconButton(kit.XS, icon.FileText, "Open the file", "", func() { open(sel.Path) }) // as in the list
				}
				if !x[0] || r.looking() {
					return
				}
				f := vcs.File{Path: sel.Path, Orig: sel.Orig}
				if sel.Staged {
					kit.Button(kit.Outline, kit.XS, icon.Minus, "Unstage", func() { r.unstage(f) }).Disabled(func() bool { return !r.can() })
				} else {
					kit.Button(kit.Outline, kit.XS, icon.Plus, "Stage", func() { r.stage(f) }).Disabled(func() bool { return !r.can() })
				}
			})
			kit.IconButton(kit.XS, icon.X, "Close the diff", "", func() { r.show(selection{}) })
		})
		ui.Show(func() bool { return r.diff.Err.Get() != "" }, func() {
			// A few lines of it, the whole in a tooltip: a long one ran out of the pane.
			ui.Text(r.diff.Err).TooltipTruncated().Selectable().Role(ui.RoleAlert).Style(kit.Wide, s.NoShrink(true), s.Padding(12), small, s.TextColor(kit.Red), s.MaxLines(6))
		})
		ui.Show(func() bool { return r.diff.Ready.Get() && r.status.Ready.Get() && file() == nil }, func() {
			text := "It's no longer changed."
			if sel.Staged {
				text = "It's no longer changed in what's staged."
			}
			ui.Text(text).Style(line)
		})
		ui.DynamicOn(r.shape, func(sh shape) {
			if sh.reading || sh.message != "" {
				r.a.Post(func() { state.Set(nil) })
			}
			if sh.reading {
				ui.Show(func() bool { return r.diff.Err.Get() == "" }, func() {
					ui.Row().Style(kit.Row, s.Gap(6), line).Children(func() {
						kit.Spinner(12)
						ui.Text("reading…")
					})
				})
				return
			}
			if sh.message != "" {
				ui.Text(sh.message).Style(kit.Wide, s.Padding(24), s.TextAlign(s.Center), s.FontSize(14), kit.Muted)
				return
			}
			r.texts(sel, sh, state)
		})
	})
}

// texts shows the two sides.
func (r *repo) texts(sel selection, sh shape, state *ui.Signal[*editor.DiffState]) {
	now := r.diff.Value.Peek()
	d := code.NewDiff(r.a.Keys, sel.Path, code.Text(now.Original), code.Text(now.Modified), r.a.Dark.Peek())
	d.Font = code.FontAt(r.a.TermSize.Peek())
	d.Wrap = sh.wrap
	if sh.unified {
		d.Layout = editor.DiffUnified
	}
	r.shown = d
	r.a.Post(func() {
		if r.shown == d { // not gone meanwhile
			state.Set(d)
		}
	})
	ui.OnCleanup(func() { r.shown = nil })
	n := 0
	ui.Watch(func() int { r.diff.Value.Get(); n++; return n }, func(_, _ int) {
		x := r.diff.Value.Peek()
		if x.Original != now.Original || x.Modified != now.Modified {
			now = x
			d.Old.Reset(code.Text(x.Original))
			d.New.Reset(code.Text(x.Modified))
			d.Refresh()
		}
	})
	ui.Watch(r.a.Dark.Get, func(dark, _ bool) {
		if th := code.Theme(dark); d.Theme != th {
			d.Theme = th
			d.Refresh()
		}
	})
	ui.Watch(r.a.TermSize.Get, func(n, _ float32) {
		d.Font = code.FontAt(n)
		d.Refresh()
	})
	if !sh.unified {
		ui.Row().Style(kit.Wide, s.NoShrink(true), s.FontSize(11), kit.Muted).Children(func() {
			side := s.Of(kit.One, s.Grow(1), s.Basis(0), s.Padding(4, 12))
			ui.Text(func() string { return before(sel, r.file(sel), r.now().Base) }).Style(side, s.BorderWidth(0, 1, 0, 0), s.BorderColor(kit.Hairline))
			after := "the file now"
			switch {
			case sel.Staged:
				after = "staged"
			case sel.Since:
				after = "its last commit"
			}
			ui.Text(after).Style(side)
		})
	}
	editor.DiffView(d).Style(kit.Grow, kit.Wide, s.MinHeight(0))
}
