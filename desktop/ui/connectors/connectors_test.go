package connectors_test

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/connectors"
)

func open(t *testing.T) *uitest.Rig {
	t.Helper()
	r := uitest.New(t)
	r.App.Show(app.View{Kind: app.Connectors})
	r.Until("the connectors", func() bool { return r.HasText("Gmail") && r.HasText("GitHub") })
	r.Settle()
	for { // the toasts, which a page ends above
		if _, ok := r.AccessByRole(ui.RoleButton, "Dismiss"); !ok {
			return r
		}
		r.Click("Dismiss")
		r.Settle()
	}
}

func write(t *testing.T, name, text string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConnectors(t *testing.T) {
	r := open(t)
	r.Has("Signed in", "Not signed in")
	r.Hasnt("create_issue")
	r.Shots("connectors")

	// A row opens it, and closes it again; another closes the first.
	r.Click("GitHub")
	r.Has("create_issue", "Changes", "Reads", "It calls api.github.com.", "Agents on other machines can't use connectors yet.")
	r.Hasnt("infra@devbox may", "Repository access") // signed in: the steps are folded
	r.Click("GitHub")
	r.Hasnt("create_issue")
	r.Click("Gmail")
	r.Click("GitHub")
	r.Hasnt("Client ID")
	r.Has("create_issue")
	r.Shots("connectors-open")
	click(r, "web may")
	r.Click("Everything, without asking")
	r.Called("LetUse github web write")
	click(r, "docs may")
	r.Click("Read only")
	r.Called("LetUse github docs read")
	click(r, "web may")
	r.Click("Nothing")
	r.Called("LetUse github web")

	click(r, "Sign out")
	r.Called("SignOutConnector github")
	r.Until("signed out", func() bool { return !r.HasText("Signed in") })
	r.Until("the steps", func() bool { return strings.Contains(strings.Join(r.Texts(), " "), "fine-grained token") })
	if !r.Off("Save") {
		t.Error("it saves an empty key")
	}
	r.Fill("Key", "github_test_key")
	r.Shots("connectors-key")
	click(r, "Save")
	r.Until("signed in", func() bool { return r.HasText("Signed in") })
	r.Called("SetConnectorKey github")
	if r.HasText("github_test_key") {
		t.Error("the key is on screen")
	}
}

func TestGoogle(t *testing.T) {
	r := open(t)
	r.Click("Gmail")
	r.Shots("connectors-google")
	if !strings.Contains(strings.Join(r.Texts(), " "), "Create a new project") {
		t.Errorf("no steps: %q", r.Texts())
	}
	if !r.Off("Sign in") {
		t.Error("it signs in with no client ID")
	}
	r.Sys.Files = []string{write(t, "wrong.json", `{"web":{"client_id":"w"}}`)}
	click(r, "From the file Google gave…")
	r.Until("why not", func() bool { return r.HasText("that client is a web application's: make one of the type Desktop app") })
	r.Sys.Files = []string{write(t, "client_secret_1.json", `{"installed":{"client_id":"id-7","client_secret":"shh"}}`)}
	click(r, "From the file Google gave…")
	r.Until("the ID", func() bool { return !r.Off("Sign in") })
	click(r, "Sign in")
	r.Called("SignInConnector gmail id-7")
	if o := r.Sys.Opened(); len(o) != 1 || o[0] != "https://accounts.example.com/" {
		t.Errorf("opened %q", o)
	}
	r.Until("signed in", func() bool {
		return r.HasText("You're signed in. The sign-in stays on this computer, in agentyard's folder.")
	})
}

// click scrolls to a button or a field first, and clicks it.
func click(r *uitest.Rig, label string) {
	r.T.Helper()
	for range 40 {
		r.Settle()
		for _, x := range r.AccessAll() {
			if x.Name != label || x.Role == ui.RoleText {
				continue
			}
			if y := x.Bounds.Y + x.Bounds.H/2; y < 120 || y > 500 {
				r.Scroll(ui.Point{X: x.Bounds.X + 5, Y: 400}, 0, min(300, max(-300, y-300)))
			}
			break
		}
	}
	r.Click(label)
}

const weather = `connector { name = "weather", title = "Weather", about = "What it's like outside", hosts = { "api.weather.example" }, setup = "Nothing to **do**" }
tool { name = "now", access = "read", posts = true, about = "The weather now", run = function() end }`

func TestAddAScript(t *testing.T) {
	r := open(t)
	r.Sys.Files = []string{write(t, "bad.lua", `connector {`)}
	click(r, "Add a script…")
	r.Until("why not", func() bool { return strings.Contains(strings.Join(r.Texts(), " "), "connector:1") })
	r.Sys.Files = nil // the picker was cancelled
	click(r, "Add a script…")
	r.Has("GitHub")

	r.Sys.Files = []string{write(t, "weather.lua", weather)}
	click(r, "Add a script…")
	r.Until("the review", func() bool { return r.HasText("Add this plugin?") })
	r.Has("It calls api.weather.example.", "The weather now (Its script says that it only reads, though it sends with POST.)", "How to set it up")
	r.Shots("connectors-review")
	r.Click("Cancel")
	r.Hasnt("Weather")
	click(r, "Add a script…")
	r.Until("the review", func() bool { return r.HasText("Add this plugin?") })
	r.Fill("Name", "GitHub")
	r.Click("Add")
	r.Until("why not", func() bool { return r.HasText("you have a connector named GitHub already: give this one another name") })
	r.Fill("Name", "Weather")
	r.Click("Add")
	r.Until("it's there", func() bool { return r.HasText("What it's like outside") })
	r.Called("AddPlugin weather Weather")
	r.Sys.Answer = func(native.Question) int { return 0 }
	click(r, "Remove the plugin Weather")
	r.Until("it's gone", func() bool { return !r.HasText("What it's like outside") })
	r.Called("RemovePlugin weather")
}

// edit opens one in the editor, with the keyboard in its text.
func edit(r *uitest.Rig, title, name string) {
	r.T.Helper()
	click(r, "Edit "+title)
	r.Until("the text", func() bool { return r.HasText("No mistakes found") && r.HasText(name+".lua") })
	r.Settle()
}

func TestEditor(t *testing.T) {
	r := open(t)
	edit(r, "GitHub", "github")
	r.Has("This is as the plugins have it. Saving a change makes it your version; you can go back at any time.", "Try it", "search")
	if !r.Off("Save") {
		t.Error("there's nothing to save")
	}
	r.Shots("connectors-editor")

	// A mistake shows as it's typed, and can be saved: it's work.
	r.Type("oops = = ")
	r.Until("the mistake", func() bool { return strings.Contains(strings.Join(r.Texts(), "\n"), "Line 1: ") })
	r.Has("Unsaved")
	if !r.Off("Run") {
		t.Error("it runs what has a mistake")
	}
	r.Shots("connectors-editor-mistake")
	for range len("oops = = ") {
		r.Key(0, ui.KeyBackspace)
	}
	r.Until("it's right again", func() bool { return r.HasText("No mistakes found") && !r.HasText("Unsaved") })

	r.Type("-- mine")
	r.Key(0, ui.KeyEnter)
	r.Until("a change", func() bool { return r.HasText("Unsaved") })
	// Leaving keeps it.
	r.Click("All connectors")
	r.Has("Unsaved")
	edit(r, "GitHub", "github")
	r.Has("Unsaved")
	r.Key(ui.Cmd, ui.KeyS)
	r.Until("saved", func() bool { return !r.HasText("Unsaved") })
	r.Called("SaveConnector github")
	r.Has("This is your version of the plugin. What changes there doesn't reach it.")
	r.Press(keys.CloseWindow)
	r.Until("the list", func() bool { return r.HasText("Your version") })

	r.Sys.Answer = func(native.Question) int { return 0 }
	edit(r, "GitHub", "github")
	r.Click("Go back…")
	r.Until("the plugin's again", func() bool { return r.HasText("GitHub") && !r.HasText("Your version") })
	r.Called("AddPlugin github")
}

func TestLiveReload(t *testing.T) {
	r := open(t)
	r.Daemon.Update(func(m *coretest.Mesh) { own(m, "weather", weather) })
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.App.Show(app.View{Kind: app.Connectors})
	r.Until("it", func() bool { return r.HasText("Weather") })
	edit(r, "Weather", "weather")
	r.Has("now")

	// Somebody saves the file elsewhere: it's what shows.
	set := func(text string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			m.ConnectorTexts = maps.Clone(m.ConnectorTexts)
			m.ConnectorTexts["weather"] = text
		})
	}
	set(strings.ReplaceAll(weather, `"now"`, `"tomorrow"`))
	r.Until("the file's text", func() bool { return r.HasText("tomorrow") })
	r.Hasnt("Unsaved")

	// With changes of the user's, they choose.
	r.Type("-- mine ")
	r.Until("a change", func() bool { return r.HasText("Unsaved") })
	set(strings.ReplaceAll(weather, `"now"`, `"yesterday"`))
	r.Until("the choice", func() bool { return r.HasText("Keep mine") })
	r.Has("tomorrow")
	r.Shots("connectors-editor-clash")
	r.Click("Take the file's")
	r.Until("the file's text", func() bool { return r.HasText("yesterday") && !r.HasText("Unsaved") && !r.HasText("Keep mine") })
}

func own(m *coretest.Mesh, name, text string) {
	c, err := connectors.Load(context.Background(), text)
	if err != nil {
		panic(err)
	}
	m.Connectors = append(m.Connectors, connectors.Info{ID: name, Called: c.Title, Connector: *c, Signed: true})
	m.ConnectorTexts[name] = text
}

func TestTry(t *testing.T) {
	r := open(t)
	edit(r, "GitHub", "github")
	r.Click("Tool")
	r.Click("create_issue")
	r.Has("This is for real: what it changes is changed at GitHub.")
	r.Click("Tool")
	r.Click("search")
	r.Hasnt("This is for real: what it changes is changed at GitHub.")
	r.Fill("query", "is:open")
	r.Fill("limit", "x")
	r.Click("Run")
	r.Until("why not", func() bool { return r.HasText("limit must be a number") })
	r.Fill("limit", "3")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Tried = &connectors.Tried{Text: `{"found":[1,2]}`, Printed: []string{"got 2"}, Requests: []connectors.Request{
			{Method: "GET", Address: "https://api.github.com/search/issues?q=is%3Aopen", Status: 200, Millis: 120, Answer: `{"total_count":2}`}}}
	})
	r.Click("Run")
	r.Until("the outcome", func() bool { return r.HasText("What the agent gets") })
	r.Called(`TryConnector github github search {"limit":3,"query":"is:open"}`)
	r.Has("got 2", "1 request", "120 ms")
	click(r, "GET https://api.github.com/search/issues?q=is%3Aopen")
	r.Until("the answer", func() bool { return strings.Contains(strings.Join(r.Texts(), "\n"), "total_count") })
	r.Shots("connectors-try")

	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Tried = &connectors.Tried{Problem: &connectors.Problem{Line: 20, Text: "api.github.com answered 422"}}
	})
	r.Click("Run")
	r.Until("the failure", func() bool { return r.HasText("Line 20: api.github.com answered 422") })
	click(r, "Go there")
	r.Daemon.Fail("TryConnector", errors.New("the daemon is busy"))
	r.Click("Run")
	r.Until("why not", func() bool { return r.HasText("the daemon is busy") })

	r.Click("Setup")
	r.Until("the steps", func() bool { return strings.Contains(strings.Join(r.Texts(), " "), "fine-grained token") })
	r.Shots("connectors-editor-setup")
}

func TestPlugins(t *testing.T) {
	r := open(t)
	r.Has("Issues in the team's tracker")
	click(r, "Add Issue tracker")
	r.Until("the review", func() bool { return r.HasText("It calls tracker.example.com.") })
	r.Click("Add")
	r.Until("it's there", func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Add another Issue tracker"); return ok })
	r.Called("AddPlugin tracker Issue tracker")
	r.Has("Key") // it's open, to sign in

	// A newer one waits for the user.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Plugins = maps.Clone(m.Plugins)
		m.Plugins["github"] = strings.Replace(m.Plugins["github"], "api.github.com", "api2.github.com", 1)
	})
	click(r, "Look for new ones")
	r.Called("LookForPlugins")
	r.Until("the update", func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Update GitHub"); return ok })
	r.Shots("connectors-update")
	click(r, "Update GitHub")
	r.Until("the review", func() bool { return r.HasText("It calls api2.github.com.") })
	r.Has("It changes what GitHub can do. What agents may do with each stays, and so does your sign-in, unless it's for other hosts now.")
	r.Click("Replace")
	r.Until("it's taken", func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Update GitHub"); return !ok })

	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Connectors, m.ConnectorTexts, m.PluginsError = nil, nil, "the list of plugins couldn't be got: example.com didn't answer in time"
		m.PluginsNewer = map[string]bool{"tracker": true}
	})
	click(r, "Look for new ones")
	r.Until("none", func() bool { return r.HasText("You have none yet. Add one from a plugin below.") })
	r.Has("the list of plugins couldn't be got: example.com didn't answer in time", "Issues in the team's tracker", "Needs a newer agentyard")
	if _, ok := r.AccessByRole(ui.RoleButton, "Add Issue tracker"); ok {
		t.Error("one that needs a newer agentyard can be added")
	}
	r.Shots("connectors-none")
}

func TestNew(t *testing.T) {
	r := open(t)
	r.Click("Write a plugin…")
	r.Fill("Name", "gmail")
	r.Click("Create")
	r.Until("why not", func() bool { return r.HasText("there's a plugin named gmail already") })
	r.Fill("Name", "tracker")
	r.Key(0, ui.KeyEnter)
	r.Until("the editor", func() bool { return r.HasText("tracker.lua") && r.HasText("hello") })
	r.Called("NewPlugin tracker")
	r.Has("used by tracker")
	r.Shots("connectors-new")
}

// Two logins at one service: a connector for each, of one plugin.
func TestTwoAccounts(t *testing.T) {
	r := open(t)
	menu := func(of, item string) {
		t.Helper()
		click(r, "More for "+of)
		if err := r.ChooseMenuItem(item); err != nil {
			t.Fatal(err)
		}
		r.Settle()
	}
	menu("Gmail", "Rename…")
	r.Has("Rename Gmail")
	r.Fill("Name", "github")
	r.Click("Rename")
	r.Until("why not", func() bool {
		return r.HasText("you have a connector named GitHub already: give this one another name")
	})
	r.Fill("Name", "Personal mail")
	r.Key(0, ui.KeyEnter)
	r.Until("its name", func() bool { return r.HasText("Personal mail") && !r.HasText("Rename Gmail") })
	r.Called("RenameConnector gmail Personal mail")
	r.Has("Used by Personal mail")

	menu("Personal mail", "Add another Gmail…")
	r.Has("Add a connector for Gmail")
	r.Fill("Name", " ")
	if !r.Off("Add") {
		t.Error("it's added without a name")
	}
	r.Fill("Name", "Work mail")
	r.Shots("connectors-another")
	r.Click("Add")
	r.Until("it's open", func() bool { return r.HasText("Work mail") && r.HasText("Client secret") })
	r.Called("MakeConnector gmail Work mail")
	r.Has("Used by Personal mail and Work mail")
	r.Fill("Client ID", "id-2")
	click(r, "Sign in")
	r.Called("SignInConnector gmail-2 id-2")
	click(r, "web may")
	r.Click("Read only")
	r.Called("LetUse gmail-2 web read")
	r.Settle()
	r.Shots("connectors-two")

	// The script is tried as either, and says whose it is.
	menu("Work mail", "Edit the plugin")
	r.Until("the text", func() bool { return r.HasText("gmail.lua") && r.HasText("used by Personal mail and Work mail") })
	r.Until("the first isn't signed in", func() bool {
		return r.HasText("You aren't signed in to it. If you changed its hosts or how it signs in, save it first.")
	})
	r.Click("With the sign-in of")
	r.Click("Work mail")
	r.Until("the second is", func() bool {
		return !r.HasText("You aren't signed in to it. If you changed its hosts or how it signs in, save it first.")
	})
	r.Shots("connectors-try-as")
	r.Fill("query", "x")
	click(r, "Run")
	r.Until("the outcome", func() bool { return r.HasText("What the agent gets") })
	r.Called(`TryConnector gmail gmail-2 search {"query":"x"}`)
	r.Click("All connectors")
	r.Settle()

	// Removing one leaves the other and the plugin; the plugin takes all.
	var asked native.Question
	r.Sys.Answer = func(q native.Question) int { asked = q; return 0 }
	menu("Personal mail", "Remove…")
	r.Until("it's gone", func() bool { return !r.HasText("Personal mail") })
	r.Called("RemoveConnector gmail")
	r.Has("Work mail", "Used by Work mail")
	click(r, "Add another Gmail")
	r.Click("Add") // Gmail is free again
	r.Until("a second", func() bool { return r.HasText("Used by Work mail and Gmail") })
	click(r, "Remove the plugin Gmail")
	r.Until("all gone", func() bool { return !r.HasText("Work mail") })
	r.Called("RemovePlugin gmail")
	if !strings.Contains(asked.Message+asked.Detail, "Work mail and Gmail") {
		t.Errorf("it doesn't say which go: %+v", asked)
	}
}
