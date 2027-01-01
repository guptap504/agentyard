package add_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/uitest"
	uib "github.com/guptap504/agentyard/internal/ui"
)

// rig is the sample mesh with no questions over the dialogs, in a window tall
// enough for all of them.
func rig(t *testing.T, change ...func(*coretest.Mesh)) *uitest.Rig {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	for _, fn := range change {
		fn(m)
	}
	return uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 2400})
}

func settings(r *uitest.Rig, agent string) (v uib.Settings) {
	r.Daemon.Update(func(m *coretest.Mesh) { v = m.Settings[agent] })
	return v
}

func TestAddHere(t *testing.T) {
	r := rig(t)
	r.Sys.Folder = "/code/My Shop"
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Has("Isolation: smolvm microVM (automatic)", "Login: the login already on this computer", "Nothing in the folder changes")
	if !r.Off("Add and start") {
		t.Error("Check with no folder")
	}
	r.Click("Choose…")
	r.Has("Left empty, it's my-shop, from the folder")
	r.Until("the folder's toolchain", func() bool { return r.HasText("Go, from go.mod") })
	r.Hasnt("Description", "How it takes work", "Runs")
	r.Shots("add-project")
	r.Click("More options")
	r.Has("in go.mod")
	r.Shots("add-project-more")
	r.Fill("Description", "Sells things")
	r.Click("Review")
	r.Has("Add my-shop?", "/code/My Shop", "smolvm microVM (automatic)", "The login already on this computer", "Go 1.27", "Description", "It adds this to ~/.agentyard/mesh.yaml, then the settings under Also")
	if len(r.Daemon.Calls()) != 0 {
		t.Errorf("Check wrote something: %q", r.Daemon.Calls())
	}
	r.Shots("add-review")
	r.Click("Add and start my-shop")
	r.Called("Add my-shop", "SaveSettings my-shop")
	r.Hasnt("Add my-shop?")
	if v := r.App.View.Peek(); v.Agent != "my-shop" {
		t.Errorf("shows %+v", v)
	}
	if v := settings(r, "my-shop"); v.Description != "Sells things" || len(v.Egress) != 1 || len(v.Toolchains) != 1 {
		t.Errorf("settings %+v", v)
	}
}

// "Add and start" starts it also while the daemon hasn't said yet that it's
// stopped: the app then takes it for one that runs.
func TestAddStartsBeforeItsStateIsKnown(t *testing.T) {
	for _, slow := range []bool{false, true} {
		r := rig(t, func(m *coretest.Mesh) { m.Untold = map[string]bool{} })
		r.App.AddProject.Set(&app.AddProject{})
		r.Settle()
		r.Fill("Folder", "~/code/new")
		r.Click("Review")
		if slow { // its page is still asking for the session of a running agent
			time.AfterFunc(500*time.Millisecond, r.Daemon.Hold("OpenRunning"))
		}
		r.Click("Add and start new")
		r.Called("Add new")
		r.Until("its start", func() bool { return r.Daemon.Called("Open new") })
		r.Until("its session", func() bool { return r.App.PeekTabs("new").Windows != nil })
	}
}

// Without isolation some harnesses run on the account's own login, so one
// "for this agent" would be the whole computer's: the form says so in place
// of offering it.
func TestNoLoginOfItsOwnWithoutIsolation(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Click("Isolation & login")
	r.Click("No isolation")
	r.Has("so a sign-in in its window is for the whole computer")
	r.Click("Log in once in its window")
	r.Click("Add and start")
	if v := settings(r, "new"); v.Auth == "login" {
		t.Error("it can still be chosen")
	}
}

// A name is unique on its machine, isn't a machine's, and a folder has one
// agent: said before anything is asked.
func TestProblems(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/web/")
	r.Has("It's web's folder already, and a folder has one agent.", "web is already an agent: give this one another name, such as web-2.")
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Hasnt("already an agent", "folder already")
	for name, want := range map[string]string{"devbox": "devbox is a machine's name", "Shop": "Lowercase letters, digits and dashes", "api": "api is already an agent"} {
		r.Fill("Name", name)
		r.Has(want)
		if !r.Off("Add and start") {
			t.Errorf("It can be added with the name %s", name)
		}
	}
	// etl is devbox's: here the name is free.
	r.Fill("Name", "etl")
	r.Hasnt("already an agent")
	r.Daemon.Fail("PlanAdd", errors.New("~/code/new isn't a folder"))
	r.Click("Add and start")
	r.Has("~/code/new isn't a folder", "Add a project")
}

// noLogins leaves this computer with those harnesses' logins alone.
func noLogins(but ...string) func(m *coretest.Mesh) {
	return func(m *coretest.Mesh) {
		v := m.Machines[""]
		for i := range v.Logins {
			if !slices.Contains(but, v.Logins[i].Harness) {
				v.Logins[i].Here, v.Logins[i].Detail = false, "not signed in"
			}
		}
	}
}

// With no login on this computer a project can be added at once: its start
// opens the sign-in. The form says so, and another way can be chosen.
func TestNoLoginYet(t *testing.T) {
	r := rig(t, noLogins())
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Has("Login: none yet, you sign in to Claude Code as it starts")
	r.Hasnt("Choose how it logs in first.", "choose one")
	if r.Off("Add and start") {
		t.Error("held up for a login that its start asks for")
	}
	r.Click("Change")
	r.Hasnt("No login to reuse was found on ")
	r.Has("a start asks you to sign in there first")
	r.Shots("add-login")
	r.Click("API key")
	r.Has("Say where its API key is kept first.", "Say where the key is kept")
	// The key itself is taken out as it comes, and isn't on screen.
	r.Fill("Where the API key is kept", "sk-fake-0123456789abcdef0123456789")
	r.Has("so it wasn't kept")
	r.Hasnt("sk-fake", "0123456789")
	r.Fill("Where the API key is kept", "env:FAKE_KEY")
	r.Hasnt("so it wasn't kept", "Say where its API key is kept first.")
	r.Click("Review")
	r.Has("Where its API key is")
	r.Click("Add and start new")
	if v := settings(r, "new"); v.Auth != "api_key" || v.APIKey != "env:FAKE_KEY" {
		t.Errorf("settings %+v", v)
	}
}

// The form starts with a harness this computer is signed in to when the
// default one has no login here. The user's own choice stays, and closing
// the form then asks nothing.
func TestSuggestsASignedInHarness(t *testing.T) {
	r := rig(t, noLogins("codex"), func(m *coretest.Mesh) { m.Snap.Links[0].Up = true })
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Has("Codex CLI", "Login: the login already on this computer")
	r.Click("devbox") // none of this computer's logins are there
	r.Hasnt("Codex CLI")
	r.Click("This computer")
	r.Click("Cancel")
	r.Hasnt("Its folder is all it needs", "Discard")

	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Click("Add and start")
	if v := settings(r, "new"); v.Harness != "codex" {
		t.Errorf("harness %q", v.Harness)
	}

	r = rig(t) // signed in to the default one, too
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Has("unless the project or your defaults say otherwise")
}

// Cancel while it looks at the folder adds nothing.
func TestClosedWhileItLooks(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	release := r.Daemon.Hold("PlanAdd")
	if err := r.Tester.Click("Add and start"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	if !r.Off("Review") || !r.Off("Add and start") {
		t.Error("it can be pressed again")
	}
	if err := r.Tester.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	release()
	r.Settle()
	if r.Daemon.Called("Add new") {
		t.Error("it was added after Cancel")
	}
}

// An add that failed may have been done all the same (its answer was lost):
// the same form asks for that one again, a changed one is worked out anew.
func TestAddTriedAgain(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Daemon.Fail("Add", errors.New("the link went down before the answer"))
	r.Click("Add and start")
	r.Has("the link went down before the answer", "Its folder is all it needs")
	r.Daemon.Fail("Add", nil)
	r.Daemon.Fail("PlanAdd", errors.New("worked out again"))
	r.Click("More options")
	r.Fill("Description", "Sells things.")
	r.Click("Add and start")
	r.Has("worked out again")
	r.Fill("Description", "")
	r.Click("Add and start")
	r.Until("its start", func() bool { return r.Daemon.Called("Open new") })
}

// "Choose a folder…" is the system's picker at once, with the form under it.
func TestChooseAFolderPicks(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) { m.Snap.Cards, m.Snap.Links = nil, nil })
	r.Sys.Folder = "/code/shop"
	r.Click("Choose a folder…")
	r.Has("Add a project", "Left empty, it's shop, from the folder")
	if r.Off("Add and start") {
		t.Error("there's something left to say")
	}
}

// A login the chosen model may do without isn't asked for: the way to sign
// in is there, and it can be added.
func TestOptionalLogin(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) {
		v := m.Machines[""]
		for i := range v.Logins {
			v.Logins[i].Here, v.Logins[i].Detail, v.Logins[i].Optional = false, "not signed in", []string{"free/"}
		}
	})
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Has("Login: none, for the models that need none")
	r.Hasnt("Choose how it logs in first.")
	if r.Off("Add and start") {
		t.Error("held up for a login it may not need")
	}
}

// With no sandbox, the form says plainly that the agent runs as the user.
func TestNoIsolation(t *testing.T) {
	r := rig(t, noSandbox)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Has("Isolation: No isolation (automatic)")
	r.Click("More options")
	r.Has("With no isolation it uses its machine's own tools")
	r.Click("Change")
	r.Has("Automatic means no isolation here", "The agent runs as you", "Unavailable: the download failed.")
	r.Shots("add-none")
	r.Click("Review")
	r.Has("Automatic means no isolation here", "Its machine's own (no isolation)")
}

func noSandbox(m *coretest.Mesh) {
	v := m.Machines[""]
	v.Sandboxes[0].Available, v.Sandboxes[0].Why, v.Default = false, "the download failed", "none"
	m.Machines[""] = v
}

// On another machine the folder is browsed through its daemon, and nothing
// of this one's: the system's picker and disk stay out of it.
func TestAddThere(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) {
		m.Folders = map[string]uib.Dirs{
			"~":      {Path: "~", Parent: "/home", Dirs: []uib.Dir{{Name: "shop", Git: true}, {Name: "src"}}},
			"~/src":  {Path: "~/src", Parent: "~", Dirs: []uib.Dir{}},
			"~/shop": {Path: "~/shop", Parent: "~", Git: true},
		}
	})
	r.Click("Add an agent on devbox")
	r.Has("The folder is on devbox", "goes in devbox's mesh.yaml")
	r.Hasnt("Choose…")
	r.Click("Browse…")
	r.Has("shop", "This is the whole home folder")
	r.Shots("add-browse")
	r.Click("Open src")
	r.Has("No folders in here.", "devbox:~/src")
	r.Click("Up a folder")
	r.Daemon.Fail("Dirs", errors.New("permission denied"))
	r.Click("Open src")
	r.Has("Couldn't open ~/src: permission denied")
	r.Daemon.Fail("Dirs", nil)
	r.Click("Choose shop")
	r.Has("Left empty, it's shop")
	r.Hasnt("folder already")
	// infra runs there: its name is taken there.
	r.Fill("Name", "infra")
	r.Has("infra is already an agent on devbox")
	r.Fill("Name", "")
	// It has no login, so the form asks; this computer's will do.
	r.Click("Choose how it logs in first.")
	// The machine gets none until that's turned on for it.
	r.Has(forms.Here()+" doesn't forward to devbox yet", "in Machines, under Logins", "Use "+forms.Here()+"'s logins on devbox")
	r.Click("Login of " + forms.Here())
	r.Click("Add and start")
	r.Called("Add shop")
	if v := settings(r, "shop@devbox"); v.Auth != "forward" || v.Host != "devbox" {
		t.Errorf("settings %+v", v)
	}
}

// A machine that has no login of its own needs one click at most: then an
// agent there uses this computer's, and the form says so.
func TestAddThereWithThisComputersLogin(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/shop")
	r.Click("Isolation & login")
	r.Click("Use " + forms.Here() + "'s logins on devbox")
	r.Called("ForwardLogin devbox true")
	r.Has("Use studio's login", "devbox has none of its own, so there's nothing to sign in to.")
	r.Hasnt("Login of studio", "No login to reuse was found", "Use "+forms.Here()+"'s logins on devbox")
	r.Shots("add-forwarded")
	r.Click("API key")
	r.Has("Kept on studio", "Kept on devbox")
	r.Fill("Where the API key is kept", "env:SHOP_KEY")
	r.Click("Add and start")
	r.Called("Add shop")
	if v := settings(r, "shop@devbox"); v.Auth != "api_key" || v.APIKey != "env:SHOP_KEY" || !v.KeyHere {
		t.Errorf("settings %+v", v)
	}
}

// Once a machine uses this computer's logins, as one added here does, an agent
// there is its folder and one button: nothing is asked about its login.
func TestAddThereIsOneButton(t *testing.T) {
	r := rig(t)
	if err := r.App.Core.ForwardLogin("devbox", true); err != nil {
		t.Fatal(err)
	}
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/shop")
	r.Has("studio's login")
	r.Hasnt("Choose how it logs in first.", "no login yet")
	r.Click("Add and start")
	r.Until("its start", func() bool { return r.Daemon.Called("Open shop@devbox") })
	if v := settings(r, "shop@devbox"); v.Auth != "" || v.Host != "devbox" {
		t.Errorf("settings %+v", v)
	}
}

// A key typed for another machine's agent isn't sent there.
func TestNoKeyLeaves(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Click("Tools & MCP")
	r.Click("Add a server")
	r.Fill("Server name", "github")
	r.Fill("Command", "npx server")
	r.Click("Environment variable")
	r.Fill("Variable name", "GITHUB_TOKEN")
	r.Fill("Value", "fake-token-value")
	r.Has("those never go to another machine")
	r.Hasnt("fake-token-value")
	r.Shots("add-mcp-key")
	r.Click("Agent")
	r.Fill("Folder", "~/shop")
	if !r.Off("Add and start") {
		t.Error("it can be added")
	}
}

// Closing while it's being added lets it finish; the view stays.
func TestCloseWhileAdding(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	release := r.Daemon.Hold("Add")
	if err := r.Tester.Click("Add and start"); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(10 * time.Second); !r.HasText("You can close this: it's added and started all the same.") && time.Now().Before(end); time.Sleep(time.Millisecond) {
		r.App.Drain()
		r.Frame()
	}
	r.Has("You can close this", "Its folder is all it needs") // the form stays while it's written
	if err := r.Tester.Click("Close"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	release()
	r.Until("it to start", func() bool { return r.Daemon.Called("Start new") })
	r.Settle()
	r.Has("Added new: it's starting")
	if r.App.View.Peek().Agent != "" {
		t.Error("it took the view")
	}
	if len(r.Sys.Asked()) != 0 {
		t.Error("it asked before closing")
	}
}

// What was chosen isn't lost by a slip; and an add whose settings didn't
// save says so and doesn't start.
func TestDiscardAndHalfSaved(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Click("More options")
	r.Fill("Description", "x")
	r.Sys.Answer = func(q native.Question) int { return q.Cancel }
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Has("Add a project", "Description")
	if q := r.Sys.Asked(); len(q) != 1 || q[0].Message != "Discard this agent's settings?" {
		t.Fatalf("asked %+v", q)
	}
	r.Daemon.Fail("SaveSettings", errors.New("the disk is full"))
	r.Click("Add and start")
	r.Has("Added new, but its other settings weren't saved", "the disk is full")
	if r.Daemon.Called("Start new") {
		t.Error("started without its settings")
	}
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	if in, _ := r.AccessByRole(ui.RoleTextField, "Folder"); in.Value != "" {
		t.Errorf("the next one starts with %q", in.Value)
	}
	r.Key(0, ui.KeyEscape)
	r.Settle()
	if len(r.Sys.Asked()) != 1 || r.App.AddProject.Peek() != nil {
		t.Error("an empty form should just close")
	}
}

// What has defaults is folded, says in a line what's set there, opens when
// something in it needs an answer, and is folded again for the next form.
func TestMoreOptions(t *testing.T) {
	r := rig(t)
	open := func() {
		r.App.AddProject.Set(&app.AddProject{})
		r.Settle()
		r.Has("Folder", "Name", "Agent", "Isolation: smolvm microVM (automatic)", "More options")
		r.Hasnt("How it takes work", "Model", "Description", "Toolchains", "Runs")
	}
	open()
	r.Fill("Folder", "~/code/new")
	r.Click("More options")
	r.Click("web")
	r.Fill("Model", "big-1")
	r.Fill("Instructions", "Run make test.")
	r.Click("Isolation & login")
	r.Click("Agent")
	r.Has("Instructions") // still open
	r.Click("More options")
	r.Has("Messages web · ", "model big-1 · instructions")
	r.Hasnt("Instructions")
	r.Click("More options")
	r.Fill("Model", "big 1")
	r.Click("More options")
	r.Hasnt("Model")
	r.Click("Its model ID has a space in it.")
	r.Settle()
	if !r.Focused("Model") {
		t.Error("the model isn't at the keyboard")
	}
	r.Fill("Model", "")
	r.App.AddProject.Set(nil)
	r.Settle()
	open()
}

// The model comes from the harness, asked where it runs.
func TestModels(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) { m.Models = []uib.Choice{{ID: "big-1", Label: "Big"}} })
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Click("More options")
	r.Click("Ask it")
	r.Has("1 model listed by ")
	r.Daemon.Fail("Models", errors.New("not signed in"))
	r.Click("Ask again")
	r.Has(": not signed in")
	r.Fill("Model", "a b")
	r.Has("A model ID has no spaces.")
}

func TestOrchestrator(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Has("Add an orchestrator", "It gets no copy of their folders", "Its own Linux kernel", "Log in once in its window")
	r.Hasnt("It runs as you, with everything you can reach.")
	r.Shots("orchestrator")
	r.Click("infra@devbox")
	r.Click("Add and start")
	r.Called("AddOrchestrator lead-2")
	if r.App.View.Peek().Agent != "lead-2" {
		t.Errorf("shows %+v", r.App.View.Peek())
	}
}

func TestOrchestratorProblems(t *testing.T) {
	r := rig(t, noSandbox)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Has("No sandbox on this computer yet", "has no sandbox for it yet.")
	if !r.Off("Add and start") {
		t.Error("it can be added")
	}
	r.Fill("Name", "x y")
	r.Has("Lowercase letters")
}

// It needs no project: it can be the first agent there is, and it can have
// none of those there are.
func TestOrchestratorAlone(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) { m.Snap.Cards = nil })
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Has("There are no agents yet. It can add them for you")
	r.Click("Add and start")
	r.Called("AddOrchestrator lead")
	if of := r.Daemon.Mesh.Settings["lead"].Coordinates; of == nil || len(of) != 0 {
		t.Errorf("its projects: %#v, want none", of)
	}
}

func TestOrchestratorOfNone(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Hasnt("None picked")
	for _, x := range []string{"web", "api", "docs", "billing", "mobile"} {
		r.Click(x)
	}
	r.Has("None picked: it starts on its own.")
	r.Shots("orchestrator-of-none")
	r.Click("Add and start")
	r.Called("AddOrchestrator lead-2")
	if of := r.Daemon.Mesh.Settings["lead-2"].Coordinates; of == nil || len(of) != 0 {
		t.Errorf("its projects: %#v, want none", of)
	}
}

// A throwaway one: none of the agents, and a browser of its own.
func TestOrchestratorThrownAway(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Has("5 of 7 picked") // devbox's isn't at first
	r.Click("Select all")
	r.Has("7 of 7 picked")
	r.Click("Select none")
	r.Has("0 of 7 picked", "None picked")
	r.Click("api")
	r.Has("1 of 7 picked")
	r.Click("Select all")
	r.Click("web")
	r.Has("6 of 7 picked")
	r.Click("Select all")
	r.Click("Select none")
	r.Shots("orchestrator-thrown-away")
	r.Click("A browser profile of its own")
	r.Click("Add and start")
	r.Called("AddOrchestrator lead-2")
	if of := r.Daemon.Mesh.Settings["lead-2"].Coordinates; of == nil || len(of) != 0 {
		t.Errorf("its projects: %#v, want none", of)
	}
	id := r.App.BrowserProfile("lead-2")
	if id == "" || !slices.Equal(r.Engine.Kept, []string{id}) || r.App.BrowserProfile("lead") != "" {
		t.Errorf("its browser has %q, kept %q", id, r.Engine.Kept)
	}
	// Another has the shared one, unless it's asked for again.
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Click("Add and start")
	if id := r.App.BrowserProfile("lead-3"); id != "" {
		t.Errorf("lead-3's browser has %q", id)
	}
}

// One + for the three kinds, and what was filled in goes along from one to
// another.
func TestKinds(t *testing.T) {
	r := rig(t)
	r.Click("Add an agent")
	r.Has("Add a project", "Works in a folder", "An empty workspace, no folder", "Manages your other agents", "Folder")
	r.Shots("kinds-project")
	r.Fill("Folder", "/code/shop")
	r.Click("Scratch")
	r.Has("Add a scratch agent", "it always runs in a sandbox, and works in that")
	r.Hasnt("Agents it manages", "What it may do", "It runs as you, with everything you can reach.")
	r.Shots("kinds-scratch")
	r.Fill("Description", "Odd jobs")
	r.Click("Orchestrator")
	r.Has("Add an orchestrator", "Agents it manages", "What it may do", "5 of 7 picked")
	r.Shots("kinds-orchestrator")
	r.Fill("Name", "boss")
	r.Click("Scratch")
	r.Click("Project")
	r.Has("Add a project")
	r.Until("what the folder calls for", func() bool { return r.HasText("Go, from go.mod") }) // it's still there
	r.Click("Review")
	r.Has("Add boss?")
	r.Hasnt("Works in a folder")
	r.Click("Back")
	r.Click("Scratch")
	r.Click("Add and start")
	r.Called("AddOrchestrator boss")
	got := settings(r, "boss")
	if !got.Scratch || got.Coordinates != nil || got.Description != "Odd jobs" {
		t.Errorf("added %+v", got)
	}
	if v := r.App.View.Peek(); v.Agent != "boss" {
		t.Errorf("shows %+v", v)
	}
	r.Has("No folder")
	r.Shots("scratch-page")
	r.App.ShowAgent("lead")
	r.Settle()
	r.Has("Manages 3 agents")
	r.Shots("lead-page")
	r.Click("The agents it manages")
	r.Has("Agents it manages", "What it is")
}

// Each kind has a name of its own at first, and choosing one asks nothing as
// the dialog closes.
func TestKindsNames(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindScratch})
	r.Settle()
	r.Click("Orchestrator")
	r.Click("Project")
	r.Click("Scratch")
	r.Click("Cancel")
	if q := r.Sys.Asked(); len(q) != 0 || r.App.AddProject.Peek() != nil {
		t.Errorf("asked %+v, %+v", q, r.App.AddProject.Peek())
	}
	for _, want := range []string{"scratch", "scratch-2"} {
		r.App.AddProject.Set(&app.AddProject{Kind: app.KindScratch})
		r.Settle()
		r.Click("Add and start")
		r.Called("AddOrchestrator " + want)
	}
	// No isolation, chosen for a project, isn't a scratch agent's.
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	r.Has("7 of 9 picked", "scratch-2") // the first two scratch agents can be managed too
}

// Another machine's + adds a project there; what has no folder runs here.
func TestKindsElsewhere(t *testing.T) {
	r := rig(t)
	r.Click("Add an agent on devbox")
	r.Fill("Folder", "/srv/shop")
	r.Click("Scratch")
	r.Has("on this computer")
	r.Click("Project")
	r.Has("The folder is on devbox")
	r.Click("Scratch")
	r.Click("Add and start")
	r.Called("AddOrchestrator scratch")
}

// A project's agent can have one from the start, and what fails gives none.
func TestAddWithABrowserOfItsOwn(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "/code/shop")
	r.Click("Access")
	r.Click("A browser profile of its own")
	r.Click("Review")
	r.Daemon.Fail("Add", errors.New("no space left on device"))
	r.Click("Add and start shop")
	if len(r.App.BrowserProfiles()) > 0 {
		t.Error("it has a profile and isn't there")
	}
	r.Daemon.Fail("Add", nil)
	r.Click("Add and start shop")
	r.Called("Add shop")
	if r.App.BrowserProfile("shop") == "" {
		t.Error("it has none")
	}
}

// Adding that fails says why, and pressing it again tries again.
func TestAddAgainAfterAFailure(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "/code/shop")
	r.Click("Review")
	r.Daemon.Fail("Add", errors.New("no space left on device"))
	r.Click("Add and start shop")
	r.Has("no space left on device")
	r.Daemon.Fail("Add", nil)
	r.Click("Add and start shop")
	r.Called("Add shop")
	r.Hasnt("plan is gone", "Add shop?")
}

// What a check said of one folder isn't left on screen for the next.
func TestCheckErrorIsOfItsFolder(t *testing.T) {
	r := rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "/code/nope")
	r.Daemon.Fail("PlanAdd", errors.New("no folder at /code/nope"))
	r.Click("Review")
	r.Has("no folder at /code/nope")
	r.Daemon.Fail("PlanAdd", nil)
	r.Fill("Folder", "/code/shop")
	r.Hasnt("no folder at /code/nope")
	r.Click("Review")
	r.Has("Add shop?")
}

// What the button asks for is under the isolations: it's brought into sight,
// on that tab already too.
func TestAskedForInSight(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: coretest.Sample(), Width: 1000, Height: 560})
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	for range 2 {
		r.Click("Choose how it logs in first.")
		if login, check := find(t, r, "Reuse its login"), find(t, r, "Add and start"); login.Y+login.H > check.Y {
			t.Errorf("what it asks for, at %v, is under the foot at %v", login.Y, check.Y)
		}
	}
}

// It's brought into sight once: the tab scrolls on from there.
func TestAskedForScrollsAway(t *testing.T) {
	r := uitest.New(t, uitest.Options{Mesh: coretest.Sample(), Width: 1000, Height: 560})
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	r.Click("Choose how it logs in first.")
	r.Settle()
	was := find(t, r, "Reuse its login")
	r.Scroll(ui.Point{X: was.X + 10, Y: was.Y}, 0, -120)
	for range 5 {
		r.Frame()
	}
	r.Settle()
	if now, ok := r.Find("Reuse its login"); ok && now.Y < was.Y+60 {
		t.Errorf("scrolled back up, the login is at %v again, from %v", now.Y, was.Y)
	}
}

func find(t *testing.T, r *uitest.Rig, label string) ui.Rect {
	t.Helper()
	x, ok := r.Find(label)
	if !ok {
		t.Fatalf("no %q on screen", label)
	}
	return x
}

// A name is free on a machine when no agent of that machine has it,
// whatever the other machines call theirs; and two kinds of name a new
// agent can't have at all.
func TestNamesAreByMachine(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) {
		m.Folders = map[string]uib.Dirs{"~": {Path: "~", Parent: "/home", Dirs: []uib.Dir{{Name: "shop", Git: true}}}, "~/shop": {Path: "~/shop", Parent: "~", Git: true}}
	})
	// On devbox: this computer's names are free, devbox's own aren't.
	r.Click("Add an agent on devbox")
	r.Click("Browse…")
	r.Click("Choose shop")
	for _, name := range []string{"web", "api", "lead"} {
		r.Fill("Name", name)
		r.Hasnt("already an agent", "is taken")
	}
	for name, want := range map[string]string{
		"etl": "etl is already an agent on devbox", "devbox": "devbox is a machine's name",
		"mesh": "agentyard keeps the name mesh for itself", "shop--2": "Two dashes in a row are kept for a project's workers",
	} {
		r.Fill("Name", name)
		r.Has(want)
		if !r.Off("Add and start") {
			t.Errorf("it can be added on devbox with the name %s", name)
		}
	}
	r.Fill("Name", "web")
	r.Click("Choose how it logs in first.")
	r.Click("Login of " + forms.Here())
	r.Click("Add and start")
	r.Until("it to be added", func() bool { return r.Daemon.Called("Add web") })
	r.Daemon.Update(func(m *coretest.Mesh) {
		var got []string
		for _, c := range m.Snap.Cards {
			if c.Name == "web" {
				got = append(got, c.Address)
			}
		}
		if !slices.Equal(got, []string{"web", "web@devbox"}) {
			t.Errorf("the webs now: %v", got)
		}
		if here, there := m.Settings["web"], m.Settings["web@devbox"]; here.Model != "opus" || there.Host != "devbox" {
			t.Errorf("settings: here %+v, there %+v", here, there)
		}
	})

	// Here: devbox's names are free, also for an orchestrator.
	r = rig(t)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	r.Fill("Folder", "~/code/new")
	for _, name := range []string{"infra", "etl"} {
		r.Fill("Name", name)
		r.Hasnt("already an agent", "is taken")
	}
	for name, want := range map[string]string{"mesh": "agentyard keeps the name mesh for itself", "a--b": "Two dashes in a row"} {
		r.Fill("Name", name)
		r.Has(want)
		if !r.Off("Add and start") {
			t.Errorf("it can be added with the name %s", name)
		}
	}
	// A folder called mesh gives that name: it says so, and another is taken.
	r.Fill("Name", "")
	r.Fill("Folder", "~/code/mesh")
	r.Has("agentyard keeps the name mesh for itself")
	r.Fill("Name", "mesh-site")
	r.Hasnt("agentyard keeps the name")

	r = rig(t)
	r.App.AddProject.Set(&app.AddProject{Kind: app.KindLead})
	r.Settle()
	for _, name := range []string{"infra", "etl"} {
		r.Fill("Name", name)
		r.Hasnt("is taken")
	}
	for name, want := range map[string]string{"web": "web is taken", "lead": "lead is taken", "devbox": "devbox is taken", "mesh": "agentyard keeps the name mesh", "a--b": "Two dashes in a row"} {
		r.Fill("Name", name)
		r.Has(want)
		if !r.Off("Add and start") {
			t.Errorf("an orchestrator can be added with the name %s", name)
		}
	}
	r.Fill("Name", "infra")
	r.Click("Add and start")
	r.Called("AddOrchestrator infra")
	if v := r.App.View.Peek(); v.Agent != "infra" {
		t.Errorf("it shows %+v", v)
	}
}
