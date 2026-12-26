package shell_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
)

// asked are the searches the daemon was asked for, less those that only
// ended one.
func asked(r *uitest.Rig) (out []coretest.Search) {
	for _, s := range r.Daemon.Searched() {
		if !s.Query.Short() {
			out = append(out, s)
		}
	}
	return out
}

// optionKeys is how the options' keys are written here.
func optionKeys(r *uitest.Rig) string {
	if r.App.Keys.Mac {
		return "⌥⌘"
	}
	return "Alt+"
}

// ⌘⇧F finds a text in the files of the project on screen as it's typed, and
// opens the line chosen in the editor with what was found selected.
func TestFindInFiles(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Has("Find in files", "Type a text to find in the files of this project.")
	r.Type("l")
	r.Settle()
	r.Has("Type another letter: one alone is found only as a whole word (" + optionKeys(r) + "W).")
	if n := len(r.Daemon.Searched()); n != 0 {
		t.Errorf("%d searches for nothing and for one letter", n)
	}
	r.Type("ogin")
	r.Settle()
	r.Has("App.tsx:2", "return <Login />;", "src", "Login.tsx:1", "export function Login() {", "src/login", "2 matches")
	r.Shots("find-in-files")
	// The letters followed each other: not each was searched for.
	got := asked(r)
	if len(got) == 0 || len(got) > 3 || got[len(got)-1].Query != (control.FileQuery{Text: "login"}) || got[len(got)-1].Agent != "web" {
		t.Errorf("searched for %+v", got)
	}
	if !got[0].Fresh || got[0].Session == "" {
		t.Errorf("the first search: %+v", got[0])
	}
	r.Key(0, ui.KeyDown)
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.App.FindInFiles.Peek() || r.App.PeekTabs("web").Pane != app.Editor {
		t.Fatalf("open %v, pane %q", r.App.FindInFiles.Peek(), r.App.PeekTabs("web").Pane)
	}
	r.Has("src/login/Login.tsx", "Ln 1, Col 22 · 5 selected")
	r.Shots("find-in-files-opened")

	// Again, from the editor: the text and what it found are still there, and
	// are looked for anew. Typing replaces the text.
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Has("App.tsx:2", "2 matches")
	if got := asked(r); !got[len(got)-1].Fresh || got[len(got)-1].Query.Text != "login" {
		t.Errorf("opened again, it asked %+v", got[len(got)-1])
	}
	r.Type("npm run")
	r.Settle()
	r.Has("README.md:5", "deploy.sh:3", "scripts", "2 matches")
	r.Hasnt("App.tsx:2")
	// Enter takes the first, at its column.
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("Ln 5, Col 11 · 7 selected")
	// Esc closes it and opens nothing.
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if r.App.FindInFiles.Peek() {
		t.Error("Esc left it open")
	}
	r.Has("Ln 5, Col 11 · 7 selected")
	// Nothing has it.
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Type("zzzzzz")
	r.Settle()
	r.Has("No matches.")
	r.Key(0, ui.KeyEnter) // nothing to open
	r.Settle()
	if !r.App.FindInFiles.Peek() {
		t.Error("Enter on no match closed it")
	}
	// The other lists take over from it, and it from them; its key closes it.
	for _, other := range []keys.Action{keys.Palette, keys.Agents, keys.GoFile} {
		r.Press(other)
		r.Settle()
		if r.App.FindInFiles.Peek() || !r.App.Picking() {
			t.Errorf("%s in it", other)
		}
		r.Press(keys.FindInFiles)
		r.Settle()
		if !r.App.FindInFiles.Peek() || r.App.Palette.Peek() || r.App.Switcher.Peek() || r.App.Files.Peek() {
			t.Errorf("its key in %s", other)
		}
	}
	r.Press(keys.FindInFiles)
	r.Settle()
	if r.App.Picking() {
		t.Error("its key again doesn't close it")
	}
	// Another agent's project: nothing of this one's search is left.
	r.Daemon.Update(func(m *coretest.Mesh) { m.Files["api"] = map[string]string{"main.go": "package main\n"} })
	r.Go("api")
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Has("Type a text to find in the files of this project.")
	r.Hasnt("zzzzzz", "App.tsx:2")
}

// The options: by their keys and by their buttons, which Tab gets to.
func TestFindInFilesOptions(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	r.Press(keys.FindInFiles)
	r.Type("login")
	r.Settle()
	r.Has("2 matches")
	option := ui.Alt
	if r.App.Keys.Mac {
		option |= ui.Super
	}
	r.Key(option, ui.KeyC) // capitals count
	r.Settle()
	r.Has("No matches.")
	r.Key(option, ui.KeyC)
	r.Settle()
	r.Has("2 matches")
	r.Key(option, ui.KeyW) // whole words: both are
	r.Settle()
	r.Has("2 matches")
	r.Key(option, ui.KeyW)
	r.Key(option, ui.KeyR)
	r.Type(`\(`)
	r.Settle()
	r.Has("Login.tsx:1", "1 match")
	if q := asked(r)[len(asked(r))-1].Query; q != (control.FileQuery{Text: `login\(`, Regexp: true}) {
		t.Errorf("asked %+v", q)
	}
	// What isn't a regular expression is said in the list: no dialog, no
	// message in the corner.
	r.Key(0, ui.KeyBackspace)
	r.Key(0, ui.KeyBackspace)
	r.Type("(")
	r.Settle()
	r.Has("That isn't a regular expression: missing closing ): login(")
	if len(r.Sys.Asked()) != 0 || r.HasText("failed") {
		t.Errorf("asked %v", r.Sys.Asked())
	}
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if !r.App.FindInFiles.Peek() {
		t.Error("Enter closed it")
	}
	// The same text as plain text is found.
	r.Click("A regular expression (Go's)")
	r.Has("Login.tsx:1", "1 match")
	// The keyboard is back in the field after a click.
	r.Type("x")
	r.Settle()
	r.Has("No matches.")
	r.Key(0, ui.KeyBackspace)
	r.Settle()
	// By Tab from the field, and Space.
	r.Key(0, ui.KeyTab)
	r.Key(0, ui.KeySpace)
	r.Settle()
	if q := asked(r)[len(asked(r))-1].Query; q != (control.FileQuery{Text: `login(`, Case: true}) {
		t.Errorf("Tab and Space asked %+v", q)
	}
	r.Has("No matches.")
	// They stay as they are for the next time. (The pointer is still on the
	// button it clicked: away from it, or Esc would close its tooltip.)
	r.MoveTo(ui.Point{X: 5, Y: 5})
	r.Settle()
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if r.App.FindInFiles.Peek() {
		t.Fatal("Esc left it open")
	}
	r.Press(keys.FindInFiles)
	r.Settle()
	if q := asked(r)[len(asked(r))-1].Query; q != (control.FileQuery{Text: `login(`, Case: true}) {
		t.Errorf("opened again, it asked %+v", q)
	}
	// One letter is searched for as a whole word.
	r.Key(option, ui.KeyC)
	r.Type("e")
	r.Settle()
	r.Has("Type another letter: one alone is found only as a whole word (" + optionKeys(r) + "W).")
	r.Key(option, ui.KeyW)
	r.Settle()
	r.Has("deploy.sh:2", "set -e", "1 match")
}

// Off macOS the options are Alt and a letter, and the key is Ctrl+Shift+R.
func TestFindInFilesKeysElsewhere(t *testing.T) {
	defer func(was keys.Map) { keys.Here = was }(keys.Here)
	keys.Here = keys.Map{} // an app is given this platform's keys
	r := uitest.New(t, uitest.Options{TitleBar: uitest.WindowsBar})
	r.Go("web")
	r.Key(ui.Ctrl|ui.Shift, ui.KeyR)
	r.Settle()
	if !r.App.FindInFiles.Peek() {
		t.Fatal("Ctrl+Shift+R didn't open it")
	}
	if got := r.Showing().Keys; len(got) != 0 {
		t.Errorf("the program in the terminal got %v", got)
	}
	r.Type("LOGIN")
	r.Settle()
	r.Has("No matches.", "Alt+C case · Alt+W word · Alt+R regular expression")
	r.Type("|form")
	r.Key(ui.Alt, ui.KeyR)
	r.Settle()
	r.Has("Login.css:1", "Login.tsx:2", "2 matches")
	r.Key(ui.Alt|ui.Super, ui.KeyR) // macOS's
	r.Settle()
	r.Has("2 matches")
}

func TestFindInFilesThatCantBeSearched(t *testing.T) {
	r := uitest.New(t)
	r.Press(keys.FindInFiles) // on no agent's page
	r.Settle()
	if r.App.FindInFiles.Peek() {
		t.Error("it opened with no agent on screen")
	}
	r.Go("lead") // no project folder
	r.Press(keys.FindInFiles)
	r.Settle()
	if r.App.FindInFiles.Peek() {
		t.Error("it opened for an orchestrator")
	}
	// An agent on another machine, whose daemon searches there.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Files["infra@devbox"] = map[string]string{"main.tf": "resource \"aws_instance\" \"web\" {\n  ami = var.ami\n}\n", "notes/a b.md": "the AMI is built nightly\n"}
	})
	r.Go("infra@devbox")
	r.Press(keys.FindInFiles)
	r.Type("ami")
	r.Settle()
	r.Has("main.tf:2", "a b.md:1", "notes", "2 matches")
	if got := asked(r); got[len(got)-1].Agent != "infra@devbox" {
		t.Errorf("searched %+v", got[len(got)-1])
	}
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if r.App.PeekTabs("infra@devbox").Pane != app.Editor {
		t.Error("the editor didn't open")
	}
	r.Has("Ln 2, Col 6 · 3 selected")
	// A machine whose agentyard is from before this: said in the list, with
	// what to do, as its daemon says it.
	r.Daemon.Fail("FileSearch", errors.New("devbox's agentyard is older than this one: update devbox in Machines to search its files"))
	r.Press(keys.FindInFiles)
	r.Type("resource")
	r.Settle()
	r.Has("devbox's agentyard is older than this one: update devbox in Machines to search its files")
	r.Hasnt("main.tf:2", "Searching…")
	if len(r.Sys.Asked()) != 0 {
		t.Errorf("asked %v", r.Sys.Asked())
	}
	// Once it's updated, the same search finds.
	r.Daemon.Fail("FileSearch", nil)
	r.Type("s")
	r.Key(0, ui.KeyBackspace)
	r.Settle()
	r.Has("main.tf:1", "1 match")
}

// More lines than are shown, lines that hide characters, and files that
// weren't all searched.
func TestFindInFilesMuch(t *testing.T) {
	r := uitest.New(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Files["web"]["src/many.txt"] = strings.Repeat("needle\n", 1000)
		m.Files["web"]["src/odd.txt"] = "\t\tindented \u202eevil\u2066 needle2 " + strings.Repeat("wide ", 200) + "\n"
		for i := range 400 {
			m.Files["web"][fmt.Sprintf("gen/f%03d.txt", i)] = "haystack\n"
		}
	})
	r.Go("web")
	r.Press(keys.FindInFiles)
	r.Type("needle")
	r.Settle()
	r.Has("many.txt:1", "many.txt:300", "more than 300 matches: keep typing")
	r.Hasnt("many.txt:301")
	r.Type("2")
	r.Settle()
	r.Has("odd.txt:1", "1 match")
	if !r.HasText("indented [U+202E]evil[U+2066] ") {
		t.Errorf("hidden characters aren't shown: %s", strings.Join(r.Texts(), " | "))
	}
	// As far down the list as it goes: the row is brought into view, and
	// opens at its line.
	for range 8 {
		r.Key(0, ui.KeyBackspace)
	}
	r.Type("haystack")
	r.Settle()
	r.Has("more than 300 matches: keep typing")
	for range 299 {
		r.Key(0, ui.KeyDown)
	}
	r.Key(0, ui.KeyDown) // past the end
	r.Key(0, ui.KeyEnter)
	r.Settle()
	r.Has("gen/f299.txt", "Ln 1, Col 9 · 8 selected")
}

// wait draws until ok, with calls still held (Rig.Until settles after).
func wait(t *testing.T, r *uitest.Rig, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited 5 s for %s; on screen: %s", what, strings.Join(r.Texts(), " | "))
		}
		r.App.Drain()
		r.Frame()
	}
}

// A search is on its way as the list closes, as its agent goes, and as
// another key is typed: it's let go of, where it runs too.
func TestFindInFilesLetGo(t *testing.T) {
	r := uitest.New(t)
	r.Go("web")
	release := r.Daemon.Hold("FileSearch")
	r.Tester.Key(r.App.Keys.Of(keys.FindInFiles))
	r.Frame()
	r.Tester.Type("login")
	wait(t, r, "the search", func() bool { return len(asked(r)) == 1 })
	r.Has("Searching…")
	// Another key: the search before it ends (the call is let go of), and
	// what comes of it is never shown.
	r.Tester.Type("x")
	wait(t, r, "the next search", func() bool { return len(asked(r)) == 2 })
	r.Tester.Key(0, ui.KeyEscape)
	wait(t, r, "the end of it", func() bool {
		s := r.Daemon.Searched()
		return len(s) == 3 && s[2].Query.Short() && s[2].Session == s[0].Session && s[2].Agent == "web"
	})
	release()
	r.Settle()
	if r.App.FindInFiles.Peek() || r.App.Pending() != 0 {
		t.Errorf("open %v, %d calls under way", r.App.FindInFiles.Peek(), r.App.Pending())
	}
	// Opened again, it searches again and shows that.
	r.Press(keys.FindInFiles)
	r.Settle()
	r.Has("No matches.")
	r.Key(0, ui.KeyRight)
	r.Key(0, ui.KeyBackspace)
	r.Settle()
	r.Has("2 matches")

	// The agent goes while a search runs: the list closes, and choosing
	// isn't possible any more.
	release = r.Daemon.Hold("FileSearch")
	n := len(asked(r))
	r.Tester.Type("x")
	wait(t, r, "the search", func() bool { return len(asked(r)) == n+1 })
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i, c := range m.Snap.Cards {
			if c.Name == "web" {
				m.Snap.Cards = append(m.Snap.Cards[:i:i], m.Snap.Cards[i+1:]...)
				break
			}
		}
	})
	r.Core.Wake()
	wait(t, r, "the list to close", func() bool { return !r.App.FindInFiles.Peek() })
	release()
	r.Settle()
	if r.App.Pending() != 0 {
		t.Errorf("%d calls under way", r.App.Pending())
	}
}
