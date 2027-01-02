package editor_test

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// command runs one from the list of ⌘P.
func command(r *uitest.Rig, title string) {
	r.T.Helper()
	r.Press(keys.Palette)
	r.Type(title)
	r.Settle()
	r.Click(title)
	r.Settle()
}

const hideSide, showSide = "Hide the files and changes", "Show the files and changes"

// The panel is right of the code, a button hides it, and whatever shows
// something in it brings it back.
func TestSidePanel(t *testing.T) {
	dir := t.TempDir()
	r := open(t, uitest.Options{Mesh: calm(), StateDir: dir}, "src/App.tsx")
	text, _ := r.AccessByRole(ui.RoleTextField, "src/App.tsx")
	tree, ok := r.Find("package.json")
	if !ok || tree.X < text.Bounds.X+text.Bounds.W {
		t.Fatalf("the files are at %v, the text at %v", tree, text.Bounds)
	}
	r.Shots("side-shown")
	wide := textWidth(r, "src/App.tsx")
	r.Click(hideSide)
	r.Settle()
	r.Hasnt("package.json")
	if got := textWidth(r, "src/App.tsx"); got < wide+200 {
		t.Errorf("the text is %v wide, %v with the panel", got, wide)
	}
	r.Shots("side-hidden")

	// Opening a file leaves it as it is.
	r.App.OpenFile.Set(&app.OpenFile{Agent: "web", Path: "src/login/Login.tsx"})
	r.Settle()
	r.Hasnt("package.json")
	// Another agent's editor has it hidden too, and so has the next run.
	r.App.ShowPane("api", app.Editor)
	r.Settle()
	if _, ok := r.Find(showSide); !ok {
		t.Error("another agent's editor shows the panel")
	}
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	if !core.Pref(r.Core, "editor-side-hidden", false) {
		t.Error("it isn't remembered")
	}

	for _, x := range []struct {
		what string
		do   func()
		has  string
	}{
		{"the button", func() { r.Click(showSide) }, "package.json"},
		{"the command", func() { command(r, showSide) }, "package.json"},
		{"the files", func() { command(r, "Show the project's files") }, "package.json"},
		{"the changes", func() { command(r, "Show the git changes") }, "Commit"},
		{"a folder in the line above", func() { r.Click("Show src/login in the files") }, "package.json"},
	} {
		x.do()
		r.Settle()
		r.Has(x.has)
		if _, ok := r.Find(hideSide); !ok {
			t.Errorf("%s didn't bring the panel back", x.what)
		}
		command(r, hideSide)
		if _, ok := r.Find(showSide); !ok {
			t.Fatalf("after %s it isn't hidden again", x.what)
		}
	}
	if !strings.Contains(strings.Join(r.Texts(), "\n"), "Login") {
		t.Error("the file went")
	}
}

// With no file open and the panel hidden there's a way on, also for the
// keyboard.
func TestSidePanelHiddenWithNoFile(t *testing.T) {
	r := open(t, uitest.Options{Mesh: calm(), Width: 760, Height: 600})
	r.Shots("side-narrow")
	r.Click(hideSide)
	r.Settle()
	r.Hasnt("Open a file from the folder on the right.")
	r.Shots("side-narrow-hidden")
	r.App.ShowPane("web", app.Canvas)
	r.Settle()
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	if b := focusedBox(r); b == "Files" {
		t.Errorf("the keyboard is in what's hidden")
	}
	r.Press(keys.Controls)
	for range 60 {
		if focusedBox(r) == "Show the project's files" {
			break
		}
		r.Key(0, ui.KeyTab)
	}
	if b := focusedBox(r); b != "Show the project's files" {
		t.Fatalf("the keyboard gets to %q", b)
	}
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("package.json", "Open a file from the folder on the right.")
}
