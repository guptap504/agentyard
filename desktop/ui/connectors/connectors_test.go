package connectors_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/state"
)

func open(t *testing.T) *uitest.Rig {
	t.Helper()
	r := uitest.New(t)
	r.App.ShowMachine("", app.Connectors)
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
	r.Has("create_issue", "Changes", "Reads", "It calls api.github.com.", "web (asks you to change)")
	r.Hasnt("infra@devbox may", "Repository access") // signed in: the steps are folded
	r.Click("GitHub")
	r.Hasnt("create_issue")
	r.Click("Gmail")
	r.Click("GitHub")
	r.Hasnt("Client ID")
	r.Has("create_issue")
	r.Shots("connectors-open")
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
		return r.HasText("You're signed in. The sign-in stays on " + forms.Here() + ", in agentyard's folder.")
	})
}

// tab shows one of the page's tabs.
func tab(r *uitest.Rig, label string) {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleTab, label)
	if !ok {
		r.T.Fatalf("there's no tab %s", label)
	}
	r.ClickAt(x.Bounds.Center())
	r.Settle()
}

// click scrolls to a button or a field first, and clicks it.
func click(r *uitest.Rig, label string) {
	r.T.Helper()
	r.ScrollTo(label)
	r.Click(label)
}

// addOwn picks a way to add a connector that nobody shares.
func addOwn(r *uitest.Rig, item string) {
	r.T.Helper()
	tab(r, "Available")
	click(r, "Add your own")
	if err := r.ChooseMenuItem(item); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

const weather = `connector { name = "weather", title = "Weather", about = "What it's like outside", hosts = { "api.weather.example" }, setup = "Nothing to **do**" }
tool { name = "now", access = "read", posts = true, about = "The weather now", run = function() end }`

func TestAddAScript(t *testing.T) {
	r := open(t)
	tab(r, "Available")
	r.Sys.Files = []string{write(t, "bad.lua", `connector {`)}
	addOwn(r, "From a file…")
	r.Until("why not", func() bool { return strings.Contains(strings.Join(r.Texts(), " "), "connector:1") })
	r.Sys.Files = nil // the picker was cancelled
	addOwn(r, "From a file…")
	r.Has("Issue tracker")

	r.Sys.Files = []string{write(t, "weather.lua", weather)}
	addOwn(r, "From a file…")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Has("It calls api.weather.example.", "The weather now (Its script says that it only reads, though it sends with POST.)", "How to set it up")
	r.Shots("connectors-review")
	r.Click("Cancel")
	r.Hasnt("Weather")
	addOwn(r, "From a file…")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Fill("Account name", "GitHub")
	r.Click("Add")
	r.Until("why not", func() bool { return r.HasText("you have an account named GitHub already: give this one another name") })
	r.Fill("Account name", "Weather")
	r.Click("Add")
	r.Until("it's there", func() bool { return r.HasText("What it's like outside") })
	r.Called("AddPlugin weather Weather")
	if got := under(r, "Weather"); !strings.Contains(got, "|Yours|") || !strings.Contains(got, "The account Weather") || strings.Contains(got, "Add account") {
		t.Errorf("its box has %q", got)
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	menu(r, "the connector Weather", "Remove the connector…")
	r.Until("it's gone", func() bool { return !r.HasText("What it's like outside") })
	r.Called("RemovePlugin weather")
}

// menu chooses an item of the ⋯ menu of an account, or of "the connector X".
func menu(r *uitest.Rig, of, item string) {
	r.T.Helper()
	click(r, "More for "+of)
	if err := r.ChooseMenuItem(item); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

// under is the text of a connector's box, its accounts with it.
func under(r *uitest.Rig, title string) string {
	t := strings.Join(r.Texts(), "|")
	_, t, _ = strings.Cut(t, "|The connector "+title+"|")
	t, _, _ = strings.Cut(t, "|The connector ")
	return t
}

// edit opens one in the editor, with the keyboard in its text.
func edit(r *uitest.Rig, title, name string) {
	r.T.Helper()
	tab(r, "Installed")
	menu(r, "the connector "+title, "Edit its script")
	r.Until("the text", func() bool { return r.HasText("No mistakes found") && r.HasText(name+".lua") })
	r.Settle()
}

func TestEditor(t *testing.T) {
	r := open(t)
	edit(r, "GitHub", "github")
	r.Has("This is the shared version. Saving a change makes it your version; you can go back at any time.", "Try it", "search")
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
	r.Has("This is your version of it. Updates of the shared one don't reach it.")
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
	r.App.ShowMachine("", app.Connectors)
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

// A file that's changed while its editor is closed is there as it is now.
func TestChangedMeanwhile(t *testing.T) {
	r := open(t)
	edit(r, "GitHub", "github")
	r.Click("All connectors")
	r.Settle()
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.ConnectorTexts = maps.Clone(m.ConnectorTexts)
		m.ConnectorTexts["github"] = strings.ReplaceAll(m.ConnectorTexts["github"], `"search"`, `"seek"`)
	})
	edit(r, "GitHub", "github")
	r.Until("the file's text", func() bool { return r.HasText("seek") })
	r.Hasnt("Unsaved")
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

// show picks what a tab's filter leaves.
func show(r *uitest.Rig, of, what string) {
	r.T.Helper()
	r.ScrollTo("Which to show, " + of)
	r.Click("Which to show, " + of)
	r.Click(what)
	r.Settle()
}

func TestPlugins(t *testing.T) {
	r := open(t)
	r.Hasnt("Issues in the team's tracker")
	tab(r, "Available")
	r.Has("Issues in the team's tracker", "(3)", "GitHub", "Gmail") // those that are here too
	for _, x := range []string{"Add GitHub", "Add Gmail"} {
		if _, ok := r.AccessByRole(ui.RoleButton, x); ok {
			t.Errorf("there's %q", x)
		}
	}
	show(r, "Available", "Installed")
	r.Has("GitHub", "(2)")
	r.Hasnt("Issue tracker")
	show(r, "Available", "Not installed")
	r.Has("(1)")
	r.Hasnt("Gmail")
	r.Shots("connectors-available")
	click(r, "Add Issue tracker")
	r.Until("the review", func() bool { return r.HasText("It calls tracker.example.com.") })
	r.Click("Add")
	r.Until("it's open, to sign in", func() bool { return r.HasText("Key") && !r.HasText("Add this connector?") })
	r.Called("AddPlugin tracker Issue tracker")
	tab(r, "Available")
	r.Has("No connector here is one of those.")
	show(r, "Available", "All")
	r.Has("Issue tracker")
	tab(r, "Installed")

	// A newer one waits for the user.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Plugins = maps.Clone(m.Plugins)
		m.Plugins["github"] = strings.Replace(m.Plugins["github"], "api.github.com", "api2.github.com", 1)
	})
	click(r, "Look for updates")
	r.Called("LookForPlugins")
	r.Until("the update", func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Update GitHub"); return ok })
	tab(r, "Available")
	r.Has("there's an update, or something's wrong with one") // the other tab's dot
	tab(r, "Installed")
	show(r, "Installed", "Updates and problems")
	r.Has("GitHub")
	r.Hasnt("Gmail", "Issue tracker")
	show(r, "Installed", "All")
	r.Has("Gmail")
	r.Shots("connectors-update")
	click(r, "Update GitHub")
	r.Until("the review", func() bool { return r.HasText("It calls api2.github.com.") })
	r.Has("It changes what GitHub can do. What agents may do with each stays, and so does your sign-in, unless it's for other hosts now.")
	r.Click("Replace")
	r.Until("it's taken", func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Update GitHub"); return !ok })

	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Connectors, m.ConnectorTexts, m.PluginsError = nil, nil, "the list of connectors couldn't be got: example.com didn't answer in time"
		m.PluginsNewer = map[string]bool{"tracker": true}
	})
	click(r, "Look for updates")
	r.Until("none", func() bool {
		return r.HasText("No accounts live on " + forms.Here() + " yet. Add one that's available, or an MCP server.")
	})
	r.Shots("connectors-empty")
	click(r, "See what's available")
	r.Has("the list of connectors couldn't be got: example.com didn't answer in time", "Issues in the team's tracker", "Needs a newer agentyard")
	if _, ok := r.AccessByRole(ui.RoleButton, "Add Issue tracker"); ok {
		t.Error("one that needs a newer agentyard can be added")
	}
	r.Shots("connectors-none")
}

func TestNew(t *testing.T) {
	r := open(t)
	addOwn(r, "Write a connector…")
	r.Fill("Name", "gmail")
	r.Click("Create")
	r.Until("why not", func() bool { return r.HasText("there's a connector named gmail already") })
	r.Fill("Name", "tracker")
	r.Key(0, ui.KeyEnter)
	r.Until("the editor", func() bool { return r.HasText("tracker.lua") && r.HasText("hello") })
	r.Called("NewPlugin tracker")
	r.Has("account: tracker")
	r.Shots("connectors-new")
}

// Two logins at one service: a connector for each, of one plugin.
func TestTwoAccounts(t *testing.T) {
	r := open(t)
	menu(r, "Gmail", "Rename…")
	r.Has("Rename Gmail")
	r.Fill("Account name", "github")
	r.Click("Rename")
	r.Until("why not", func() bool {
		return r.HasText("you have an account named GitHub already: give this one another name")
	})
	r.Fill("Account name", "Personal mail")
	r.Key(0, ui.KeyEnter)
	r.Until("its name", func() bool { return r.HasText("Personal mail") && !r.HasText("Rename Gmail") })
	r.Called("RenameConnector gmail Personal mail")
	click(r, "Add account for Gmail")
	r.Has("Add an account for Gmail")
	r.Fill("Account name", " ")
	if !r.Off("Add") {
		t.Error("it's added without a name")
	}
	r.Fill("Account name", "Work mail")
	r.Shots("connectors-another")
	r.Click("Add")
	r.Until("it's open", func() bool { return r.HasText("Work mail") && r.HasText("Client secret") })
	r.Called("MakeConnector gmail Work mail")
	if got := under(r, "Gmail"); !strings.Contains(got, "The account Personal mail") || !strings.Contains(got, "The account Work mail") {
		t.Errorf("Gmail has %q", got)
	}
	r.Fill("Client ID", "id-2")
	click(r, "Sign in")
	r.Called("SignInConnector gmail-2 id-2")
	click(r, "Choose agents…")
	r.Click("web")
	r.Click("Save")
	r.Called("LetUse gmail-2 web read")
	r.Settle()
	r.Shots("connectors-two")

	// The script is tried as either, and says whose it is.
	menu(r, "the connector Gmail", "Edit its script")
	r.Until("the text", func() bool { return r.HasText("gmail.lua") && r.HasText("accounts: Personal mail and Work mail") })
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
	r.Key(0, ui.KeyEscape) // the sheet over its menu
	r.Settle()
	menu(r, "Personal mail", "Remove the account…")
	r.Until("it's gone", func() bool { return !r.HasText("Personal mail") })
	r.Called("RemoveConnector gmail")
	r.Has("Work mail")
	click(r, "Add account for Gmail")
	r.Click("Add") // Gmail is free again
	r.Until("a second", func() bool { return strings.Contains(under(r, "Gmail"), "The account Gmail") })
	r.Key(0, ui.KeyEscape)
	r.Settle()
	menu(r, "the connector Gmail", "Remove the connector…")
	r.Until("all gone", func() bool { return !r.HasText("Work mail") })
	r.Called("RemovePlugin gmail")
	if !strings.Contains(asked.Message+asked.Detail, "Work mail and Gmail") {
		t.Errorf("it doesn't say which go: %+v", asked)
	}
}

// Who may use one is chosen in a dialog, and nothing changes until it's saved.
func TestChooseAgents(t *testing.T) {
	r := open(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range 14 {
			x := m.Snap.Cards[1]
			x.Address, x.Name = fmt.Sprintf("many-%02d", i), fmt.Sprintf("many-%02d", i)
			m.Snap.Cards = append(slices.Clone(m.Snap.Cards), x)
		}
	})
	r.Click("GitHub")
	click(r, "Choose agents…")
	there := func(who string) bool { _, ok := r.AccessByRole(ui.RoleCheckBox, who); return ok }
	r.Until("the agents", func() bool { return r.HasText("Agents that may use GitHub") && there("docs") && there("many-03") })
	if !there("infra@devbox") {
		t.Error("one on another machine can't be chosen")
	}
	r.Has("Those on other machines use it on " + forms.Here() + ", so it has to be on.")
	r.Hasnt("docs may")
	r.Shots("connectors-agents")
	// An open menu stays, whatever the agents do meanwhile.
	r.Click("web may")
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			m.Snap.Cards[i].State = state.Idle
		}
	})
	r.Advance(time.Second)
	r.Settle()
	r.Click("Everything, without asking")
	r.Click("docs")
	r.Click("Cancel")
	r.Until("closed", func() bool { return !r.HasText("Agents that may use GitHub") })
	r.Has("web (asks you to change)")
	if strings.Contains(strings.Join(r.Daemon.Calls(), "\n"), "LetUse") {
		t.Error("Cancel kept something")
	}

	click(r, "Choose agents…")
	r.Fill("Search the agents", "MANY 1")
	r.Until("those that match", func() bool { return there("many-13") && !there("docs") })
	r.Click("What new ones may do")
	r.Click("Read, and ask me to change")
	r.Click("Select all")
	r.Fill("Search the agents", "no such agent")
	r.Until("none", func() bool { return r.HasText("No agent matches.") })
	r.Fill("Search the agents", "")
	r.Until("all again", func() bool { return there("docs") })
	r.Click("web") // no more
	r.Shots("connectors-agents-chosen")
	r.Click("Save")
	r.Until("saved", func() bool { return !r.HasText("Agents that may use GitHub") })
	r.Called("LetUse github web")
	r.Called("LetUse github many-01 ask")
	r.Called("LetUse github many-13 ask")
	r.Until("who may", func() bool { return strings.Contains(strings.Join(r.Texts(), "\n"), "others") })
	r.Shots("connectors-agents-many")

	click(r, "Choose agents…")
	r.Daemon.Fail("LetUse", errors.New("the disk is full"))
	r.Click("many-01")
	r.Click("Save")
	r.Until("why not", func() bool { return r.HasText("the disk is full") && r.HasText("Agents that may use GitHub") })
}

func many(m *coretest.Mesh) {
	m.Plugins, m.PluginFolders = maps.Clone(m.Plugins), map[string]string{"gmail": "google"}
	for i := range 24 {
		n := fmt.Sprintf("thing_%02d", i)
		m.Plugins[n] = fmt.Sprintf(`connector { name = %q, title = "Thing %02d", about = "A thing", hosts = { "x.example" } } tool { name = "poke_%02d", about = "a", run = function() end }`, n, i, i)
		if i < 12 {
			m.PluginFolders[n] = "google"
		}
	}
}

func TestFindPlugins(t *testing.T) {
	r := open(t)
	find := func(text string) {
		t.Helper()
		click(r, "Search the connectors")
		r.Fill("Search the connectors", text)
	}
	r.Daemon.Update(many)
	tab(r, "Available")
	click(r, "Look for new ones")
	r.Until("all", func() bool { return r.HasText("(27)") && r.HasText("13 connectors") })
	show(r, "Available", "Not installed")
	r.Until("the folder", func() bool { return r.HasText("Google") && r.HasText("12 connectors") })
	r.Has("(25)", "1–10 of 14", "Thing 12")
	r.Hasnt("Thing 00", "Thing 23")
	r.Shots("plugins-pages")
	click(r, "Next, Available")
	r.Until("the next page", func() bool { return r.HasText("11–14 of 14") && r.HasText("Thing 23") })
	if !r.Off("Next, Available") || r.Off("Previous, Available") {
		t.Error("the buttons aren't as the last page's")
	}
	click(r, "Previous, Available")
	click(r, "The folder Google")
	r.Until("what's in it", func() bool { return r.HasText("Thing 00") && r.HasText("1–10 of 12") })
	r.Hasnt("Thing 12", "Issue tracker")
	r.Shots("plugins-folder")
	click(r, "Back to all available")
	r.Until("all", func() bool { return r.HasText("Thing 12") && !r.HasText("Thing 00") })

	// A search goes through the folders and the other tabs, and by a tool's name.
	find("google poke_03")
	r.Until("it", func() bool { return r.HasText("Thing 03") && !r.HasText("Thing 04") })
	r.Hasnt("Issue tracker")
	tab(r, "Installed")
	r.Has("No connector here matches google poke_03.")
	find("gmail")
	r.Until("it", func() bool { return r.HasText("Signed in") || r.HasText("Not signed in") })
	r.Hasnt("GitHub")
	click(r, "Look for updates") // it knows the folders
	find("google")
	r.Until("those in the folder", func() bool { return r.HasText("Mail in Gmail: find it, read it, and write drafts") })
	tab(r, "Available")
	find("gmail")
	r.Until("none", func() bool { return r.HasText("No connector here matches gmail.") })
	find("google")
	r.Until("Google's", func() bool { return r.HasText("Thing 04") && r.HasText("1–10 of 12") && r.HasText("(12)") })
	r.Shots("plugins-search")
	click(r, "Next, Available")
	find("thing")
	r.Until("the first page again", func() bool { return r.HasText("1–10 of 24") })
	find("nothing like it")
	r.Until("none", func() bool { return r.HasText("No connector here matches nothing like it.") })
	find("")

	// One whose last plugin was added closes.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.PluginFolders = map[string]string{"tracker": "work"}
	})
	click(r, "Look for new ones")
	r.Until("the folder", func() bool { return r.HasText("Work") })
	click(r, "The folder Work")
	click(r, "Add Issue tracker")
	r.Until("the review", func() bool { return r.HasText("It calls tracker.example.com.") })
	r.Click("Add")
	r.Until("it's added", func() bool { return !r.HasText("Add this connector?") })
	tab(r, "Available")
	r.Until("it's out of it", func() bool { return !r.HasText("Work") && r.HasText("Thing 00") })
}

// The installed ones have pages too: what opens an account goes to its page,
// one to update is on the first, and a connector stays without its accounts.
func TestManyInstalled(t *testing.T) {
	r := open(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range 12 {
			n := fmt.Sprintf("mine_%02d", i)
			own(m, n, fmt.Sprintf(`connector { name = %q, title = "Mine %02d", about = "A thing", hosts = { "x.example" }, sign_in = key {} } tool { name = "poke", about = "a", run = function() end }`, n, i))
		}
	})
	r.App.Show(app.View{Kind: app.Home})
	r.Settle()
	r.App.ShowMachine("", app.Connectors)
	r.Until("the first page", func() bool { return r.HasText("1–10 of 14") })
	r.Hasnt("Mine 11")
	click(r, "Add account for Mine 03")
	r.Fill("Account name", "Spare")
	r.Click("Add")
	r.Until("it's open", func() bool { return strings.Contains(under(r, "Mine 03"), "The account Spare") })
	r.Shots("connectors-many")
	click(r, "Search the connectors")
	r.Fill("Search the connectors", "spare")
	r.Until("found by its account", func() bool { return r.HasText("Mine 03") && !r.HasText("Mine 04") })

	// From a search, to the second page.
	r.Fill("Search the connectors", "mine 11")
	r.Until("the last", func() bool { return r.HasText("Mine 11") })
	click(r, "Add account for Mine 11")
	r.Fill("Account name", "Far")
	r.Click("Add")
	r.Until("its page", func() bool {
		return r.HasText("11–14 of 14") && strings.Contains(under(r, "Mine 11"), "The account Far")
	})

	r.Sys.Answer = func(native.Question) int { return 0 }
	menu(r, "Far", "Remove the account…")
	r.Until("it's gone", func() bool { return !r.HasText("Far") })
	r.Hasnt("It has no account yet, so no agent can use it.")
	menu(r, "Mine 11", "Remove the account…")
	r.Until("none left", func() bool {
		return strings.Contains(under(r, "Mine 11"), "It has no account yet, so no agent can use it.")
	})
}

func TestServer(t *testing.T) {
	r := open(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range 30 {
			m.ServerTools = append(m.ServerTools, connectors.Tool{Name: fmt.Sprintf("issues.%02d", i), About: "Does it.\n\nMuch more.", Write: i%2 == 0})
		}
	})
	addOwn(r, "Add an MCP server…")
	if !r.Off("Continue") {
		t.Error("there's no address")
	}
	r.Fill("Address", "http://mcp.linear.app/mcp")
	r.Click("Continue")
	r.Until("why not", func() bool { return r.HasText("it has to be an https:// address, or one on this computer") })
	r.Shots("server-address")
	r.Fill("Address", "https://mcp.linear.app/mcp")
	r.Key(0, ui.KeyEnter)
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Has("It calls mcp.linear.app, where you sign in too.", "Signing in asks for:", "write")
	r.Shots("server-review")
	r.Click("Add")
	r.Until("it's open", func() bool { return r.HasText("Its server says which tools it has, once you're signed in.") })
	r.Called("AddPlugin linear Linear")
	r.Hasnt("Client ID", "issues.00")
	r.Shots("server-sign-in")
	click(r, "With an app of my own")
	r.Has("Client ID")
	click(r, "With an app of my own")
	r.Hasnt("Client ID")
	click(r, "Sign in")
	r.Until("its tools", func() bool { return r.HasText("issues.07") })
	r.Hasnt("issues.08", "Much more")
	r.Shots("server-tools")
	click(r, "Show all 30 tools")
	r.Has("issues.29")
	click(r, "Show fewer")
	r.Hasnt("issues.29")
	click(r, "Look again")
	r.Called("LookAgain linear")

	// Its address again is for another login.
	r.App.Palette.Set(false)
	addOwn(r, "Add an MCP server…")
	r.Fill("Address", "https://mcp.linear.app/mcp")
	r.Click("Continue")
	r.Until("a second", func() bool { return r.HasText("Add an account for Linear") })
	r.Click("Cancel")

	addOwn(r, "Add an MCP server…")
	r.Fill("Address", "https://mcp.other.example/mcp")
	r.Click("How you sign in")
	r.Click("With a key or token")
	r.Click("Continue")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Called("ReadServer https://mcp.other.example/mcp key")
	r.Click("Add")
	r.Until("a key", func() bool { return r.HasText("Key") && !r.HasText("Add this connector?") })
}

// The repositories that connectors come from: the user's own beside
// agentyard's.
func TestRepos(t *testing.T) {
	r := open(t)
	tab(r, "Available")
	r.Has("Connectors people share, from github.com/guptap504/agentyard-plugins. Adding one copies it to " + forms.Here() + ".")
	click(r, "Repositories…")
	r.Has("Where the connectors under Available come from.", "agentyard's own")
	r.Shots("connectors-repos-first")
	add := func(at string) {
		t.Helper()
		click(r, "Repository")
		r.Type(at)
		r.Key(0, ui.KeyEnter)
	}
	add("acme")
	r.Until("it says what's wrong with it", func() bool { return r.HasText("give a repository on GitHub") })
	r.Hasnt("github.com/acme")
	click(r, "Repository")
	r.Key(0, ui.KeyEnd)
	r.Type("/plugins")
	click(r, "Add")
	r.Until("it's there", func() bool { return r.HasText("github.com/acme/plugins") })
	r.Called("AddPluginRepo acme/plugins")
	r.Hasnt("give a repository on GitHub")
	click(r, "Turn off github.com/guptap504/agentyard-plugins")
	r.Until("ours is off", func() bool { return r.HasText("Turned off") })
	r.Shots("connectors-repos")
	click(r, "Remove github.com/acme/plugins")
	r.Until("it's gone", func() bool { return !r.HasText("github.com/acme/plugins") })
	click(r, "Close")
	r.Has("from no repository: choose one under Repositories.")
	click(r, "Repositories…")
	click(r, "Turn on github.com/guptap504/agentyard-plugins")
	r.Until("ours is back", func() bool { return !r.HasText("Turned off") })

	// What comes from elsewhere says so.
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.PluginRepos.Own = []string{"https://github.com/acme/plugins"}
		m.PluginFrom = map[string]string{"tracker": "https://github.com/acme/plugins"}
	})
	click(r, "Close")
	click(r, "Look for new ones")
	r.Until("its repository", func() bool { return r.HasText("acme/plugins") })
	r.Shots("connectors-from-elsewhere")

	r.Daemon.Update(func(m *coretest.Mesh) { m.ReposFixed = "/work/plugins" })
	click(r, "Look for new ones")
	r.Until("it's fixed", func() bool { return r.HasText("Connectors people share, from /work/plugins.") })
	click(r, "Repositories…")
	r.Has("agentyard was started with an environment variable that has them all come from /work/plugins.")
	r.Hasnt("Add a repository")
}

// An account goes to another machine, and the user with it.
func TestMoveAccount(t *testing.T) {
	r := open(t)
	menu(r, "GitHub", "Move to another machine…")
	r.Until("the dialog", func() bool { return r.HasText("Move GitHub") })
	r.Shots("connectors-move") // the only other machine is chosen
	r.Daemon.Fail("MoveConnector", errors.New("its sign-in was renewed just then, so it stays where it was: try again"))
	r.Click("Move")
	r.Until("why not", func() bool { return r.HasText("try again") })
	r.Daemon.Fail("MoveConnector", nil)
	r.Click("Move")
	r.Called("MoveConnector github to devbox")
	r.Until("its new page", func() bool {
		return r.HasText("Accounts that live on devbox.") && r.HasText("GitHub") && !r.HasText("Move GitHub")
	})
	r.Machine("", app.Connectors)
	r.Until("gone here", func() bool { return !r.HasText("The account GitHub") && !r.HasText("More for GitHub") })
}

// With several machines one has to be chosen, and one that isn't linked can't be.
func TestMoveAccountWhere(t *testing.T) {
	r := open(t)
	r.Daemon.Update(func(m *coretest.Mesh) {
		x := m.Snap.Links[0]
		x.Host, x.Up = "far", false
		m.Snap.Links = append(slices.Clone(m.Snap.Links), x)
	})
	r.Until("the machine", func() bool { return r.HasText("Open far") })
	menu(r, "GitHub", "Move to another machine…")
	r.Until("the dialog", func() bool { return r.HasText("Move GitHub") && r.HasText("Choose one…") })
	r.Click("Move")
	r.Click("Machine")
	r.Until("why not", func() bool { return r.HasText("It isn't linked now.") })
	r.Click("devbox")
	r.Click("Move")
	r.Called("MoveConnector github to devbox")
	if n := strings.Count(strings.Join(r.Daemon.Calls(), "\n"), "MoveConnector"); n != 1 {
		t.Errorf("moved %d times", n)
	}
}
