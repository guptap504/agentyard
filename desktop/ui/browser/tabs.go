package browser

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// tabs is an agent's: they stay while its pane is closed, and the app too.
// All of it is the main thread's.
type tabs struct {
	b     *browser
	agent string

	all     *ui.Signal[[]*tab] // in their order, those in folders among the others
	folders *ui.Signal[[]*folder]
	shown   *ui.Signal[*tab]
	hidden  *ui.Signal[bool]    // the list of them
	width   *ui.Signal[float32] // of it
	closed  []closedTab         // the last one last, to open again

	search *ui.Signal[string]
	at     *ui.Signal[rowKey] // the row the keys are on
	over   *ui.Signal[spot]   // where what's dragged would go

	finding *ui.Signal[bool] // the find bar shows
	find    *ui.Signal[string]
	found   *ui.Signal[app.TermFind]
	again   *ui.Signal[int] // ⌘F with the bar there already
	link    *ui.Signal[string]
	downs   *ui.Signal[bool] // the downloads show

	take    *ui.Signal[place] // what's to have the keyboard next
	version int               // of its file
	due     bool              // it's to be written soon

	mine *folder // of the agent's own tabs, while it has some (agent.go)
	last *tab    // the one of them it used last
}

// tab is one: a page, loaded or not.
type tab struct {
	id     int
	s      *tabs
	folder *ui.Signal[*folder] // nil outside of them
	from   *tab                // the one that opened it
	proxy  string              // of the agent's own, what it goes through; "" is the user's
	// at is what's known of the page, loaded or not; URL is "" for an empty
	// tab.
	at   *ui.Signal[app.PageState]
	icon *ui.Signal[*ui.Bitmap]
	png  []byte
	live *ui.Signal[*page]
	gone *ui.Signal[string] // why the page on screen ended
	zoom *ui.Signal[float64]
	asks *ui.Signal[bool] // its page waits for an answer

	// For the history (history.go):
	noted app.PageState // the last that's in it, its address and title
	typed bool          // the user typed the address it's on its way to
	went  bool          // it loaded something since
}

type folder struct {
	id   int
	name *ui.Signal[string]
	open *ui.Signal[bool]
}

// closedTab is one that can be opened again, at its place.
type closedTab struct {
	at     app.PageState
	png    []byte
	folder *folder
	place  int
}

const (
	minWidth, usualWidth, maxWidth = 180, 240, 520
	maxClosed                      = 50
)

func newTabs(b *browser, agent string) *tabs {
	s := &tabs{b: b, agent: agent,
		search: ui.NewSignal(""), over: ui.NewSignal(spot{}),
		finding: ui.NewSignal(false), find: ui.NewSignal(""), found: ui.NewSignal(app.TermFind{}), again: ui.NewSignal(0), link: ui.NewSignal(""), downs: ui.NewSignal(false),
		take: ui.NewSignal(nowhere),
	}
	s.read(b.files.read(agent)) // makes the others, as they're to be: a view may be on its way, where none may change
	return s
}

func (s *tabs) newTab(at app.PageState, f *folder) *tab {
	s.b.ids++
	return &tab{id: s.b.ids, s: s, folder: ui.NewSignal(f), at: ui.NewSignal(at), icon: ui.NewSignal[*ui.Bitmap](nil),
		live: ui.NewSignal[*page](nil), gone: ui.NewSignal(""), zoom: ui.NewSignal(1.0), asks: ui.NewSignal(false)}
}

func (s *tabs) newFolder(name string, open bool) *folder {
	s.b.ids++
	return &folder{id: s.b.ids, name: ui.NewSignal(folderName(name)), open: ui.NewSignal(open)}
}

// folderName is one that can be read, of a sensible length.
func folderName(name string) string {
	return cmp.Or(cut(strings.Join(strings.Fields(kit.Calm(name)), " "), 80), "New folder")
}

func cut(text string, n int) string {
	if len(text) > 4*n { // whatever its letters are, there are more than enough
		text = strings.ToValidUTF8(text[:4*n], "")
	}
	if r := []rune(text); len(r) > n {
		return string(r[:n]) + "…"
	}
	return text
}

// title is a page's, on one line.
func title(st app.PageState) string {
	if t := strings.Join(strings.Fields(st.Title), " "); t != "" {
		return t
	}
	if st.URL == "" {
		return "New tab"
	}
	return cut(short(st.URL), 300)
}

// name is the tab's now. It follows it.
func (t *tab) name() string { return title(t.at.Get()) }
func (t *tab) empty() bool  { return t.at.Peek().URL == "" }
func (t *tab) picture(png []byte) {
	t.png = nil
	if len(png) == 0 {
		t.icon.Set(nil)
		return
	}
	bmp, err := ui.DecodeBitmapScaled(png, 32)
	if err != nil {
		return
	}
	t.icon.Set(bmp)
	if len(png) <= maxIcon {
		t.png = png
	}
}

// ---- the file

func (s *tabs) read(v saved) {
	var folders []*folder
	for _, f := range v.Folders {
		folders = append(folders, s.newFolder(f.Name, !f.Closed))
	}
	pictures := map[string]*ui.Bitmap{}
	var all []*tab
	var shown *tab
	for i, x := range v.Tabs {
		if !web(x.URL) || len(x.URL) > maxURL {
			continue
		}
		var f *folder
		if x.Folder > 0 && x.Folder <= len(folders) {
			f = folders[x.Folder-1]
		}
		t := s.newTab(app.PageState{URL: x.URL, Title: calm(x.Title)}, f)
		t.noted = t.at.Peek()
		if png := v.Icons[x.Icon]; x.Icon != "" && len(png) > 0 && len(png) <= maxIcon {
			if _, ok := pictures[x.Icon]; !ok {
				pictures[x.Icon], _ = ui.DecodeBitmapScaled(png, 32)
			}
			if pictures[x.Icon] != nil {
				t.icon = ui.NewSignal(pictures[x.Icon])
				t.png = png
			}
		}
		all = append(all, t)
		if i == v.Shown {
			shown = t
		}
	}
	at, width := rowKey{}, float32(usualWidth)
	if shown != nil {
		at.tab = shown.id
	}
	if v.Width > 0 {
		width = min(maxWidth, max(minWidth, v.Width))
	}
	s.all, s.folders = ui.NewSignalFunc(all, nil), ui.NewSignalFunc(folders, nil)
	s.shown, s.at, s.hidden, s.width = ui.NewSignal(shown), ui.NewSignal(at), ui.NewSignal(v.Hidden), ui.NewSignal(width)
}

func calm(title string) string { return cut(kit.Calm(title), 300) }

// saved is what its file is to have; false when there's nothing to keep.
func (s *tabs) saved() (saved, bool) {
	v := saved{Agent: s.agent, Tabs: []savedTab{}, Icons: map[string][]byte{}, Shown: -1, Hidden: s.hidden.Peek(), Width: s.width.Peek()}
	folders := slices.DeleteFunc(slices.Clone(s.folders.Peek()), func(f *folder) bool { return f == s.mine })
	for _, f := range folders {
		v.Folders = append(v.Folders, savedFolder{Name: f.name.Peek(), Closed: !f.open.Peek()})
	}
	for _, t := range s.all.Peek() {
		at := t.at.Peek()
		if t.proxy != "" || !web(at.URL) || len(at.URL) > maxURL {
			continue
		}
		x := savedTab{URL: at.URL, Title: at.Title, Folder: slices.Index(folders, t.folder.Peek()) + 1}
		if t.png != nil {
			h := sha256.Sum256(t.png)
			x.Icon = hex.EncodeToString(h[:8])
			v.Icons[x.Icon] = t.png
		}
		if t == s.shown.Peek() {
			v.Shown = len(v.Tabs)
		}
		v.Tabs = append(v.Tabs, x)
	}
	return v, len(v.Tabs) > 0 || len(v.Folders) > 0 || v.Hidden || v.Width != usualWidth
}

// ---- the rows of the list

type rowKey struct{ folder, tab int }

// row is a folder or a tab.
type row struct {
	f *folder
	t *tab
}

func (r row) key() rowKey {
	if r.f != nil {
		return rowKey{folder: r.f.id}
	}
	return rowKey{tab: r.t.id}
}

// rows are the folders, each with its tabs while it's open, and then the
// tabs in none; or what a search finds, in every folder. It follows them.
func (s *tabs) rows() []row {
	all, folders := s.all.Get(), s.folders.Get()
	words := strings.Fields(strings.ToLower(s.search.Get()))
	in := map[*folder][]*tab{}
	for _, t := range all {
		f := t.folder.Get()
		in[f] = append(in[f], t)
	}
	var out []row
	add := func(f *folder, open bool) {
		for _, t := range in[f] {
			if len(words) > 0 {
				at := t.at.Get()
				text := title(at) + " " + at.URL
				if f != nil {
					text += " " + f.name.Get()
				}
				text = strings.ToLower(text)
				if !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(text, w) }) {
					out = append(out, row{t: t})
				}
			} else if open {
				out = append(out, row{t: t})
			}
		}
	}
	for _, f := range folders {
		open := f.open.Get()
		if len(words) == 0 {
			out = append(out, row{f: f})
		}
		add(f, open)
	}
	add(nil, true)
	return out
}

// inOrder are the tabs as the list has them, without those in closed folders
// unless closed. It ignores a search.
func (s *tabs) inOrder(closed bool) []*tab {
	var out []*tab
	for _, f := range append(slices.Clone(s.folders.Peek()), nil) {
		if f == nil || closed || f.open.Peek() {
			for _, t := range s.all.Peek() {
				if t.folder.Peek() == f {
					out = append(out, t)
				}
			}
		}
	}
	return out
}

func (s *tabs) count(f *folder) (n int) {
	for _, t := range s.all.Get() {
		if t.folder.Get() == f {
			n++
		}
	}
	return n
}

// ---- what's done to them

// open opens an address in a new tab, at the end or in a folder; "" makes an
// empty one. An empty tab that's there already is taken: one is enough.
func (s *tabs) open(url string, f *folder) {
	for _, t := range s.all.Peek() {
		if t.empty() && t.live.Peek() == nil && t.folder.Peek() == f && (url == "" || t == s.shown.Peek()) {
			if s.show(t); url != "" {
				s.goTo(url)
			}
			return
		}
	}
	t := s.newTab(app.PageState{URL: url}, f)
	s.all.Set(append(slices.Clone(s.all.Peek()), t))
	s.show(t)
}

// insert puts a tab after the one that opened it, and after the others that
// one opened.
func (s *tabs) insert(t, from *tab) {
	all := slices.Clone(s.all.Peek())
	i := slices.Index(all, from) + 1
	if i == 0 {
		i = len(all)
	}
	for i < len(all) && all[i].from == from && from != nil {
		i++
	}
	t.from = from
	s.all.Set(slices.Insert(all, i, t))
}

// show puts a tab on screen, and loads its page if it isn't.
func (s *tabs) show(t *tab) {
	if t != s.shown.Peek() {
		s.stopFind()
		s.link.Set("")
		s.shown.Set(t)
	}
	if t != nil {
		if f := t.folder.Peek(); f != nil {
			f.open.Set(true)
		}
		s.at.Set(rowKey{tab: t.id})
	}
	s.save()
	s.b.update()
}

// choose shows a tab and gives its page the keyboard.
func (s *tabs) choose(t *tab) {
	s.show(t)
	s.focus(toPage)
}

// step goes to the next (1) or previous (-1) tab, round.
func (s *tabs) step(by int) {
	list := s.inOrder(false)
	if len(list) == 0 {
		return
	}
	i := slices.Index(list, s.shown.Peek())
	if i < 0 && by < 0 {
		i = 0
	}
	s.choose(list[(i+by+len(list))%len(list)])
}

// close closes tabs, each of which can be opened again.
func (s *tabs) close(ts ...*tab) {
	if len(ts) == 0 {
		return
	}
	was := s.shown.Peek()
	next := was
	if slices.Contains(ts, was) {
		next = s.after(was, ts)
	}
	all := s.all.Peek()
	for _, t := range ts {
		if i := slices.Index(all, t); i >= 0 && !t.empty() && t.proxy == "" {
			at := t.at.Peek()
			s.closed = append(s.closed, closedTab{app.PageState{URL: at.URL, Title: at.Title}, t.png, t.folder.Peek(), i})
		}
		s.b.free(t)
	}
	s.closed = s.closed[max(0, len(s.closed)-maxClosed):]
	all = slices.DeleteFunc(slices.Clone(all), func(t *tab) bool { return slices.Contains(ts, t) })
	for _, t := range all {
		if slices.Contains(ts, t.from) {
			t.from = nil
		}
	}
	s.all.Set(all)
	s.noOwn()
	if next != was {
		s.show(next)
		return
	}
	s.save()
	s.b.update()
}

// closeMany closes several, after asking when text typed in one is lost.
func (s *tabs) closeMany(ts []*tab) {
	typed := slices.DeleteFunc(slices.Clone(ts), func(t *tab) bool { return !t.at.Peek().Edited || t.proxy != "" })
	if len(typed) == 0 {
		s.close(ts...)
		return
	}
	s.b.a.Confirm(app.Confirm{Title: "Close " + kit.Plural(len(ts), "tab") + "?", Body: unsent(typed) + ", which is lost.", Action: "Close", Danger: true, Run: func() { s.close(ts...) }})
}

// after is what shows once t closed with the others of gone: the tab that
// opened it, else the next one in the list, else the one before.
func (s *tabs) after(t *tab, gone []*tab) *tab {
	if t.from != nil && !slices.Contains(gone, t.from) {
		return t.from
	}
	for _, list := range [][]*tab{s.inOrder(false), s.inOrder(true)} {
		i := slices.Index(list, t)
		for _, x := range append(slices.Clone(list[i+1:]), reversed(list[:max(i, 0)])...) {
			if x != t && !slices.Contains(gone, x) {
				return x
			}
		}
	}
	return nil
}

func reversed(list []*tab) []*tab {
	out := slices.Clone(list)
	slices.Reverse(out)
	return out
}

// reopen opens the tab closed last again, where it was.
func (s *tabs) reopen() {
	if len(s.closed) == 0 {
		s.b.a.Hint("There's no closed tab to open again", "")
		return
	}
	x := s.closed[len(s.closed)-1]
	s.closed = s.closed[:len(s.closed)-1]
	if !slices.Contains(s.folders.Peek(), x.folder) {
		x.folder = nil
	}
	t := s.newTab(x.at, x.folder)
	t.noted = x.at
	t.picture(x.png)
	all := s.all.Peek()
	s.all.Set(slices.Insert(slices.Clone(all), min(x.place, len(all)), t))
	s.choose(t)
}

// copyOf opens a tab's page in another tab beside it.
func (s *tabs) copyOf(t *tab) {
	at := t.at.Peek()
	n := s.newTab(app.PageState{URL: at.URL, Title: at.Title}, t.folder.Peek())
	n.noted = n.at.Peek()
	n.icon.Set(t.icon.Peek())
	n.png = t.png
	n.zoom.Set(t.zoom.Peek())
	s.insert(n, t)
	n.from = nil
	s.choose(n)
}

// move puts a tab in a folder (nil: in none), before another or at its end.
func (s *tabs) move(t *tab, f *folder, before *tab) {
	if t == before {
		return
	}
	all := slices.DeleteFunc(slices.Clone(s.all.Peek()), func(x *tab) bool { return x == t })
	i := slices.Index(all, before)
	if before == nil || i < 0 {
		i = len(all)
	}
	t.folder.Set(f)
	s.all.Set(slices.Insert(all, i, t))
	s.save()
}

// addFolder makes one, with tabs in it.
func (s *tabs) addFolder(name string, ts ...*tab) *folder {
	f := s.newFolder(name, true)
	s.folders.Set(append(slices.Clone(s.folders.Peek()), f))
	for _, t := range ts {
		s.move(t, f, nil)
	}
	s.at.Set(rowKey{folder: f.id})
	s.save()
	return f
}

func (s *tabs) rename(f *folder, name string) {
	f.name.Set(folderName(name))
	s.save()
}

func (s *tabs) fold(f *folder, open bool) {
	f.open.Set(open)
	s.save()
}

// moveFolder puts a folder before another, or last.
func (s *tabs) moveFolder(f, before *folder) {
	if f == before {
		return
	}
	list := slices.DeleteFunc(slices.Clone(s.folders.Peek()), func(x *folder) bool { return x == f })
	i := slices.Index(list, before)
	if before == nil || i < 0 {
		i = len(list)
	}
	s.folders.Set(slices.Insert(list, i, f))
	s.save()
}

// removeFolder takes a folder away; its tabs stay, in none.
func (s *tabs) removeFolder(f *folder) {
	for _, t := range s.all.Peek() {
		if t.folder.Peek() == f {
			t.folder.Set(nil)
		}
	}
	s.folders.Set(slices.DeleteFunc(slices.Clone(s.folders.Peek()), func(x *folder) bool { return x == f }))
	s.save()
}

func (s *tabs) inFolder(f *folder) []*tab {
	return slices.DeleteFunc(slices.Clone(s.all.Peek()), func(t *tab) bool { return t.folder.Peek() != f })
}

// hide shows or hides the list.
func (s *tabs) hide(on bool) {
	s.hidden.Set(on)
	s.save()
}
