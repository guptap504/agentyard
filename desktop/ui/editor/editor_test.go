package editor_test

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/vcs"
)

// open is an app with web's editor on screen, and files open in it.
func open(t *testing.T, o uitest.Options, files ...string) *uitest.Rig {
	t.Helper()
	r := uitest.New(t, o)
	r.App.ShowPane("web", app.Editor)
	r.Until("the files", func() bool { return r.HasText("README.md") })
	for _, f := range files {
		show(r, f)
	}
	return r
}

// calm is the sample without tasks that wait for the user: their toasts float
// over the code.
func calm() *coretest.Mesh {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	return m
}

// show opens a file through the tree.
func show(r *uitest.Rig, file string) {
	r.T.Helper()
	parts := strings.Split(file, "/")
	for i, p := range parts {
		if i == len(parts)-1 || !r.HasExactText(parts[i+1]) {
			click(r, p)
		}
	}
}

// click clicks a row of the tree: a tab, or the line under the tabs, may have
// the same label.
func click(r *uitest.Rig, name string) {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleTreeItem, name)
	if !ok {
		r.T.Fatalf("no %s in the tree: %s", name, strings.Join(r.Texts(), " | "))
	}
	r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2})
	r.Settle()
}

func disk(r *uitest.Rig, agent, file string) (text string) {
	r.Daemon.Update(func(m *coretest.Mesh) { text = m.Files[agent][file] })
	return text
}

func write(r *uitest.Rig, file, text string) {
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][file] = text })
	r.Sys.FolderChanged()
	r.Settle()
}

func save(r *uitest.Rig) { r.Key(ui.Cmd, ui.KeyS); r.Settle() }

// reads says whether do has the app read the project.
func reads(r *uitest.Rig, do func()) bool {
	r.T.Helper()
	var free []func()
	for _, m := range []string{"GitStatus", "FileStat", "FileList"} {
		free = append(free, r.Daemon.Hold(m))
	}
	do()
	time.Sleep(20 * time.Millisecond)
	r.App.Drain()
	r.Frame()
	got := r.App.Pending() > 0
	for _, f := range free {
		f()
	}
	r.Settle()
	return got
}

func answer(r *uitest.Rig, i int) *[]native.Question {
	var asked []native.Question
	r.Sys.Answer = func(q native.Question) int { asked = append(asked, q); return i }
	return &asked
}

func TestOpenEditSave(t *testing.T) {
	r := open(t, uitest.Options{})
	r.Has("Open a file from the folder on the right.", "No file open", "src", ".github", "package.json", "Find and replace")
	r.Shots("editor-empty")
	click(r, "src")
	r.Has("App.tsx", "main.tsx", "login")
	click(r, "App.tsx")
	r.Has("src/App.tsx", "TSX", "Ln 1, Col 1", "saved")
	r.Type("// hi\n")
	r.Settle()
	r.Has("unsaved", "Ln 2, Col 1")
	if n := r.App.PeekTabs("web").Unsaved; n != 1 {
		t.Errorf("%d unsaved", n)
	}
	r.Shots("editor-unsaved")
	save(r)
	r.Hasnt("unsaved")
	if got := disk(r, "web", "src/App.tsx"); !strings.HasPrefix(got, "// hi\nexport") {
		t.Errorf("saved %q", got)
	}
	// Undone back past the save it's unsaved again.
	r.Key(ui.Cmd, ui.KeyZ)
	r.Settle()
	r.Has("unsaved")
}

// Other tabs and agents keep the files, and so does a window made anew.
func TestFilesStay(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	r.Go("api")
	r.App.ShowPane("api", app.Editor)
	r.Settle()
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Has("unsaved", "README.md")
	other := ui.NewTester(r.Shell.View, 1320, 840)
	defer other.Close()
	other.Frame()
	if !other.HasText("unsaved") || !other.HasText("README.md") {
		t.Errorf("the new window shows %q", other.Texts())
	}
}

func TestReload(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	if runtime.GOOS == "darwin" { // to the end
		r.Key(ui.Cmd, ui.KeyDown)
	} else {
		r.Key(ui.Ctrl, ui.KeyEnd)
	}
	r.Settle()
	write(r, "README.md", "# a longer title\n\nThe front end.\n\n- `npm run dev` starts it\n")
	r.Hasnt("unsaved", "changed on disk")
	r.Has("Ln 6, Col 1") // the caret stays at its text
	r.Type("end")
	save(r)
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "# a longer title\n") || !strings.HasSuffix(got, "it\nend") {
		t.Errorf("saved %q", got)
	}
	// Deleted, and saved again.
	r.Daemon.Update(func(m *coretest.Mesh) { delete(m.Files["web"], "README.md") })
	r.Sys.FolderChanged()
	r.Settle()
	r.Has("README.md was deleted on disk. Saving writes it again.")
	r.Hasnt("saved")
	r.Shots("editor-deleted")
	save(r)
	r.Hasnt("was deleted on disk")
	if disk(r, "web", "README.md") == "" {
		t.Error("it wasn't written again")
	}
	// It can't be read any more.
	r.Daemon.Fail("FileRead", errors.New("README.md is a binary file"))
	write(r, "README.md", "\x00")
	r.Has("On disk, README.md is a binary file. What's here is how it was.")
	r.Shots("editor-problem")
}

func TestLineEndings(t *testing.T) {
	text := "one\r\ntwo\nthree\r\n\ufefffour\r\n"
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["mixed.txt"] = text })
	}}, "mixed.txt")
	r.Type("x")
	save(r)
	if got := disk(r, "web", "mixed.txt"); got != "x"+text {
		t.Errorf("saved %q", got)
	}
	// Only the line endings changed on disk: a save keeps the new ones.
	write(r, "mixed.txt", "one\ntwo\nthree\nfour\n")
	r.Type("y")
	save(r)
	if got := disk(r, "web", "mixed.txt"); strings.Contains(got, "\r") || !strings.Contains(got, "y") {
		t.Errorf("saved %q", got)
	}
}

func clash(t *testing.T) *uitest.Rig {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	write(r, "README.md", "# theirs\n\nThe front end.\n\n- `npm run dev` starts it\n")
	r.Has("README.md changed on disk while you were editing it.", "theirs: on disk now", "yours: what you'll save", "changed on disk too")
	return r
}

func TestClash(t *testing.T) {
	r := clash(t)
	r.Shots("editor-clash")
	r.Click("Keep theirs")
	r.Hasnt("changed on disk", "unsaved")
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "# theirs") {
		t.Errorf("on disk: %q", got)
	}
	r.Key(ui.Cmd, ui.KeyZ) // yours can still be had back
	r.Settle()
	r.Has("unsaved")

	r = clash(t)
	r.Click("Keep yours")
	r.Hasnt("changed on disk", "unsaved")
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "mine # web") {
		t.Errorf("on disk: %q", got)
	}

	r = clash(t)
	r.Click("Take theirs")
	r.Has("changed on disk too")
	r.Click("Save the merge")
	r.Hasnt("changed on disk", "unsaved")
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "# theirs") {
		t.Errorf("on disk: %q", got)
	}

	// It changes again while the user merges: nothing is written over it.
	r = clash(t)
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["README.md"] = "# theirs again\n" })
	r.Click("Save the merge")
	r.Has("changed on disk too", "Here's what it is now.")
	if got := disk(r, "web", "README.md"); got != "# theirs again\n" {
		t.Errorf("on disk: %q", got)
	}
}

func TestSaveFails(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	r.Daemon.Fail("FileWrite", errors.New("the disk is full"))
	save(r)
	r.Has("README.md wasn't saved", "the disk is full", "unsaved")
}

func TestClosingAsks(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md", "package.json")
	r.Press(keys.CloseWindow) // package.json, unchanged
	r.Hasnt("JSON")
	r.Type("mine ")
	asked := answer(r, 1)
	r.Press(keys.CloseWindow)
	r.Has("unsaved")
	r.App.CloseTab("web", app.Tab{Pane: app.Editor})
	r.Settle()
	if !slices.Contains(r.App.PeekTabs("web").Panes, app.Editor) {
		t.Fatal("the tab closed though the user said no")
	}
	if !r.App.MayQuit(func() { t.Error("it quits") }) {
		r.Settle()
	} else {
		t.Error("it may quit")
	}
	var got []string
	for _, q := range *asked {
		got = append(got, q.Message+" | "+q.Detail)
	}
	want := []string{"Close README.md without saving? | Your changes to README.md aren't saved, and closing it forgets them.",
		"Close the editor without saving README.md? | Your changes to README.md aren't saved, and closing the editor forgets them.",
		"Quit without saving README.md (web)? | Your changes to README.md (web) aren't saved, and quitting forgets them."}
	if !slices.Equal(got, want) {
		t.Errorf("asked %q", got)
	}
	answer(r, 0)
	quit := 0
	var again func()
	again = func() {
		if !r.App.MayQuit(again) {
			t.Error("it asks twice")
		}
		quit++
	}
	if r.App.MayQuit(again) {
		t.Error("it may quit without asking")
	}
	r.Settle()
	if quit != 1 {
		t.Errorf("quit %d times", quit)
	}
	r.App.CloseTab("web", app.Tab{Pane: app.Editor})
	r.Settle()
	if o := r.App.PeekTabs("web"); slices.Contains(o.Panes, app.Editor) || o.Unsaved != 0 || len(r.App.Unsaved("web")) != 0 {
		t.Errorf("after closing: %+v", o)
	}
	if !r.App.MayQuit(nil) {
		t.Error("nothing is unsaved, and it asks")
	}
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Has("No file open")
}

// An agent removed elsewhere takes no unsaved text with it.
func TestAgentRemoved(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Cards = m.Snap.Cards[1:] })
	r.Refresh()
	if r.App.PeekAgent("web") != nil {
		t.Skip("web isn't the first card")
	}
	if got := r.App.Unsaved("web"); len(got) != 1 {
		t.Errorf("unsaved: %q", got)
	}
}

// Removing an agent says which of its files aren't saved; only a removal the
// user agreed to forgets them.
func TestRemovingAsks(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	remove := func() {
		r.Choose("web", "Remove from agentyard…")
		r.Settle()
	}
	remove()
	r.Has("Your changes to README.md aren't saved, and removing it forgets them.", "Discard and remove")
	r.Click("Cancel")
	if len(r.App.Unsaved("web")) != 1 {
		t.Error("a removal that wasn't agreed to forgot the text")
	}
	remove()
	r.Click("Discard and remove")
	r.Called("Remove web")
	r.Until("the text to go", func() bool { return len(r.App.Unsaved("web")) == 0 && r.App.MayQuit(nil) })
}

// The project is watched only while the tab shows.
func TestWatchesWhileShown(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	if !reads(r, r.Sys.FolderChanged) {
		t.Error("a change in the folder isn't looked at")
	}
	r.App.ShowTab("web", app.Tab{ID: "w-web", Window: &r.App.PeekTabs("web").Windows[0]})
	r.Settle()
	if reads(r, r.Sys.FolderChanged) {
		t.Error("the hidden editor still reads")
	}
	// A file changed while it was away is there as it comes back.
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["new.txt"] = "x" })
	r.App.ShowPane("web", app.Editor)
	r.Until("the new file", func() bool { return r.HasText("new.txt") })
}

func TestRefused(t *testing.T) {
	r := open(t, uitest.Options{})
	r.Daemon.Fail("FileRead", errors.New("logo.png is a binary file"))
	click(r, "package.json")
	r.Has("Not opened", "logo.png is a binary file")
	r.Shots("editor-refused")
	r.Daemon.Fail("FileRead", nil)
	click(r, "README.md")
	r.Hasnt("Not opened")
}

// Names and texts that try to look like something else.
func TestHostile(t *testing.T) {
	name := "gpj\u202etxt.exe\nREADME"
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Files["web"][name] = "if admin\u202e\u2066 { \x1b[2J\n" + strings.Repeat("x", 300_000) + "\n"
			g := m.Git["web"]
			g.Files = append(g.Files, vcs.File{Path: name, Index: " ", Work: "?"})
			m.Git["web"] = g
		})
	}})
	shown := "gpj[U+202E]txt.exe[U+000A]README"
	click(r, shown)
	r.Has("hidden characters: 3")
	r.Shots("editor-hostile")
	r.Type("y")
	asked := answer(r, 1)
	r.Press(keys.CloseWindow)
	if q := (*asked)[0]; q.Message != "Close "+shown+" without saving?" {
		t.Errorf("asked %q", q.Message)
	}
	save(r)
	if got := disk(r, "web", name); !strings.HasPrefix(got, "yif admin\u202e\u2066 { \x1b[2J\n") {
		t.Errorf("saved %.40q", got)
	}
	r.Click("Changes")
	r.Has(shown)
	for _, x := range r.Texts() {
		if strings.ContainsAny(x, "\u202e\x1b") {
			t.Errorf("shown as it is: %q", x)
		}
	}
}

func TestPreview(t *testing.T) {
	r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Files["web"]["README.md"] = "# Title\n\nSome *words*, [a site](https://example.com/x), [a file](file:///etc/passwd).\n\n![pic](https://example.com/t.png)\n\n```go\nfunc a() {}\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n"
		})
	}}, "README.md")
	r.Click("Preview")
	r.Has("Title", "Edit")
	r.Shots("editor-preview")
	link(r, "a site")
	if got := r.Sys.Opened(); !slices.Equal(got, []string{"https://example.com/x"}) {
		t.Errorf("opened %q", got)
	}
	link(r, "a file")
	if got := r.Sys.Opened(); len(got) != 1 {
		t.Errorf("opened %q", got)
	}

	// A right click on one that's a page's.
	menu := func(text string) []string {
		t.Helper()
		at, ok := r.Find(text)
		if !ok {
			t.Fatalf("no %q", text)
		}
		r.RightClickAt(at.Center())
		r.Settle()
		var out []string
		for _, p := range r.MenuPaths() {
			out = append(out, strings.Join(p, " › "))
		}
		return out
	}
	want := []string{"Open in your browser", app.BrowseLabel, "Copy the link"}
	if got := menu("a site"); !slices.Equal(got, want) {
		t.Errorf("menu %q, want %q", got, want)
	}
	if err := r.ChooseMenuItem("Copy the link"); err != nil || r.Clipboard() != "https://example.com/x" {
		t.Errorf("copied %q, %v", r.Clipboard(), err)
	}
	if got := menu("a file"); slices.Contains(got, want[0]) || slices.Contains(got, want[1]) {
		t.Errorf("a file's menu %q", got)
	}
	menu("a site")
	if err := r.ChooseMenuItem(app.BrowseLabel); err != nil {
		t.Fatal(err)
	}
	r.Settle()
	if x := r.App.OpenPage.Peek(); r.App.PeekTabs("web").Pane != app.Browser || x != nil && (x.Agent != "web" || x.URL != "https://example.com/x") {
		t.Errorf("%+v in %v", x, r.App.PeekTabs("web").Pane)
	}
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Edit")
	r.Has("Ln 1, Col 1")
}

// A page's paths are as of its own folder.
func TestPreviewPaths(t *testing.T) {
	for name, want := range map[string]string{"a page": "Close docs/my plan.md", "guide.ts:2": "Ln 2, Col 1"} {
		r := open(t, uitest.Options{Before: func(r *uitest.Rig) {
			r.Daemon.Update(func(m *coretest.Mesh) {
				m.Files["web"]["help/start.md"] = "See [a page](../docs/my%20plan.md#goals) and `guide.ts:2`.\n"
				m.Files["web"]["docs/my plan.md"] = "the plan's text\n"
				m.Files["web"]["help/guide.ts"] = "one\ntwo\n"
			})
		}})
		r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "help/start.md"})
		r.Settle()
		r.Click("Preview")
		r.Settle()
		link(r, name)
		r.Has(want)
	}
}

// link clicks a link of a page.
func link(r *uitest.Rig, name string) {
	r.T.Helper()
	a, ok := r.AccessByRole(ui.RoleLink, name)
	if !ok {
		r.T.Fatalf("no link %q", name)
	}
	r.ClickAt(ui.Point{X: a.Bounds.X + a.Bounds.W/2, Y: a.Bounds.Y + a.Bounds.H/2})
	r.Settle()
}

func TestFind(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.App.Do(keys.Find) // the app's key off macOS; there the editor's own
	r.Settle()
	r.Has("Replace All")
	r.Type("front")
	r.Settle()
	r.Hasnt("unsaved")
	r.Shots("editor-find")
}

func TestMenuAndWrap(t *testing.T) {
	r := open(t, uitest.Options{StateDir: t.TempDir()}, "src/App.tsx")
	pick := func(item ...string) {
		t.Helper()
		r.Click("Editor commands")
		if err := r.ChooseMenuItem(item...); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	pick("Edit", "Comment the line")
	r.Has("unsaved")
	pick("Save")
	if got := disk(r, "web", "src/App.tsx"); !strings.HasPrefix(got, "// export") {
		t.Errorf("saved %q", got)
	}
	pick("Wrap long lines")
	pick("Lines", "Copy the line down")
	pick("All keyboard shortcuts")
	if !r.App.Shortcuts.Peek() {
		t.Error("no shortcuts")
	}
}

func TestIdle(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Advance(2 * time.Second)
	r.Settle()
	if reads(r, func() { r.Advance(5 * time.Second) }) {
		t.Error("it reads with nothing happening")
	}
}

// A path clicked in a terminal opens at its line, in the project only.
func TestOpenFileAtALine(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.Files["web"]["src/long.md"] = strings.Repeat("a line\n", 500)
		})
	}})
	ask := func(p string, line int) {
		t.Helper()
		r.App.ShowPane("web", app.Editor) // as App.openPath does
		r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: p, Line: line})
		r.Settle()
		if r.App.OpenFile.Peek() != nil {
			t.Error("the request wasn't taken")
		}
	}
	ask("./src/long.md", 300)
	r.Has("Ln 300, Col 1")
	r.Shots("editor-at-line")
	r.Click("Changes")
	r.Click("src/App.tsx, modified")
	ask("src/long.md", 7) // open already, under a diff
	r.Has("Ln 7, Col 1")
	r.Hasnt("unstaged change")
	ask("src/long.md", 99999)
	r.Has("Ln 501, Col 1")
	ask("src/long.md", 0) // stays where it was
	r.Has("Ln 501, Col 1")
	for _, p := range []string{"../../etc/passwd", "/etc/passwd", "no/such.go", "src", "", "a\u202eb.go"} {
		ask(p, 3)
		r.Has("Not opened")
		r.Hasnt("Ln 501, Col 1")
	}
	r.Has("[U+202E]")
	// One for another agent isn't this editor's.
	r.App.OpenFile.Set(&app.OpenFile{Agent: "docs", Path: "README.md"})
	r.Settle()
	if r.App.OpenFile.Peek() == nil {
		t.Error("another agent's request was taken")
	}
}

// The pane reads its files once the daemon is there, with nothing changed.
func TestDaemonComesUp(t *testing.T) {
	r := uitest.New(t, uitest.Options{Before: func(r *uitest.Rig) {
		r.Daemon.Fail("FileList", errors.New("the daemon isn't running"))
		r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon = nil })
	}})
	r.App.ShowPane("web", app.Editor)
	r.Until("why", func() bool { return r.HasText("the daemon isn't running") })
	r.Daemon.Fail("FileList", nil)
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Daemon = &control.DaemonInfo{PID: 1} })
	r.Refresh()
	r.Until("the files", func() bool { return r.HasText("README.md") })
}

// The tree goes by keyboard alone: into a folder, onto a file, open.
func TestTreeByKeyboard(t *testing.T) {
	r := open(t, uitest.Options{})
	for _, k := range []ui.Key{ui.KeyHome, ui.KeyDown, ui.KeyDown, ui.KeyDown, ui.KeyDown, ui.KeyRight} { // src
		r.Key(0, k)
		r.Settle()
	}
	r.Has("App.tsx")
	r.Key(0, ui.KeyEnd)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("package.json", "Ln 1, Col 1")
}

// A listing that names a folder's folder itself, or its parent, as a broken
// or a hostile machine's may, isn't walked without end.
func TestListingInItself(t *testing.T) {
	m := coretest.Sample()
	for _, p := range []string{"src//a", "src/../b", "src/./c"} {
		m.Files["web"][p] = "x"
	}
	r := open(t, uitest.Options{Mesh: m})
	r.Click("src")
	r.Settle()
	r.Has("App.tsx")
}

// ⌘S while a save is under way saves what was typed since, once that's done.
func TestSaveDuringASave(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("one ")
	free := r.Daemon.Hold("FileWrite")
	r.Key(ui.Cmd, ui.KeyS)
	r.Frame()
	r.Type("two ")
	r.Key(ui.Cmd, ui.KeyS)
	r.Frame()
	free()
	r.Settle()
	r.Hasnt("unsaved")
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "one two ") {
		t.Errorf("on disk: %q", got)
	}
}

// Taking a text whose lines end otherwise keeps yours to undo to.
func TestKeepTheirsWithOtherLineEnds(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	r.Type("mine ")
	write(r, "README.md", "# theirs\r\n\r\nmore\r\n")
	r.Click("Keep theirs")
	r.Hasnt("unsaved")
	r.Key(ui.Cmd, ui.KeyZ)
	r.Settle()
	save(r)
	if got := disk(r, "web", "README.md"); !strings.HasPrefix(got, "mine # web") {
		t.Errorf("undone and saved: %q", got)
	}
}

// The merge's place taken by the file's own editor, the keyboard is there.
func TestDeletedDuringAMerge(t *testing.T) {
	r := clash(t)
	r.Daemon.Update(func(m *coretest.Mesh) { delete(m.Files["web"], "README.md") })
	r.Sys.FolderChanged()
	r.Settle()
	r.Has("README.md was deleted on disk")
	r.Type("more ")
	save(r)
	if got := disk(r, "web", "README.md"); !strings.Contains(got, "mine ") || !strings.Contains(got, "more ") {
		t.Errorf("on disk: %q", got)
	}
}

// Changes on disk above and below the caret leave it on its line.
func TestCaretStaysAsTheFileChanges(t *testing.T) {
	r := open(t, uitest.Options{}, "README.md")
	write(r, "README.md", "1\n2\n3\n4\n5\n")
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "README.md", Line: 3})
	r.Settle()
	r.Has("Ln 3, Col 1")
	write(r, "README.md", "0\n1\n2\n3\n4\nfive\n")
	r.Has("Ln 4, Col 1")
}
