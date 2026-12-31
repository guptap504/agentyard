package connectors_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/uitest"
)

func open(t *testing.T) *uitest.Rig {
	t.Helper()
	r := uitest.New(t)
	r.App.Connectors.Set(true)
	r.Until("the connectors", func() bool { return r.HasText("Gmail") && r.HasText("GitHub") })
	r.Settle()
	return r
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
	r.Shots("connectors")

	// GitHub, which is first: signed in, and web asks.
	r.Click("Set up GitHub")
	r.Settle()
	r.Has("create_issue", "Changes", "Reads", "It calls api.github.com.", "Agents on other machines can't use connectors yet.")
	r.Hasnt("infra@devbox may")
	r.Shots("connectors-open")
	r.Click("web may")
	r.Click("Everything, without asking")
	r.Settle()
	r.Called("LetUse github web write")
	r.Click("docs may")
	r.Click("Read only")
	r.Settle()
	r.Called("LetUse github docs read")
	r.Click("web may")
	r.Click("Nothing")
	r.Settle()
	r.Called("LetUse github web")

	r.Click("Sign out")
	r.Settle()
	r.Called("SignOutConnector github")
	r.Until("signed out", func() bool { return !r.HasText("Signed in") })
	r.Has("Make a fine-grained token at")
	if !r.Off("Save") {
		t.Error("it saves an empty key")
	}
	r.Fill("Key", "github_test_key")
	r.Shots("connectors-key")
	r.Click("Save")
	r.Until("signed in", func() bool { return r.HasText("Signed in") })
	r.Called("SetConnectorKey github")
	if r.HasText("github_test_key") {
		t.Error("the key is on screen")
	}
}

func TestGoogle(t *testing.T) {
	r := open(t)
	r.Click("Set up Gmail")
	r.Settle()
	r.Has("Google wants you to make an app of your own")
	if !r.Off("Sign in") {
		t.Error("it signs in with no client ID")
	}
	r.Click("Show me how")
	r.Settle()
	if o := r.Sys.Opened(); len(o) != 1 || !strings.Contains(o[0], "wiki/Connectors") {
		t.Errorf("opened %q", o)
	}
	r.Sys.Files = []string{write(t, "wrong.json", `{"web":{"client_id":"w"}}`)}
	r.Click("From the file Google gave…")
	r.Until("why not", func() bool { return r.HasText("that client is a web application's: make one of the type Desktop app") })
	r.Sys.Files = []string{write(t, "client_secret_1.json", `{"installed":{"client_id":"id-7","client_secret":"shh"}}`)}
	r.Click("From the file Google gave…")
	r.Until("the ID", func() bool { return !r.Off("Sign in") })
	r.Shots("connectors-google")
	r.Click("Sign in")
	r.Settle()
	r.Called("SignInConnector gmail id-7")
	if o := r.Sys.Opened(); len(o) != 2 || o[1] != "https://accounts.example.com/" {
		t.Errorf("opened %q", o)
	}
	r.Until("signed in", func() bool { return r.HasText("You're signed in. The sign-in stays on this computer, in agentyard's folder.") })
}

func TestAddAScript(t *testing.T) {
	r := open(t)
	r.Sys.Files = []string{write(t, "bad.lua", `connector {`)}
	r.Click("Add a script…")
	r.Until("why not", func() bool { return r.HasText("connector:1") || r.HasText("unexpected") })
	r.Sys.Files = nil // the picker was cancelled
	r.Click("Add a script…")
	r.Settle()
	r.Has("GitHub")

	r.Sys.Files = []string{write(t, "weather.lua", `connector { name = "weather", title = "Weather", about = "What it's like outside", hosts = { "api.weather.example" } }
tool { name = "now", access = "read", posts = true, about = "The weather now", run = function() end }`)}
	r.Click("Add a script…")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Has("It calls api.weather.example.", "The weather now (Its script says that it only reads, though it sends with POST.)")
	r.Shots("connectors-review")
	r.Click("Cancel")
	r.Settle()
	r.Hasnt("Weather")
	r.Click("Add a script…")
	r.Until("the review", func() bool { return r.HasText("Add this connector?") })
	r.Click("Add")
	r.Until("it's there", func() bool { return r.HasText("What it's like outside") })
	r.Called("AddConnector weather")
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Click("Remove Weather")
	r.Until("it's gone", func() bool { return !r.HasText("What it's like outside") })
	r.Called("RemoveConnector weather")
}
