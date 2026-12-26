package shell_test

import (
	"errors"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// ⌘P finds a file of the project on screen by its name and opens it in the
// editor, on this computer or another.
func TestGoToAFile(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Press(keys.GoFile)
	r.Settle()
	r.Has("Find a file", "Files")
	r.Shots("go-file")
	r.Type("readme")
	r.Settle()
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.App.Files.Peek() || r.App.PeekTabs("web").Pane != app.Editor {
		t.Fatalf("open %v, pane %q", r.App.Files.Peek(), r.App.PeekTabs("web").Pane)
	}
	r.Has("README.md")
	r.Press(keys.GoFile)
	r.Settle()
	r.Has("Opened from here")
	r.Type("zzzzzz")
	r.Settle()
	r.Has("No file matches.")
	// The other lists take over from it, and it from them.
	r.Press(keys.Palette)
	r.Settle()
	if r.App.Files.Peek() || !r.App.Palette.Peek() {
		t.Error("the palette's key in it")
	}
	r.Press(keys.GoFile)
	r.Settle()
	if !r.App.Files.Peek() || r.App.Palette.Peek() {
		t.Error("its key in the palette")
	}
	r.Press(keys.GoFile)
	r.Settle()
	if r.App.Files.Peek() {
		t.Error("its key again doesn't close it")
	}
}

func TestGoToAFileThatCantBeListed(t *testing.T) {
	r := uitest.New(t)
	r.Press(keys.GoFile) // on no agent's page
	r.Settle()
	if r.App.Files.Peek() {
		t.Error("it opened with no agent on screen")
	}
	r.Daemon.Fail("FileNames", errors.New("devbox isn't linked"))
	r.Go("web")
	r.Press(keys.GoFile)
	r.Settle()
	r.Has("The files couldn't be listed: devbox isn't linked")
}

// Enter before the list has come opens the best match as it does.
func TestGoToAFileTypedAhead(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	release := r.Daemon.Hold("FileNames")
	r.Tester.Key(r.App.Keys.Of(keys.GoFile))
	r.Frame()
	r.Frame()
	r.Has("Listing the project's files…")
	r.Tester.Type("login.css")
	r.Frame()
	r.Tester.Key(0, ui.KeyEnter)
	r.Frame()
	release()
	r.Settle()
	if r.App.Files.Peek() {
		t.Error("still open")
	}
	r.Has("src/login/Login.css")
}

// What's behind a list or a dialog is blurred as long as one is open.
func TestModal(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	for _, act := range []keys.Action{keys.Palette, keys.Agents, keys.GoFile, keys.FindInFiles, keys.Shortcuts, keys.Settings, keys.AddProject} {
		if r.App.Modal() {
			t.Fatalf("before %s", act)
		}
		r.Press(act)
		if !r.App.Modal() {
			t.Errorf("%s: not blurred behind it", act)
		}
		r.Key(0, ui.KeyEscape)
		r.Settle()
	}
	if r.App.Modal() {
		t.Error("blurred with nothing open")
	}
}
