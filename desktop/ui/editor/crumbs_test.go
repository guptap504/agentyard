package editor_test

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

func with(files map[string]string) func(*uitest.Rig) {
	return func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for p, text := range files {
				m.Files["web"][p] = text
			}
		})
	}
}

// goTo opens a file as "go to file" and a path in a terminal do: the tree
// isn't unfolded for it.
func goTo(r *uitest.Rig, file string) {
	r.T.Helper()
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: file})
	r.Until(file+" open", func() bool { _, ok := r.AccessByRole(ui.RoleTextField, file); return ok })
	r.Settle()
}

// Two open files of one name are told apart by their folders, and only while
// both are open.
func TestTabsTellFolders(t *testing.T) {
	r := open(t, uitest.Options{Before: with(map[string]string{"Login.tsx": "export const x = 1\n"})}, "Login.tsx")
	if r.HasExactText("./") || r.HasExactText("src/login") {
		t.Fatal("a file alone is told by its folder")
	}
	goTo(r, "src/login/Login.tsx")
	if !r.HasExactText("./") || !r.HasExactText("src/login") {
		t.Fatalf("two of one name aren't told apart: %q", r.Texts())
	}
	r.Type("x") // unsaved: the dot, and the cross still closes it
	r.Settle()
	r.Has("unsaved")
	answer(r, 0)
	r.Click("Close src/login/Login.tsx")
	r.Settle()
	if r.HasExactText("./") || r.HasExactText("src/login") {
		t.Fatalf("the one left is told by its folder: %q", r.Texts())
	}
}

// The line under the tabs names the folders the file is in: a click on one
// unfolds the tree to it and brings its row into view, however far down.
func TestCrumbs(t *testing.T) {
	files := map[string]string{"zzz/deep/x.go": goFile, "zzz/deep/other.go": "package x\n"}
	for i := range 5000 {
		files[fmt.Sprintf("aaa/f%04d.txt", i)] = "x\n"
	}
	r := open(t, uitest.Options{Before: with(files)}, "src/login/Login.tsx")
	r.Has("Login.css")
	click(r, "src") // folded
	r.Settle()
	if r.HasExactText("Login.css") {
		t.Fatal("src isn't folded")
	}
	r.Click("Show src/login in the files")
	r.Until("the folder unfolded", func() bool { return r.HasExactText("Login.css") })

	goTo(r, "zzz/deep/x.go")
	click(r, "aaa")
	r.Until("5,000 files", func() bool { return r.HasExactText("f0003.txt") })
	if r.HasExactText("other.go") {
		t.Fatal("zzz is unfolded already")
	}
	// The changes' side is in the way: the files come back.
	r.Click("Changes")
	r.Settle()
	r.Click("Show zzz/deep in the files")
	r.Until("the folder in view", func() bool { return r.HasExactText("other.go") })
	if r.HasExactText("f0003.txt") {
		t.Error("the tree didn't scroll to it")
	}
	// Once there, it's let be: the tree scrolls away again.
	tree, _ := r.AccessByRole(ui.RoleTree, "Files")
	for range 40 {
		r.Scroll(ui.Point{X: tree.Bounds.X + tree.Bounds.W/2, Y: tree.Bounds.Y + tree.Bounds.H/2}, 0, -4000)
	}
	r.Settle()
	if !r.HasExactText("f0003.txt") {
		t.Error("the tree is held where the folder is")
	}
}

// A folder that's gone isn't waited for: the tree stays where it is when one
// of its name comes later.
func TestCrumbOfAFolderThatIsGone(t *testing.T) {
	files := map[string]string{"zzz/deep/x.go": goFile}
	for i := range 300 {
		files[fmt.Sprintf("aaa/f%04d.txt", i)] = "x\n"
	}
	r := open(t, uitest.Options{Before: with(files)})
	goTo(r, "zzz/deep/x.go")
	click(r, "aaa")
	r.Until("300 files", func() bool { return r.HasExactText("f0003.txt") })
	r.Daemon.Update(func(m *coretest.Mesh) { delete(m.Files["web"], "zzz/deep/x.go") })
	r.Click("List the folders again")
	r.Settle()
	r.Click("Show zzz/deep in the files")
	r.Settle()
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"]["zzz/deep/x.go"] = goFile })
	r.Click("List the folders again")
	r.Settle()
	r.Click("List the folders again")
	r.Settle()
	if !r.HasExactText("f0003.txt") {
		t.Error("the tree went to a folder that came after it was asked for")
	}
	// And asked for again now that it's there, it's shown.
	r.Click("Show zzz/deep in the files")
	r.Until("the folder in view", func() bool { return !r.HasExactText("f0003.txt") })
}

// What the caret is in follows the caret and the text.
func TestScopeLine(t *testing.T) {
	r := open(t, uitest.Options{Before: with(map[string]string{"weather.py": pyFile, "notes.txt": "def x():\n    y\n"})}, "weather.py")
	in := func() string {
		for _, x := range r.AccessAll() {
			if strings.HasPrefix(x.Name, "In ") {
				return x.Name
			}
		}
		return ""
	}
	if got := in(); got != "" {
		t.Fatalf("the first line is %q", got)
	}
	for range 21 {
		r.Key(0, ui.KeyDown)
	}
	r.Settle()
	if got := in(); got != "In Reading › show" {
		t.Fatalf("line 22 is %q", got)
	}
	r.Key(ui.Cmd, ui.KeyEnd) // the end, on every system
	r.Settle()
	if got := in(); got != "" {
		t.Fatalf("the last line is %q", got)
	}
	r.Type("\ndef last(x):\n    return x")
	r.Settle()
	if got := in(); got != "In last" {
		t.Fatalf("in what was just typed: %q", got)
	}
	show(r, "notes.txt") // no code: nothing to be in
	r.Key(0, ui.KeyDown)
	r.Settle()
	if got := in(); got != "" {
		t.Fatalf("a text's line is %q", got)
	}
}

// The status bar says how the file is indented and how its lines end, and
// Tab indents as it says: for texts that agree with their language, differ
// from it, and only lean.
func TestStatusSays(t *testing.T) {
	texts := map[string]string{
		"a.go": "func a() {\n\tx()\n}\n", "b.go": "func a() {\n  x()\n  y()\n  z()\n}\n",
		"c.go": "func a() {\n\tx()\n  y()\n  z()\n}\n", "d.go": "func a() {\n\tx()\n  y()\n  z()\n  w()\n}\n",
		"e.py": "def a():\n\tx\n", "f.py": "x = 1\n", "g.yaml": "a:\n  b:\n    c: 1\n", "h.txt": "a\n        b\n", "i.js": "function a() {\n  if (b) {\n    c()\n  }\n}\n",
		"j.py": "def a():\n   x\n   if y:\n      z\n", "Makefile": "all:\n\techo\n", "k.md": "- a\n  - b\n", "l.ts": "", "m.go": "", "n.c": " * a comment's star\n",
		"crlf.txt": "one\r\ntwo\r\n", "mixed.txt": "one\r\ntwo\nthree\n", "cr.txt": "one\rtwo\r",
	}
	r := open(t, uitest.Options{Before: with(texts)})
	label := regexp.MustCompile(`^(Tabs|Spaces): (\d+)$`)
	for file, text := range texts {
		goTo(r, file)
		var says []string
		for _, x := range r.Texts() {
			if m := label.FindStringSubmatch(x); m != nil {
				says = m
			}
		}
		if says == nil {
			t.Fatalf("%s: no indentation in the status bar: %q", file, r.Texts())
		}
		want := "\t"
		if says[1] == "Spaces" {
			n := 0
			fmt.Sscan(says[2], &n)
			want = strings.Repeat(" ", n)
		}
		r.Key(ui.Cmd, ui.KeyHome)
		r.Key(0, ui.KeyTab)
		save(r)
		if got := disk(r, "web", file); got != want+text {
			t.Errorf("%s: the status bar says %s, and Tab made %q of %q", file, says[0], got, text)
		}
		ends := map[string]string{"crlf.txt": "CRLF", "mixed.txt": "mixed", "cr.txt": "CR"}[file]
		if ends == "" {
			ends = "LF"
		}
		if !r.HasExactText(ends) {
			t.Errorf("%s: its lines don't end with %s in the status bar: %q", file, ends, r.Texts())
		}
	}
	for file, want := range map[string]string{"a.go": "Tabs: 4", "b.go": "Spaces: 2", "c.go": "Tabs: 4", "d.go": "Spaces: 2", "g.yaml": "Spaces: 2", "h.txt": "Spaces: 8", "j.py": "Spaces: 3", "f.py": "Spaces: 4", "m.go": "Tabs: 4"} {
		goTo(r, file)
		if !r.HasExactText(want) {
			t.Errorf("%s isn't %s: %q", file, want, r.Texts())
		}
	}
}

// The merge has the room the file had, and in a low window no less than it
// needs.
func TestMergeFillsTheRoom(t *testing.T) {
	r := clash(t)
	sizes := func() (text, below ui.Rect) {
		a, ok := r.AccessNamed("New text")
		b, ok2 := r.AccessNamed("changed on disk too")
		if !ok || !ok2 {
			t.Fatal("no merge on screen")
		}
		return a.Bounds, b.Bounds
	}
	text, status := sizes()
	if gap := status.Y - (text.Y + text.H); gap > 12 || gap < 0 {
		t.Errorf("the merge ends %v above the status bar: %+v, %+v", gap, text, status)
	}
	if text.H < 300 {
		t.Errorf("the merge is %v high", text.H)
	}
	r.Resize(1320, 440)
	r.Settle()
	if text, _ = sizes(); text.H < 170 {
		t.Errorf("in a low window the merge is %v high", text.H)
	}
	r.Resize(1320, 1200)
	r.Settle()
	text, status = sizes()
	if gap := status.Y - (text.Y + text.H); gap > 12 || gap < 0 || text.H < 600 {
		t.Errorf("in a high window the merge is %v high and ends %v above the status bar", text.H, gap)
	}
}

// A path an agent made up: every part of it shows what's hidden in it, in
// the tab, the line under it and the tree, and a deep one names its nearest
// folders only.
func TestRichHostile(t *testing.T) {
	deep := strings.Repeat("d/", 40) + "evil\u202edir/x\u202e.go"
	odd := "a\u2066b/\x1b[2J.py"
	r := open(t, uitest.Options{Before: with(map[string]string{deep: goFile, odd: pyFile, "x\u202e.go": goFile})})
	for _, f := range []string{"x\u202e.go", deep, odd} {
		r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: f})
		r.Until("it's open", func() bool { return r.HasText("Ln 1, Col 1") && r.HasText("hidden") || r.HasText("Go") })
		r.Settle()
		for range 30 {
			r.Key(0, ui.KeyDown)
		}
		r.Settle()
		if f == deep { // the nearest four folders, and a mark for the rest
			n := 0
			for _, x := range r.AccessAll() {
				if strings.HasPrefix(x.Name, "Show ") {
					n++
				}
			}
			if _, ok := r.AccessNamed("Show " + strings.Repeat("d/", 40) + "evil[U+202E]dir in the files"); !ok || n != 4 || !r.HasExactText("…") {
				t.Errorf("a deep file's line has %d folders", n)
			}
		}
	}
	r.Click("Show a[U+2066]b in the files")
	r.Until("the folder unfolded", func() bool { return r.HasExactText("[U+001B][2J.py") })
	for _, x := range r.AccessAll() {
		if strings.ContainsAny(x.Name, "\u202e\u2066\x1b") {
			t.Errorf("shown as it is: %q", x.Name)
		}
	}
	for _, x := range r.Texts() {
		if strings.ContainsAny(x, "\u202e\u2066\x1b") {
			t.Errorf("shown as it is: %q", x)
		}
	}
}
