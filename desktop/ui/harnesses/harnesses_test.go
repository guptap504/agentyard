package harnesses_test

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/pluginindex"
	"github.com/guptap504/agentyard/internal/versions"
)

func open(t *testing.T, change ...func(*coretest.Mesh)) *uitest.Rig {
	t.Helper()
	m := coretest.Sample()
	for _, fn := range change {
		fn(m)
	}
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.App.ShowMachine("", app.CodingAgents)
	r.Until("the coding agents", func() bool { return r.HasText("Look for updates") && r.HasText(label(0)) })
	r.Settle()
	for { // the toasts, which a page ends above
		if _, ok := r.AccessByRole(ui.RoleButton, "Dismiss"); !ok {
			return r
		}
		r.Click("Dismiss")
		r.Settle()
	}
}

func label(i int) string { return harness.All()[i].Info().Label }
func name(i int) string  { return harness.All()[i].Info().Name }

// more picks an item of one's ⋯ menu.
func more(r *uitest.Rig, of, item string) {
	r.T.Helper()
	r.ScrollTo("More for " + of)
	r.Click("More for " + of)
	if err := r.ChooseMenuItem(item); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

func all(r *uitest.Rig) string { return strings.Join(r.Texts(), "\n") }

// What the user has: each with its version, and how it is.
func TestInstalled(t *testing.T) {
	r := open(t)
	for i := range 4 {
		r.Has(label(i))
	}
	r.Hasnt(label(4), "Keep ready")
	for _, want := range []string{"Up to date", "3.2.0 didn't pass: a message in, and its reply back; 3.1.4 stays in use", "A newer script for it: 4 didn't pass",
		"Newest doesn't work", "Not downloaded"} {
		if !strings.Contains(all(r), want) {
			t.Errorf("no %q in %q", want, r.Texts())
		}
	}
	r.Shots("coding-agents")

	r.Click("Look for updates")
	r.Settle()
	r.Called("LookForCodingAgents")

	r.Fill("Search the coding agents", "nobody")
	r.Until("nothing matches", func() bool { return strings.Contains(all(r), "No coding agent here matches nobody.") })
}

// There's one version, chosen in a menu: the newest, one that passed, or one
// that's typed.
func TestVersion(t *testing.T) {
	r := open(t)
	r.Click(label(0) + "'s version")
	r.Shots("coding-agents-versions")
	r.Click("Stay on 3.1.2")
	r.Settle()
	r.Called("SetCodingAgent " + name(0) + " 3.1.2")
	r.Until("it's in use", func() bool { return strings.Contains(all(r), "Stay on 3.1.2") && strings.Contains(all(r), "Kept") })
	r.Click(label(0) + "'s version")
	r.Click("Newest that works")
	r.Settle()
	r.Called("SetCodingAgent " + name(0))

	r.Click(label(0) + "'s version")
	r.Click("Another version…")
	r.Settle()
	r.Has("Another version of " + label(0))
	if !r.Off("Use it") {
		t.Error("it takes no version")
	}
	r.Fill("Version", " 2.9.9 ")
	r.Daemon.Fail("SetCodingAgent", fmt.Errorf("there's no 2.9.9"))
	r.Click("Use it")
	r.Until("the error", func() bool { return strings.Contains(all(r), "there's no 2.9.9") })
	r.Shots("coding-agents-another")
	r.Daemon.Fail("SetCodingAgent", nil)
	r.Click("Use it")
	r.Settle()
	r.Called("SetCodingAgent " + name(0) + " 2.9.9")
	r.Until("it's in use", func() bool { return strings.Contains(all(r), "Stay on 2.9.9") && strings.Contains(all(r), "Kept") })

	// A publisher that gives only the newest has no others to ask for.
	r.Click(label(1) + "'s version")
	r.Hasnt("Another version…")
}

// The one chosen that isn't in use yet is what the menu shows.
func TestVersionWanted(t *testing.T) {
	r := open(t, func(m *coretest.Mesh) {
		x := &m.CodingAgents[0]
		x.Wanted, x.Program.State, x.Program.Newest, x.Program.Note = "2.0.0", versions.Waiting, "2.0.0", "2.0.0 is tried soon"
	})
	r.Has("Stay on 2.0.0")
	if !strings.Contains(all(r), "3.1.4, 2.0.0 is tried soon") {
		t.Errorf("%q", r.Texts())
	}
}

// What there is to add is seen first: the sites, the sign-in and where it
// runs. Nothing is fetched but its script.
func TestAdd(t *testing.T) {
	r := open(t)
	r.Click("Available")
	r.Has("(8)", "Installed", "Small ones", "Tomorrow", "Needs a newer agentyard")
	for i := range 6 { // all there are, and a button for those that aren't here
		r.Has(label(i))
		if _, ok := r.AccessByRole(ui.RoleButton, "Add "+label(i)); ok != (i >= 4) {
			t.Errorf("%s has a button to add it: %v", label(i), ok)
		}
	}
	r.Hasnt("Quill", "Add Tomorrow")
	r.Shots("coding-agents-available")
	r.Click("The folder Small ones")
	r.Click("Add Quill")
	r.Settle()
	for _, want := range []string{"api.quill.example", "~/.quill/auth.json, $QUILL_KEY", "a microVM, no isolation", "not now"} {
		if !strings.Contains(all(r), want) {
			t.Errorf("no %q", want)
		}
	}
	r.Hasnt("Add it only if you trust who wrote it")
	r.Shots("coding-agents-add")
	r.Click("Add")
	r.Settle()
	r.Called("AddCodingAgent quill")
	r.Until("it's here", func() bool { return r.HasText("Quill") && r.HasText("Look for updates") })
	r.Click("Available")
	show(r, "Available", "Not installed")
	r.Has(label(4), "(3)")
	r.Hasnt("Small ones", label(0)) // it was all it had
	show(r, "Available", "Installed")
	r.Has(label(0), "Small ones", "(5)")
	r.Hasnt(label(4))

	r.Click("Look for new ones")
	r.Settle()
	r.Called("LookAtAgentShelf")
}

// show picks what a tab's filter leaves.
func show(r *uitest.Rig, of, what string) {
	r.T.Helper()
	r.Click("Which to show, " + of)
	r.Click(what)
	r.Settle()
}

// A hundred of them are ten to a page, and a filter finds those to look at.
func TestMany(t *testing.T) {
	r := open(t, func(m *coretest.Mesh) {
		for i := range 116 {
			n := fmt.Sprintf("extra-%03d", i)
			m.CodingAgents = append(m.CodingAgents, versions.Listed{Name: n, Label: fmt.Sprintf("Extra %03d", i), About: "One of very many", Any: true,
				Program: versions.Status{Harness: n, Version: "1.2.3", State: versions.Current, Looked: time.Now(), Choices: []string{"1.2.3"}}})
		}
	})
	r.Has("(120)", "1–10 of 120")
	r.Shots("coding-agents-many")
	r.ScrollTo("Next, Installed")
	r.Click("Next, Installed")
	r.Settle()
	r.Has("11–20 of 120", "Extra 006")
	r.Hasnt("Extra 005")
	show(r, "Installed", "Used by agents")
	r.Has(label(0), "(1)")
	r.Hasnt(label(3), "Extra 000")
	show(r, "Installed", "With a problem")
	r.Has(label(1), label(2), "(2)")
	r.Hasnt(label(0), " of 120")
	show(r, "Installed", "Not used")
	r.Has("(119)", "1–10 of 119")
	r.Fill("Search the coding agents", "extra 11")
	r.Has("(7)", "Extra 115") // with 011
	r.Hasnt("–10 of ")
}

// One that an agent is can't be removed; another can, once asked.
func TestRemove(t *testing.T) {
	r := open(t)
	r.Sys.Answer = func(native.Question) int { return 0 }
	more(r, label(3), "Remove…")
	r.Settle()
	if len(r.Sys.Asked()) != 1 {
		t.Error("it didn't ask")
	}
	r.Called("RemoveCodingAgent " + name(3))
	r.Until("it's gone", func() bool { return !r.HasText(label(3)) })
	r.Click("More for " + label(0))
	if items := fmt.Sprint(r.MenuPaths()); strings.Contains(items, "Remove…") {
		t.Errorf("%s", items)
	}
}

func script(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, text := range map[string]string{name + ".lua": `connector {
  api = 6, version = 1, kind = "harness", name = "` + name + `", title = "The ` + name + `", about = "one of my own",
  hosts = { "api.example.com" }, reads = { files = { "~/.mine" }, keys = {} },
}
harness {
  info = { short = "` + name + `", binary = "` + name + `", rank = 90, version = "1.0.0", isolations = { "none" },
    newest = function() return { version = "1.0.0", sums = { ["linux/amd64"] = ("a"):rep(64) } } end },
  install = function() return {} end,
  configure = function(input) return {} end,
  render = function() end,
  has_conversation = function() return false end,
}
`, "hook.js": "// a hook\n", "README.md": "# not part of it\n"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, name+".lua")
}

// A script of the user's own, with what's beside it.
func TestFromAFile(t *testing.T) {
	r := open(t)
	r.Click("Available")
	r.Sys.Files = []string{script(t, "mine")}
	r.Click("From a file…")
	r.Until("what it is", func() bool { return strings.Contains(all(r), "one of my own") })
	r.Has("Add it only if you trust who wrote it")
	r.Shots("coding-agents-file")
	r.Click("Add")
	r.Settle()
	r.Called("SaveCodingAgent mine hook.js mine.lua")
	r.Until("it's here", func() bool { return r.HasText("The mine") && r.HasText("Your version") })

	bad := script(t, "broken")
	if err := os.WriteFile(bad, []byte("connector {"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.Click("Available")
	r.Sys.Files = []string{bad}
	r.Click("From a file…")
	r.Until("what's wrong", func() bool { return r.HasText("It can't be used") })
	if !r.Off("Add") {
		t.Error("a broken one can be added")
	}
}

// Its script is several files, checked as they're typed, and kept as the
// user's own once saved.
func TestEdit(t *testing.T) {
	path := script(t, "mine")
	lua, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := open(t, func(m *coretest.Mesh) {
		m.CodingAgents = append(m.CodingAgents, versions.Listed{Name: "mine", Label: "The mine", Any: true, Program: versions.Status{Harness: "mine", Version: "1.0.0", State: versions.Current, Choices: []string{"1.0.0"}},
			HarnessSummary: pluginindex.HarnessSummary{}})
		m.AgentFiles["mine"] = map[string][]byte{"mine.lua": lua, "hook.js": []byte("// a hook\n")}
	})
	more(r, "The mine", "Edit its script")
	r.Until("its files", func() bool { return r.HasText("hook.js") && r.HasText("No mistakes found") })
	if !strings.Contains(all(r), "This is the shared version.") || !r.Off("Save") {
		t.Errorf("%q", r.Texts())
	}
	r.Shots("coding-agents-edit")
	r.Click("hook.js")
	r.Settle()
	r.Type("x")
	r.Until("unsaved", func() bool { return r.HasText("Unsaved") })
	r.Click("Save")
	r.Settle()
	r.Called("SaveCodingAgent mine hook.js mine.lua")
	r.Until("it's the user's", func() bool { return strings.Contains(all(r), "This is your version of it") && !r.HasText("Unsaved") })

	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Click("Go back…")
	r.Settle()
	r.Called("RestoreCodingAgent mine")
	r.Until("the list", func() bool { return r.HasText("Look for updates") })
}

// Coding agents of a repository of the user's.
func TestRepos(t *testing.T) {
	r := open(t)
	r.Click("Available")
	r.Settle()
	r.Has("Coding agents people share, from github.com/guptap504/agentyard-harnesses.")
	r.Click("Repositories…")
	r.Settle()
	r.Has("Their scripts run as you, and update by themselves: add only a repository you trust.")
	r.Click("Repository")
	r.Type("https://github.com/acme/harnesses/tree/main")
	r.Key(0, ui.KeyEnter)
	r.Until("it's there", func() bool { return r.HasText("github.com/acme/harnesses") })
	r.Called("AddAgentRepo https://github.com/acme/harnesses/tree/main")
	r.Shots("coding-agents-repos")
	r.Click("Close")
	r.Settle()
	r.Has("from github.com/acme/harnesses and github.com/guptap504/agentyard-harnesses.")
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.AgentShelf {
			m.AgentShelf[i].From = "https://github.com/acme/harnesses"
		}
	})
	r.Click("Look for new ones")
	r.Until("where they're from", func() bool { return r.HasText("acme/harnesses") })
	r.Shots("coding-agents-from-elsewhere")
	r.Click("Add pi")
	r.Until("where it's from", func() bool { return r.HasText("From github.com/acme/harnesses") })
	r.Click("Cancel")
	r.Settle()
	r.Click("Repositories…")
	r.Settle()
	r.Click("Remove github.com/acme/harnesses")
	r.Until("it's gone", func() bool { return !r.HasText("github.com/acme/harnesses") })
	r.Called("DropAgentRepo https://github.com/acme/harnesses")
}

// A script in the editor is one machine's: what isn't saved there isn't another
// one's, and each keeps its own.
func TestDraftsPerMachine(t *testing.T) {
	path := script(t, "mine")
	lua, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	r := open(t, func(m *coretest.Mesh) {
		m.CodingAgents = append(m.CodingAgents, versions.Listed{Name: "mine", Label: "The mine", Any: true, Program: versions.Status{Harness: "mine", Version: "1.0.0", State: versions.Current, Choices: []string{"1.0.0"}}})
		m.AgentFiles["mine"] = map[string][]byte{"mine.lua": lua, "hook.js": []byte("// here\n")}
		m.On = map[string]coretest.Own{"devbox": {CodingAgents: m.CodingAgents, AgentFiles: map[string]map[string][]byte{"mine": {"mine.lua": lua, "hook.js": []byte("// there\n")}}}}
	})
	edit := func() {
		t.Helper()
		more(r, "The mine", "Edit its script")
		r.Until("its files", func() bool { return r.HasText("hook.js") && r.HasText("No mistakes found") })
		r.Click("hook.js")
		r.Settle()
	}
	edit()
	r.Type("x")
	r.Until("unsaved", func() bool { return r.HasText("Unsaved") })
	r.Machine("devbox", app.CodingAgents)
	r.Until("its list", func() bool { return r.HasText("The mine") })
	r.Hasnt("Unsaved")
	edit()
	r.Hasnt("Unsaved")
	r.Type("y")
	r.Until("unsaved there too", func() bool { return r.HasText("Unsaved") })
	r.Click("Save")
	r.Settle()
	r.Called("SaveCodingAgent devbox mine hook.js mine.lua")
	r.Hasnt("Unsaved")
	r.Machine("", app.CodingAgents)
	r.Has("The script of The mine", "Unsaved")
	r.Daemon.Update(func(m *coretest.Mesh) {
		if got := string(m.On["devbox"].AgentFiles["mine"]["hook.js"]); !strings.Contains(got, "y") || !strings.Contains(got, "there") {
			t.Errorf("devbox has %q", got)
		}
		if got := string(m.AgentFiles["mine"]["hook.js"]); got != "// here\n" {
			t.Errorf("this computer has %q", got)
		}
	})
}
