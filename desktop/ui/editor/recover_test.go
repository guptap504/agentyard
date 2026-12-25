package editor_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/recovery"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
)

const readme = "README.md"

func kept(t *testing.T, dir string) []recovery.Copy {
	t.Helper()
	return recovery.Open(dir).Left()
}

// left has a folder with a copy of web's README as a run that was killed
// leaves it, its text and that on disk at the time.
func left(t *testing.T, copies ...recovery.Copy) string {
	dir := t.TempDir()
	s := recovery.Open(dir)
	for _, c := range copies {
		d := s.Draft()
		d.Put(func() recovery.Copy { return c })
		d.Flush()
	}
	return dir
}

func old() string { return coretest.Sample().Files["web"][readme] }

func mine(text string) recovery.Copy {
	return recovery.Copy{Agent: "web", Path: readme, Base: recovery.Hash(old()), Text: []byte(text)}
}

// The copy follows the text: there once typing stops, gone once it's saved,
// undone, discarded or the app quits.
func TestCopies(t *testing.T) {
	dir := t.TempDir()
	r := open(t, uitest.Options{StateDir: dir}, readme)
	files := func() int { x, _ := os.ReadDir(filepath.Join(dir, "recovery")); return len(x) }
	typed := func(text string) {
		t.Helper()
		r.Type(text)
		r.Settle()
		for end := time.Now().Add(5 * time.Second); files() != 1; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("no copy")
			}
		}
	}
	typed("mine ")
	b, _ := os.ReadDir(filepath.Join(dir, "recovery"))
	if strings.Contains(b[0].Name(), "README") {
		t.Error("its name says the file's")
	}
	save(r)
	if files() != 0 {
		t.Error("it's there after a save")
	}
	typed("x")
	r.Key(ui.Cmd, ui.KeyZ)
	r.Settle()
	if files() != 0 {
		t.Error("it's there after undoing all")
	}
	typed("y")
	r.App.Quitting(true) // the system shuts down
	if files() != 1 {
		t.Error("it's gone as the system shuts down")
	}
	r.App.Quitting(false) // the user said the changes may go
	if files() != 0 {
		t.Error("it's there after the app quit")
	}
	typed("z")
	r.App.Discard("web")
	r.Settle()
	if files() != 0 {
		t.Error("it's there after a discard")
	}
}

func TestRestore(t *testing.T) {
	text := "mine\r\n" + old()
	dir := left(t, mine(text))
	r := uitest.New(t, uitest.Options{StateDir: dir})
	r.Until("the offer", func() bool { return r.HasText("The file is as it was.") })
	r.Has("Restore unsaved changes?", readme)
	r.Shots("recover")
	if disk(r, "web", readme) != old() {
		t.Error("it wrote the file")
	}
	// Later keeps it, at the sidebar's foot and for the next start.
	r.Click("Not now")
	r.Advance(time.Second)
	r.Hasnt("Restore unsaved changes?")
	if len(kept(t, dir)) != 1 {
		t.Error("the copy is gone")
	}
	r.Click("Unsaved changes to 1 file")
	r.Advance(time.Second)
	r.Click("Restore")
	r.Advance(time.Second)
	r.Hasnt("Restore unsaved changes?", "Unsaved changes to 1 file")
	if x := r.App.Unsaved("web"); len(x) != 1 {
		t.Fatalf("unsaved: %q", x)
	}
	if x := kept(t, dir); len(x) != 1 || string(x[0].Text) != text {
		t.Errorf("a crash now would lose it: %d", len(x))
	}
	if disk(r, "web", readme) != old() {
		t.Error("restoring wrote the file")
	}
	save(r)
	if got := disk(r, "web", readme); got != text {
		t.Errorf("saved %q", got)
	}
	if len(kept(t, dir)) != 0 {
		t.Error("the copy stays after the save")
	}
}

func TestRestoreChangedOnDisk(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	r := uitest.New(t, uitest.Options{StateDir: dir, Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][readme] = "# theirs\n" })
	}})
	r.Until("the offer", func() bool { return r.HasText("changed on disk since") })
	r.Shots("recover-changed")
	r.Click("Restore")
	r.Advance(time.Second)
	r.Has("README.md changed on disk", "yours: what you'll save")
	r.Shots("recover-clash")
	r.Click("Keep yours")
	r.Settle()
	if got := disk(r, "web", readme); got != "# mine\n" {
		t.Errorf("saved %q", got)
	}
}

// A conflict nobody settled is one still after the app ends a second time.
func TestRestoreClashTwice(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	theirs := func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][readme] = "# theirs\n" })
	}
	r := uitest.New(t, uitest.Options{StateDir: dir, Before: theirs})
	r.Until("the offer", func() bool { return r.HasText("changed on disk since") })
	r.Click("Restore")
	r.Advance(time.Second)
	r.App.Quitting(true)
	x := kept(t, dir)
	if len(x) != 1 || x[0].Base != recovery.Hash(old()) {
		t.Fatalf("left %d, or made to another text", len(x))
	}
	r = uitest.New(t, uitest.Options{StateDir: dir, Before: theirs})
	r.Until("the offer", func() bool { return r.HasText("changed on disk since") })
}

func TestRestoreOthers(t *testing.T) {
	gone, nowhere, same, remote := mine("# mine\n"), mine("nowhere"), mine(old()), mine("remote")
	gone.Path, nowhere.Agent = "gone.txt", "nobody"
	remote.Agent, remote.Path, remote.Base = "infra@devbox", "main.tf", recovery.Hash("a = 1\n")
	dir := left(t, gone, nowhere, same, remote)
	r := uitest.New(t, uitest.Options{StateDir: dir, Before: func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			if m.Files["infra@devbox"] == nil {
				m.Files["infra@devbox"] = map[string]string{}
			}
			m.Files["infra@devbox"]["main.tf"] = "a = 1\n"
		})
	}})
	r.Until("the offer", func() bool {
		return r.HasText("was deleted since") && r.HasText("has these changes already") && r.HasText("The file is as it was.")
	})
	r.Has("isn't in agentyard now", "infra@devbox")
	r.Shots("recover-many")
	r.Click("Restore all")
	r.Advance(time.Second)
	if a, b := r.App.Unsaved("web"), r.App.Unsaved("infra@devbox"); len(a) != 1 || a[0] != "gone.txt" || len(b) != 1 {
		t.Errorf("unsaved %q %q", a, b)
	}
	r.Has("Not restored: This agent isn't in agentyard now.")
	r.Click("Copy text")
	if r.Clipboard() != "nowhere" {
		t.Errorf("copied %q", r.Clipboard())
	}
	asked := answer(r, 1)
	r.Click("Discard")
	r.Settle()
	if len(*asked) != 1 || len(kept(t, dir)) != 3 {
		t.Errorf("asked %d, kept %d", len(*asked), len(kept(t, dir)))
	}
	answer(r, 0)
	r.Click("Discard")
	r.Settle()
	r.Advance(time.Second)
	r.Hasnt("Restore unsaved changes?")
	if len(kept(t, dir)) != 2 { // the two restored, which aren't saved
		t.Errorf("kept %d", len(kept(t, dir)))
	}
	save(r)
}

// What can't be restored now stays, with why.
func TestRestoreFails(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	r := uitest.New(t, uitest.Options{StateDir: dir})
	r.Until("the offer", func() bool { return r.HasText("The file is as it was.") })
	r.Daemon.Fail("FileRead", errors.New("the link is down"))
	r.Click("Restore")
	r.Has("Not restored: the link is down")
	r.Daemon.Fail("FileRead", nil)
	r.Click("Not now")
	r.Advance(time.Second)
	r.App.ShowPane("web", app.Editor)
	r.Until("the files", func() bool { return r.HasExactText("docs") })
	show(r, readme)
	r.Type("other")
	r.Settle()
	r.App.Recovered.Set(true)
	r.Settle()
	r.Click("Restore")
	r.Has("open with other changes of yours")
	if len(kept(t, dir)) == 0 {
		t.Error("the copy is gone")
	}
}

// The agent swaps the file after the offer said that it's as it was, and
// again once it's restored: neither goes unseen, nor over what's there.
func TestRestoreSwapped(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	r := uitest.New(t, uitest.Options{StateDir: dir})
	r.Until("the offer", func() bool { return r.HasText("The file is as it was.") })
	swap := func(text string) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][readme] = text })
	}
	swap("# first swap\n")
	r.Click("Restore")
	r.Advance(time.Second)
	r.Has("README.md changed on disk", "yours: what you'll save")
	swap("# second swap\n")
	r.Click("Keep yours")
	r.Advance(time.Second)
	if got := disk(r, "web", readme); got != "# second swap\n" {
		t.Errorf("wrote %q over a change that wasn't shown", got)
	}
	if len(kept(t, dir)) != 1 {
		t.Error("the copy is gone, and nothing was saved")
	}
}

// Killed again before the user chose between theirs and theirs on disk, the
// next start still asks: the text never looks made to a file they haven't
// agreed to.
func TestRestoreTwice(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	theirs := func(r *uitest.Rig) {
		r.Daemon.Update(func(m *coretest.Mesh) { m.Files["web"][readme] = "# theirs\n" })
	}
	for range 2 {
		r := uitest.New(t, uitest.Options{StateDir: dir, Before: theirs})
		r.Until("the offer", func() bool { return r.HasText("changed on disk since") })
		r.Click("Restore")
		r.Advance(time.Second)
		r.Has("README.md changed on disk")
		r.App.Quitting(true) // writes what waits, as time would
	}
}

// A file that can't be opened now isn't being compared for ever, and a
// damaged copy is told of.
func TestRestoreUnreadable(t *testing.T) {
	dir := left(t, mine("# mine\n"))
	if err := os.WriteFile(filepath.Join(dir, "recovery", strings.Repeat("C", 26)+".json"), []byte(`{"agent":"web","path":"x","text":"QUJD`), 0o600); err != nil {
		t.Fatal(err)
	}
	r := uitest.New(t, uitest.Options{StateDir: dir, Before: func(r *uitest.Rig) {
		r.Daemon.Fail("FileRead", errors.New("README.md is a folder"))
	}})
	r.Until("the offer", func() bool { return r.HasText("The file can't be read now: ") })
	r.Hasnt("Comparing with the file…")
	r.Has("The safety copies of unsaved changes to 1 file are damaged")
}

// The warning that there's no safety copy goes once there is one.
func TestNoCopyWarningGoes(t *testing.T) {
	dir := t.TempDir()
	r := open(t, uitest.Options{StateDir: dir}, readme)
	// A file where the folder goes: nothing can be written. (One there as the
	// app starts is moved aside.)
	at := filepath.Join(dir, "recovery")
	_ = os.Remove(at)
	if err := os.WriteFile(at, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	warned := func() bool { return r.HasText("have no safety copy") }
	r.Type("a")
	r.Until("the warning", warned)
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	r.Type("b")
	r.Until("it to go", func() bool { return !warned() })
}

// A conflict restored a second time isn't settled by the file being touched.
func TestRestoreClashTouched(t *testing.T) {
	c := mine("# mine\n")
	c.Base = "" // as one still to be merged is kept
	r := uitest.New(t, uitest.Options{StateDir: left(t, c)})
	r.Until("the offer", func() bool { return r.HasText("changed on disk since") })
	r.Click("Restore")
	r.Advance(time.Second)
	r.Has("README.md changed on disk")
	write(r, readme, old())
	r.Advance(time.Second)
	r.Has("README.md changed on disk")
}
