package editor

import (
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/code"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
)

// session is an agent's open files and folders: its project's, or those of
// what's looked at in its place, which nothing is written to.
type session struct {
	e     *Editor
	a     *app.App
	agent string
	at    app.Place

	docs    *ui.Signal[[]*doc]
	active  *ui.Signal[int]
	opening *ui.Signal[string]  // the file being read, to go on screen
	refused *ui.Signal[refusal] // the file that wasn't opened, in place of the others

	dirs   *ui.Signal[map[string]dir] // the folders listed; "" is the project's
	open   *ui.Set[string]            // those unfolded
	chosen *ui.Signal[string]         // the tree's row with the keyboard
	side   *ui.Signal[int]            // 0 the files, 1 the git changes

	checking, checkAgain bool
	listing, listAgain   bool
	treeFocus            func()
	line                 fileLine
	take                 bool             // the file takes the keyboard as it's made
	roomy                *ui.Signal[bool] // the text's part is wide enough for a minimap
	want                 string           // the folder to bring into view in the tree
	wanted               *ui.Signal[int]  // counts the times one was asked for
}

// fileLine is a line (from 1) to go to in a file that's being opened, and in
// it a column with what's selected from there, in bytes.
type fileLine struct {
	path   string
	line   int
	col, n int
}

type refusal struct{ path, why string }

// dir is a folder as last listed.
type dir struct {
	list control.FileList
	err  string
}

// doc is an open file.
type doc struct {
	x    *session
	path string
	lang string
	st   *editor.State
	disk string           // the file as last read or saved
	base control.FileStat // its stat then

	dirty   *ui.Signal[bool]
	edits   *ui.Signal[int] // counts them, for what follows the text
	saving  *ui.Signal[bool]
	again   bool               // a save was asked for while one was under way
	gone    *ui.Signal[bool]   // deleted on disk: saving writes it again
	problem *ui.Signal[string] // it can't be read any more (too large, binary)
	stat    control.FileStat   // and its stat then
	from    string             // the Hash of what the changes were made to, if it isn't disk's and only that is known (recover)
	clash   *ui.Signal[*clash]
	hidden  *ui.Signal[int] // characters that don't show by themselves
	preview *ui.Signal[bool]

	git    string             // git's version, as DiffBase has it
	noGit  *ui.Signal[string] // why that couldn't be read
	looks  int
	el     ui.Element      // the editor on screen
	indent string          // what Tab indents with: "Spaces: 2"
	scope  scope           // what the caret's line is in, as last asked
	copy   *recovery.Draft // of what isn't saved
}

// clash is a change on disk to a file with changes of the user's.
type clash struct {
	theirs string
	stat   control.FileStat
	mine   editor.Snapshot   // before the user merged any of it
	merge  *editor.DiffState // theirs beside the file's own buffer
}

// looking says that it isn't the project's folder.
func (x *session) looking() bool { return x.at.Look != "" }

func newSession(e *Editor, at app.Place) *session {
	return &session{e: e, a: e.a, agent: at.Agent, at: at, docs: ui.NewSignalFunc[[]*doc](nil, nil), active: ui.NewSignal(0), opening: ui.NewSignal(""),
		refused: ui.NewSignal(refusal{}), dirs: ui.NewSignalFunc(map[string]dir{}, nil), open: ui.NewSet[string](), chosen: ui.NewSignal(""), side: ui.NewSignal(0),
		roomy: ui.NewSignal(true), wanted: ui.NewSignal(0)}
}

func (x *session) unsaved() []string {
	var out []string
	for _, d := range x.docs.Peek() {
		if d.dirty.Peek() {
			out = append(out, code.Short(d.path))
		}
	}
	return out
}

func (x *session) count() { x.a.SetUnsaved(x.agent, len(x.unsaved())) }

func (x *session) find(p string) *doc {
	for _, d := range x.docs.Peek() {
		if d.path == p {
			return d
		}
	}
	return nil
}

// current is the file whose tab is chosen, unless one that wasn't opened is
// in its place. It follows them.
func (x *session) current() *doc {
	ds, i := x.docs.Get(), x.active.Get()
	if x.refused.Get().path != "" || i < 0 || i >= len(ds) {
		return nil
	}
	return ds[i]
}

// shown is the file on screen: none under a diff.
func (x *session) shown() *doc {
	if x.e.git.Diff(x.at) != "" {
		return nil
	}
	return x.current()
}

func (x *session) peekShown() *doc { return ui.Untrack(x.shown) }

func (x *session) focus() {
	d := x.peekShown()
	switch {
	case d == nil:
		if x.treeFocus != nil && ui.Untrack(func() bool { return x.e.git.Diff(x.at) == "" }) {
			x.treeFocus()
		}
	case d.clash.Peek() != nil:
		d.clash.Peek().merge.Focus()
		d.clash.Peek().merge.Refresh()
	case d.preview.Peek():
	case d.el.Valid():
		d.el.Focus()
	default:
		x.take = true
	}
}

// do is an app shortcut while the editor is on screen.
func (x *session) do(act keys.Action) bool {
	d := x.peekShown()
	diff := ui.Untrack(func() string { return x.e.git.Diff(x.at) })
	switch act {
	case keys.Find:
		switch {
		case diff != "":
			x.e.git.Find(x.at)
		case d != nil:
			x.run(editor.FindReplace)
		default:
			return false
		}
		return true
	case keys.CloseWindow:
		switch {
		case diff != "":
			x.e.git.CloseDiff(x.at)
		case d != nil:
			x.close(d)
		case x.refused.Peek().path != "":
			x.refused.Set(refusal{})
		default:
			return false
		}
		return true
	}
	return false
}

// run runs a command in the file on screen.
func (x *session) run(cmd editor.Command) {
	d := x.peekShown()
	if d == nil {
		return
	}
	d.preview.Set(false)
	if x.looking() && cmd == editor.FindReplace {
		cmd = editor.Find
	}
	opens := cmd == editor.Find || cmd == editor.FindReplace || cmd == editor.GoToLine // a bar, which takes the keyboard
	x.later(func() {
		if !opens {
			x.focus()
		}
		if c := d.clash.Peek(); c != nil {
			c.merge.Run(cmd)
			return
		}
		type now struct {
			text        uint64
			sel, folded string
		}
		at := func() now {
			return now{d.st.Buffer.Version(), fmt.Sprint(d.st.Selections()), fmt.Sprint(d.st.Folded())}
		}
		was := at()
		if d.st.Run(cmd); !opens && at() == was {
			x.a.Hint(titleOf(cmd)+": nothing to do here", "")
		}
	})
}

// later runs fn once what was changed is on screen.
func (x *session) later(fn func()) {
	if c := x.a.Window(); c != nil {
		c.After(0, fn)
	}
}

func (x *session) togglePreview() {
	if d := x.peekShown(); d != nil {
		d.preview.Set(!d.preview.Peek())
		x.later(x.focus)
	}
}

// ---- folders

// relist lists the project's folder and the unfolded ones again.
func (x *session) relist() {
	if x.listing {
		x.listAgain = true
		return
	}
	x.listing = true
	want := []string{""}
	for _, d := range x.open.PeekKeys() {
		if x.unfolded(d) {
			want = append(want, d)
		}
	}
	slices.Sort(want)
	app.Go(x.a, func() (map[string]dir, error) {
		out := map[string]dir{}
		for _, p := range want {
			if p != "" && out[path.Dir(p)].err != "" { // its folder is gone
				continue
			}
			l, err := x.a.Core.FileList(x.agent, x.at.Look, p)
			d := dir{list: l}
			if err != nil {
				d.err = code.Text(err.Error())
			}
			out[p] = d
		}
		return out, nil
	}, func(got map[string]dir, _ error) {
		x.listing = false
		if x.a.Core.Now().Error != "" && len(x.dirs.Peek()) > 0 && got[""].err != "" {
			got = nil // the daemon is away: what was listed stays
		}
		x.keep(got)
		if x.listAgain {
			x.listAgain = false
			x.relist()
		}
	})
}

// unfolded says that a folder and all around it are.
func (x *session) unfolded(p string) bool {
	for ; p != "." && p != ""; p = path.Dir(p) {
		if !x.open.PeekHas(p) {
			return false
		}
	}
	return true
}

func same(a, b dir) bool {
	return a.err == b.err && a.list.Truncated == b.list.Truncated && slices.Equal(a.list.Entries, b.list.Entries)
}

func (x *session) keep(got map[string]dir) {
	now, changed := map[string]dir{}, false
	maps.Copy(now, x.dirs.Peek())
	for p, d := range got {
		if old, ok := now[p]; !ok || !same(old, d) {
			now[p], changed = d, true
		}
	}
	if changed {
		x.dirs.Set(now)
	}
}

// list lists a folder just unfolded.
func (x *session) list(p string) {
	app.Go(x.a, func() (control.FileList, error) { return x.a.Core.FileList(x.agent, x.at.Look, p) }, func(l control.FileList, err error) {
		d := dir{list: l}
		if err != nil {
			d.err = code.Text(err.Error())
		}
		x.keep(map[string]dir{p: d})
	})
}

// changed looks again at everything shown: something in the project may have
// changed.
func (x *session) changed() {
	x.check()
	x.relist()
	x.e.git.Changed(x.at)
}

// ---- files

// openAt opens a file at a line (from 1, 0 none), with n bytes selected from
// its column col: a text found there, if it's there still. The path came from
// what a program printed: the daemon keeps it inside the project, and says
// why when it isn't a file there.
func (x *session) openAt(p string, line, col, n int) {
	if p != "" {
		p = path.Clean(p)
	}
	if p == "" || p == "." {
		x.refuse("/", "That's the project's folder, not a file in it.")
		return
	}
	x.line = fileLine{p, line, col, n}
	x.openFile(p)
}

// openFile puts a file on screen, reading it unless it's open.
func (x *session) openFile(p string) {
	if x.line.path != p {
		x.line = fileLine{}
	}
	x.e.git.CloseDiff(x.at)
	x.chosen.Set(p)
	if d := x.find(p); d != nil {
		x.opening.Set("")
		x.show(d)
		return
	}
	if x.opening.Peek() == p {
		return
	}
	x.opening.Set(p)
	app.Go(x.a, func() (control.FileContent, error) { return x.a.Core.FileRead(x.agent, x.at.Look, p) }, func(f control.FileContent, err error) {
		if x.opening.Peek() != p { // another was asked for since
			return
		}
		x.opening.Set("")
		if err != nil {
			x.refuse(p, err.Error())
			return
		}
		d := x.newDoc(p, f)
		x.docs.Set(append(slices.Clone(x.docs.Peek()), d))
		x.show(d)
	})
}

func (x *session) refuse(p, why string) { x.refused.Set(refusal{p, code.Text(why)}) }

func (x *session) show(d *doc) {
	x.refused.Set(refusal{})
	x.active.Set(slices.Index(x.docs.Peek(), d))
	if l := x.line; l.path == d.path && l.line > 0 {
		d.preview.Set(false)
		at := editor.Pos{Line: min(l.line, d.st.Buffer.Snapshot().LineCount()) - 1}
		// The file may have changed since the text was found in it: the
		// caret never goes past the line's end, or into a character.
		text := strings.TrimRight(d.st.Buffer.Line(at.Line), "\r\n")
		if end := l.col + l.n; at.Line == l.line-1 && l.col >= 0 && l.n >= 0 && end <= len(text) && utf8.ValidString(text[l.col:end]) && utf8.ValidString(text[:l.col]) {
			at.Col = l.col
			d.st.GoTo(at)
			if l.n > 0 {
				start := d.st.Buffer.Offset(at)
				d.st.Select(start, start+l.n)
			}
		} else {
			d.st.GoTo(at)
		}
	}
	x.line = fileLine{}
	d.look()
	d.takeKeys()
}

// takeKeys gives a file the keyboard once it's on screen as it is now, unless
// a dialog has it (one of several files restored).
func (d *doc) takeKeys() {
	d.x.later(func() {
		if ui.Untrack(d.x.onScreen) && d.x.peekShown() == d && !kit.DialogOpen() {
			d.x.focus()
		}
	})
}

func (x *session) newDoc(p string, f control.FileContent) *doc {
	lang, l := code.LanguageOf(p, f.Content)
	b := editor.NewBuffer(f.Content)
	b.SetLanguage(l)
	d := &doc{x: x, path: p, lang: lang, disk: f.Content, base: f.Stat, dirty: ui.NewSignal(false), edits: ui.NewSignal(0), saving: ui.NewSignal(false),
		gone: ui.NewSignal(false), problem: ui.NewSignal(""), clash: ui.NewSignal[*clash](nil), hidden: ui.NewSignal(0), noGit: ui.NewSignal(""), preview: ui.NewSignal(false),
		copy: x.a.Recovery.Draft()}
	d.st = code.Look(&editor.State{Buffer: b, ReadOnly: x.looking(), SoftWrap: x.e.wrap.Peek(), Bindings: x.e.bindings, ChangeColumn: true, Label: code.Name(p), OnInput: d.input},
		x.a.Dark.Peek())
	d.st.Font = code.FontAt(x.a.TermSize.Peek())
	// It indents as the file's own lines do, which the status bar says.
	in := code.IndentOf(b)
	in.Set(d.st)
	d.indent = in.String()
	d.marks()
	b.OnEdit(func(_, now editor.Snapshot, changes []editor.Change) {
		d.edits.Set(d.edits.Peek() + 1)
		d.follow()
		if d.hidden.Peek() > 0 || code.Hides(now, changes) {
			d.marks()
		}
	})
	return d
}

// input has the file's own keys, before the editor's.
func (d *doc) input(ev editor.InputEvent) bool {
	if ev.Kind == editor.InputKeyDown && ev.Key == ui.KeyS && ev.Mods == ui.Cmd {
		d.save()
		return true
	}
	return false
}

func (d *doc) markdown() bool { return d.lang == "Markdown" }

// marks shows the text's hidden characters.
func (d *doc) marks() {
	rs, _ := code.Marks(d.st.Buffer.Snapshot())
	d.st.SetReplacements(rs)
	d.hidden.Set(len(rs))
}

// follow notes whether the text is what's on disk.
func (d *doc) follow() {
	d.dirty.Set(d.st.Buffer.Modified())
	d.x.count()
	d.keep()
}

// look shows git's version again, as marks of changes in the gutter.
func (d *doc) look() {
	var st control.GitStatus
	if !ui.Untrack(func() (ok bool) { st, ok = d.x.e.git.Status(d.x.at); return ok }) {
		return
	}
	d.looks++
	n := d.looks
	in, more := st.Files, st.Truncated
	p := control.GitDiffParams{Path: d.path}
	p.Look = d.x.at.Look
	if strings.HasPrefix(p.Look, "refs/") { // a branch's: what it changed
		in, more, p.Since = st.Since, st.SinceMore || st.NoBase != "", true
	}
	i := slices.IndexFunc(in, func(f vcs.File) bool { return f.Path == d.path })
	if i >= 0 {
		p.Orig = in[i].Orig
		if !p.Since {
			p.Orig = ""
		}
	}
	switch {
	case !st.Repo, i < 0 && more, i >= 0 && (in[i].Work == "?" || in[i].Index == "A" && in[i].Work == " "):
		d.noGit.Set("")
		d.against("", false)
	case i < 0: // as git has it
		d.noGit.Set("")
		d.against(d.disk, true)
	default:
		app.Go(d.x.a, func() (control.GitDiff, error) { return d.x.a.Core.GitDiff(d.x.agent, p) }, func(g control.GitDiff, err error) {
			if n != d.looks {
				return
			}
			if err != nil { // the marks there are may be of another version
				d.against("", false)
				d.noGit.Set(err.Error())
				return
			}
			d.noGit.Set("")
			d.against(g.Original, !g.Binary && g.Note == "")
		})
	}
}

func (d *doc) against(text string, on bool) {
	b := d.st.DiffBase
	switch {
	case !on && b == nil, on && b != nil && d.git == text:
		return
	case !on:
		d.st.DiffBase = nil
	case b == nil:
		d.st.DiffBase = editor.NewBuffer(text)
	default:
		b.Reset(text)
	}
	d.git = text
	d.st.Refresh()
}

func raw(s editor.Snapshot) string {
	var b strings.Builder
	b.Grow(s.Len())
	_, _ = s.WriteTo(&b)
	return b.String()
}

// put makes a file's text what's on disk, changing it as little as it can,
// outside the user's undo.
func (d *doc) put(text string) {
	b := d.st.Buffer
	to := editor.NewBuffer(text).String() // with \n alone, as the buffer's
	b.EndGroup()
	if es := changes(b.String(), to); len(es) > 0 {
		b.EditRemote(es...)
	}
	if raw(b.Snapshot()) != text { // the line endings changed
		b.Reset(text)
	}
}

// changes are the edits that make a text another one, line by line: a caret
// between two of them stays where it is.
func changes(from, to string) []editor.Edit {
	if from == to {
		return nil
	}
	if len(from)+len(to) > 1<<20 { // comparing lines would take a while
		return []editor.Edit{less(from, editor.Edit{Start: 0, End: len(from), Text: to})}
	}
	// Each line ends in a newline here, the last one's isn't in the text.
	cur := from + "\n"
	var out []editor.Edit
	line, at := 1, 0
	next := func(n int) int { // where line n starts
		for ; line < n; line++ {
			at += strings.IndexByte(cur[at:], '\n') + 1
		}
		return at
	}
	for _, h := range editor.DiffPatch("a", "b", cur, to+"\n").Hunks {
		n := h.OldStart
		if h.OldLines == 0 {
			n++ // after that line
		}
		for i := 0; i < len(h.Lines); {
			if h.Lines[i][0] == ' ' {
				n++
				i++
				continue
			}
			e := editor.Edit{Start: next(n)}
			var add strings.Builder
			for ; i < len(h.Lines) && h.Lines[i][0] != ' '; i++ {
				if h.Lines[i][0] == '-' {
					n++
				} else {
					add.WriteString(h.Lines[i][1:] + "\n")
				}
			}
			e.End, e.Text = next(n), add.String()
			switch end := len(from); {
			case e.End <= end:
			case e.Text == "": // the last lines went, and the newline before
				e.Start, e.End = max(0, e.Start-1), end
			case e.Start > end: // lines after the last
				e.Start, e.End, e.Text = end, end, "\n"+strings.TrimSuffix(e.Text, "\n")
			default:
				e.End, e.Text = end, strings.TrimSuffix(e.Text, "\n")
			}
			out = append(out, less(from, e))
		}
	}
	return out
}

// less is an edit without what it leaves as it is at its ends.
func less(from string, e editor.Edit) editor.Edit {
	cur, to := from[e.Start:e.End], e.Text
	i := 0
	for i < len(cur) && i < len(to) && cur[i] == to[i] {
		i++
	}
	a, z := len(cur), len(to)
	for a > i && z > i && cur[a-1] == to[z-1] {
		a--
		z--
	}
	inRune := func(s string, i int) bool { return i < len(s) && s[i]&0xc0 == 0x80 }
	for inRune(cur, i) || inRune(to, i) {
		i--
	}
	for inRune(cur, a) || inRune(to, z) {
		a++
		z++
	}
	return editor.Edit{Start: e.Start + i, End: e.Start + a, Text: to[i:z]}
}

// saved notes that the disk has a text, which the buffer had at a snapshot.
func (d *doc) saved(at editor.Snapshot, text string, stat control.FileStat) {
	d.st.Buffer.MarkSavedAt(at)
	d.disk, d.base, d.from = text, stat, ""
	d.gone.Set(false)
	d.problem.Set("")
	d.agree()
	d.follow()
}

// agree ends a clash. The file's own editor takes the merge's place, and the
// keyboard it had.
func (d *doc) agree() {
	if d.clash.Peek() != nil {
		d.takeKeys()
		d.clash.Set(nil)
	}
}

func (x *session) saveShown() {
	if d := x.peekShown(); d != nil {
		d.save()
	}
}

// save writes the file, unless it changed on disk since it was read.
func (d *doc) save() {
	if d.x.looking() {
		return
	}
	c := d.clash.Peek()
	if d.saving.Peek() {
		d.again = true
		return
	}
	if c == nil && !d.dirty.Peek() && !d.gone.Peek() {
		return
	}
	if why := d.problem.Peek(); why != "" {
		stat := d.stat
		d.x.a.Confirm(app.Confirm{Title: "Write over " + code.Short(d.path) + "?",
			Body:   "It changed on disk, and can't be shown beside yours: " + why + ". Saving puts what's here in its place.",
			Action: "Write over it", Danger: true, Run: func() { d.write(d.st.Buffer.Snapshot(), stat, false) }})
		return
	}
	stat := d.base
	if c != nil {
		stat = c.stat
	}
	d.write(d.st.Buffer.Snapshot(), stat, d.gone.Peek())
}

func (d *doc) write(at editor.Snapshot, base control.FileStat, gone bool) {
	if d.saving.Peek() {
		return
	}
	x := d.x
	merging := d.clash.Peek() != nil
	d.saving.Set(true)
	d.again = false
	d.st.Buffer.EndGroup()
	text := raw(at)
	app.Go(x.a, func() (control.FileWritten, error) {
		if !gone {
			return x.a.Core.FileWrite(x.agent, d.path, text, &base)
		}
		// It isn't there to compare with: unless it's back by now.
		if now, err := x.a.Core.FileStat(x.agent, x.at.Look, d.path); err != nil || now.Exists {
			return control.FileWritten{FileStat: now, Conflict: err == nil}, err
		}
		return x.a.Core.FileWrite(x.agent, d.path, text, &control.FileStat{}) // still not there
	}, func(w control.FileWritten, err error) {
		d.saving.Set(false)
		switch {
		case err != nil:
			x.a.Toast(ui.Toast{ID: "save:" + x.agent + ":" + d.path, Type: "error", Title: code.Short(d.path) + " wasn't saved", Description: code.Error(err).Error(), Timeout: -1})
		case w.Conflict:
			if merging {
				x.a.Toast(ui.Toast{ID: "save:" + x.agent + ":" + d.path, Type: "warning", Title: code.Short(d.path) + " changed on disk again", Description: "Here's what it is now."})
			}
			x.check()
		default:
			x.a.CloseToast("save:" + x.agent + ":" + d.path)
			d.saved(at, text, w.FileStat)
			x.e.git.Refresh(x.at)
			if d.again {
				d.save()
			}
		}
	})
}

// keepTheirs ends a clash with the text on disk, as an edit to undo.
func (d *doc) keepTheirs() {
	c := d.clash.Peek()
	if c == nil || d.saving.Peek() {
		return
	}
	b := d.st.Buffer
	b.EndGroup()
	if to := editor.NewBuffer(c.theirs).String(); to != b.String() {
		b.Set(to)
	}
	if t := editor.NewBuffer(c.theirs); raw(b.Snapshot()) != c.theirs && !t.MixedLineEndings() {
		b.SetLineEnding(t.LineEnding()) // which keeps yours to undo to
	}
	if raw(b.Snapshot()) != c.theirs {
		b.Reset(c.theirs)
	}
	d.saved(b.Snapshot(), c.theirs, c.stat)
}

// keepMine saves the user's text as it was before any merging.
func (d *doc) keepMine() {
	c := d.clash.Peek()
	if c == nil || d.saving.Peek() {
		return
	}
	b := d.st.Buffer
	b.EndGroup()
	if mine := c.mine.String(); mine != b.String() {
		b.Set(mine)
	}
	d.write(b.Snapshot(), c.stat, false)
}

// found is what's on disk for an open file.
type found struct {
	d       *doc
	base    control.FileStat
	stat    control.FileStat
	read    bool
	text    string
	problem string
}

// check compares the open files with the disk: one the user hasn't changed
// is reloaded, one they have is a clash.
func (x *session) check() {
	if x.checking {
		x.checkAgain = true
		return
	}
	type ask struct {
		found
		known control.FileStat // the last stat seen
	}
	var asks []ask
	for _, d := range x.docs.Peek() {
		if d.saving.Peek() {
			continue // its write finds out
		}
		k := d.base
		if c := d.clash.Peek(); c != nil {
			k = c.stat
		} else if d.problem.Peek() != "" {
			k = d.stat
		}
		if d.gone.Peek() {
			k = control.FileStat{}
		}
		asks = append(asks, ask{found{d: d, base: d.base}, k})
	}
	if len(asks) == 0 {
		return
	}
	x.checking = true
	app.Go(x.a, func() ([]found, error) {
		var out []found
		for _, q := range asks {
			f := q.found
			st, err := x.a.Core.FileStat(x.agent, x.at.Look, f.d.path)
			if err != nil {
				continue // the daemon or the link is away: the next change tries again
			}
			f.stat = st
			if st.Exists && (!q.known.Exists || st.Size != q.known.Size || st.ID != q.known.ID || !st.Mtime.Equal(q.known.Mtime)) {
				got, err := x.a.Core.FileRead(x.agent, x.at.Look, f.d.path)
				if err != nil {
					f.problem = code.Text(err.Error())
				} else {
					f.read, f.text, f.stat = true, got.Content, got.Stat
				}
			}
			out = append(out, f)
		}
		return out, nil
	}, func(all []found, _ error) {
		x.checking = false
		for _, f := range all {
			if d := f.d; slices.Contains(x.docs.Peek(), d) && !d.saving.Peek() && d.base == f.base {
				d.found(f)
			}
		}
		if x.checkAgain {
			x.checkAgain = false
			x.check()
		}
	})
}

func (d *doc) found(f found) {
	b := d.st.Buffer
	d.gone.Set(!f.stat.Exists)
	switch {
	case !f.stat.Exists:
		d.agree() // there's no other text any more
		d.problem.Set("")
	case f.problem != "":
		d.stat = f.stat
		d.problem.Set(f.problem)
		d.agree()
	case !f.read: // as last seen
	case d.from == "" && f.text == d.disk || d.from == recovery.Hash(f.text): // touched, or changed back
		d.disk, d.base, d.from = f.text, f.stat, ""
		d.problem.Set("")
		d.agree()
	case !b.Modified():
		d.put(f.text)
		d.saved(b.Snapshot(), f.text, f.stat)
		d.look()
	case raw(b.Snapshot()) == f.text: // the same change as the user's
		d.saved(b.Snapshot(), f.text, f.stat)
		d.look()
	default:
		d.problem.Set("")
		d.clashes(f)
	}
}

func (d *doc) clashes(f found) {
	c := &clash{theirs: f.text, stat: f.stat, mine: d.st.Buffer.Snapshot()}
	if old := d.clash.Peek(); old != nil { // what the user merged stays
		c.mine, c.merge = old.mine, old.merge
		c.merge.Old.Reset(f.text)
		c.merge.Refresh()
	} else {
		m := code.NewDiff(d.x.a.Keys, d.path, f.text, "", d.x.a.Dark.Peek())
		m.Font = code.FontAt(d.x.a.TermSize.Peek())
		m.New, m.Editable, m.HunkActions = d.st.Buffer, true, true
		m.RenderHunkActions = takeTheirs
		c.merge = m
		d.takeKeys()
	}
	d.clash.Set(c)
}

// close closes a file, asking first when it isn't saved.
func (x *session) close(d *doc) {
	if !d.dirty.Peek() {
		x.drop(d)
		return
	}
	x.a.Confirm(app.Confirm{Title: "Close " + code.Short(path.Base(d.path)) + " without saving?",
		Body:   "Your changes to " + code.Short(d.path) + " aren't saved, and closing it forgets them.",
		Action: "Discard changes", Danger: true, Run: func() { x.drop(d) }})
}

func (x *session) drop(d *doc) {
	ds, i := x.docs.Peek(), slices.Index(x.docs.Peek(), d)
	if i < 0 {
		return
	}
	at := x.active.Peek()
	if at > i || at == i && i == len(ds)-1 {
		at--
	}
	x.docs.Set(slices.Delete(slices.Clone(ds), i, i+1))
	x.active.Set(max(0, at))
	x.count()
	d.copy.Drop()
	x.later(x.focus)
}
