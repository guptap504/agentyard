package agent_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/signin"
	"github.com/guptap504/agentyard/internal/state"
)

func needs(agent string) *signin.Need {
	return &signin.Need{Agent: agent, Harness: "codex", Label: "Codex", State: signin.Missing, OS: "darwin",
		Places:  []harness.Place{{Kind: harness.PlaceFile, Name: "/Users/me/.codex/auth.json"}, {Kind: harness.PlaceItem, Name: "Codex Auth", Store: "macOS Keychain"}, {Kind: harness.PlaceEnv, Name: "OPENAI_API_KEY"}},
		Command: "/Users/me/.agentyard/runtime/bin/codex login", AgentHow: "Sign in on the screen Codex shows in its window."}
}

func lacking(t *testing.T, change func(*signin.Need)) *uitest.Rig {
	t.Helper()
	was := app.SignInEvery
	app.SignInEvery = 20 * time.Millisecond
	t.Cleanup(func() { app.SignInEvery = was })
	r := uitest.New(t)
	n := needs("billing")
	if change != nil {
		change(n)
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Needs = map[string]*signin.Need{"billing": n}
		own := *n
		own.Agent = ""
		m.Needs["codex"] = &own
	})
	r.Go("billing")
	return r
}

func calls(r *uitest.Rig, words ...string) string {
	var out []string
	for _, c := range r.Daemon.Calls() {
		w, _, _ := strings.Cut(c, " ")
		for _, x := range words {
			if w == x {
				out = append(out, c)
			}
		}
	}
	return strings.Join(out, "; ")
}

const title = "No Codex login was found on this Mac"

func ask(r *uitest.Rig) {
	r.T.Helper()
	r.Click("Start billing")
	r.Has(title, "/Users/me/.codex/auth.json", "Codex Auth in the macOS Keychain", "$OPENAI_API_KEY in your login shell", "/Users/me/.agentyard/runtime/bin/codex login")
	time.Sleep(750 * time.Millisecond) // it takes no press at once
	r.Settle()
}

func (f run) set(r *uitest.Rig) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		if x := m.SignIns["codex"]; x != nil {
			x.Exited, x.Code, x.Found = f.exited, f.code, f.found
			if f.found != "" {
				m.Needs = nil
			}
		}
	})
}

type run struct {
	exited bool
	code   int
	found  string
}

func TestSignInThenStart(t *testing.T) {
	r := lacking(t, nil)
	ask(r)
	if got := calls(r, "Open", "SignIn"); got != "" {
		t.Fatalf("before an answer: %s", got)
	}
	r.Shots("signin-ask")
	r.Click("Sign in on this Mac")
	r.Until("its terminal", func() bool { return len(r.Terms) > 0 })
	r.Has("Sign in to Codex on this Mac", "Finish in the browser it opens.", "Stop signing in")
	r.Shots("signin-terminal")
	// Esc is the terminal's.
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Has("Stop signing in")
	// The key that closes a tab is the way out, back to the choices, wherever
	// the keyboard is.
	for range 3 {
		r.Key(ui.Shift, ui.KeyTab)
	}
	r.Press(keys.CloseWindow)
	r.Settle()
	r.Has(title)
	if !r.Terms[0].Closed {
		t.Error("its terminal stays")
	}
	r.Click("Sign in on this Mac")
	r.Until("another terminal", func() bool { return len(r.Terms) > 1 })
	run{exited: true, found: "~/.codex/auth.json"}.set(r)
	r.Until("billing starts", func() bool { return strings.HasSuffix(calls(r, "Open"), "Open billing") })
	r.Settle()
	r.Hasnt("Sign in to Codex on this Mac")
	r.Has("Signed in to Codex on this Mac")
	r.Shots("signin-done")
	if got := calls(r, "SignIn"); got != "SignIn start codex; SignIn end codex; SignIn start codex; SignIn end codex" {
		t.Errorf("%s", got)
	}
	if !r.Terms[1].Closed {
		t.Error("its terminal stays")
	}
}

// The choices a stopped sign-in goes back to may be old: it says when it
// couldn't look again.
func TestSignInStoppedUnseen(t *testing.T) {
	r := lacking(t, nil)
	ask(r)
	r.Click("Sign in on this Mac")
	r.Until("its terminal", func() bool { return len(r.Terms) > 0 })
	r.Settle()
	r.Daemon.Fail("SignIn", errors.New("devbox is away"))
	r.Click("Stop signing in")
	r.Settle()
	r.Has(title, "Couldn't look for the login again: devbox is away")
}

// Signing in to a harness that isn't here installs it first, which the dialog
// says and shows: it takes a minute.
func TestSignInInstallsFirst(t *testing.T) {
	r := lacking(t, func(n *signin.Need) { n.NotInstalled = true })
	ask(r)
	r.Hasnt("Installing Codex")
	release := r.Daemon.Hold("SignIn")
	defer release()
	if err := r.Tester.Click("Sign in on this Mac"); err != nil {
		t.Fatal(err)
	}
	r.Frame()
	r.Has("Installing Codex on this Mac, then its sign-in opens here…")
	r.Daemon.Push(progress.Event{Time: time.Now(), Agent: "Codex", Op: progress.OpSetup, Step: "codex", Status: progress.Info, Msg: "downloading Codex 1.2.3", Bytes: &progress.Bytes{Done: 5e6, Total: 10e6}})
	until(r, "ownloading Codex 1.2.3")
	r.Shots("signin-installs")
	release()
	r.Until("its terminal", func() bool { return len(r.Terms) > 0 })
	r.Hasnt("Installing Codex")
}

func TestSignInThatFails(t *testing.T) {
	r := lacking(t, nil)
	ask(r)
	r.Click("Sign in on this Mac")
	r.Until("its terminal", func() bool { return len(r.Terms) > 0 })
	run{exited: true}.set(r)
	r.Until("said", func() bool {
		_, ok := r.Tester.Find("The sign-in ended, and there's still no login that agents can use.")
		return ok
	})
	r.Settle()
	r.Shots("signin-none")
	r.Click("Back")
	r.Has(title)
	if calls(r, "Open") != "" {
		t.Error("it started")
	}
	r.Daemon.Fail("SignIn", errors.New("installing Codex: no network"))
	r.Click("Sign in on this Mac")
	r.Has("installing Codex: no network")
	r.Daemon.Fail("SignIn", nil)
	r.Click("Cancel")
	r.Hasnt(title)
	r.Has("Start billing")
	if calls(r, "Open") != "" {
		t.Error("cancelled, and it started")
	}
}

func TestSignInElsewhereGoesOn(t *testing.T) {
	r := lacking(t, nil)
	ask(r)
	time.Sleep(100 * time.Millisecond)
	r.Settle()
	r.Daemon.Update(func(m *coretest.Mesh) { m.Seen, m.Needs = "changed", nil })
	r.Until("billing starts", func() bool { return calls(r, "Open") == "Open billing" })
}

func TestSignInForThisAgent(t *testing.T) {
	r := lacking(t, nil)
	ask(r)
	r.Click("Sign in for this agent only")
	r.Settle()
	if got := calls(r, "OwnLogin", "Open", "SignIn"); got != "OwnLogin billing codex; Open billing" {
		t.Errorf("%s", got)
	}
	r = lacking(t, func(n *signin.Need) { n.AgentHow, n.AgentWhy = "", "It can't be kept in a sandbox yet" })
	ask(r)
	r.Has("Not for this agent only", "It can't be kept in a sandbox yet.")
	if _, ok := r.Find("Sign in for this agent only"); ok {
		t.Error("offered though it can't be")
	}
	r.Shots("signin-not-agent")
}

func TestSignInWithAProvider(t *testing.T) {
	r := lacking(t, func(n *signin.Need) {
		n.State, n.Detail = signin.Unusable, "it signs in to acme, which agentyard doesn't swap keys for"
		n.Pick = []harness.SignInPick{{ID: "anthropic", Label: "Anthropic"}, {ID: "openai", Label: "OpenAI"}}
	})
	r.Click("Start billing")
	r.Has("The Codex login on this Mac can't be reused", "It signs in to acme, which agentyard doesn't swap keys for", "Provider", "Anthropic")
	r.Shots("signin-provider")
	time.Sleep(750 * time.Millisecond)
	r.Settle()
	r.Click("Sign in on this Mac")
	if got := calls(r, "SignIn"); got != "SignIn start codex anthropic" {
		t.Errorf("%s", got)
	}
}

// A start that waits, and an agent at its own sign-in screen, say so.
func TestLoginSaidOnItsPage(t *testing.T) {
	r := lacking(t, nil)
	r.Daemon.SetState("billing", state.Error, string(state.ReasonNoLogin))
	r.Daemon.Update(func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			c := &m.Snap.Cards[i]
			switch c.Address {
			case "billing":
				c.StartError = "No Codex login was found on this Mac. Looked in: ~/.codex/auth.json"
			case "api":
				why := string(state.ReasonSignIn)
				c.State, c.StateReason = state.Blocked, &why
			}
		}
	})
	r.Refresh()
	r.Has(title, "Looked in: ~/.codex/auth.json", "It starts by itself once the login is there.")
	r.Shots("signin-page")
	r.Click("Sign in…")
	r.Has("Sign in for this agent only")
	r.Click("Cancel")
	r.Go("api")
	r.Has("api waits for you to sign in, in its window below.", "That login is for this agent alone: no other agent gets it.")
	r.Shots("signin-strip")
}

// One whose harness has no sign-in screen says how all the same, before
// anything is asked of it, until it's done.
func TestNotSignedInYet(t *testing.T) {
	r := lacking(t, nil)
	how := func(text string) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Cards {
				if m.Snap.Cards[i].Address == "api" {
					m.Snap.Cards[i].State, m.Snap.Cards[i].StateReason, m.Snap.Cards[i].SignIn = state.Idle, nil, text
				}
			}
		})
		r.Refresh()
	}
	how("Type /login in its window and choose the provider.")
	r.Go("api")
	r.Has("api isn't signed in yet: do that before you ask it anything.", "Type /login in its window and choose the provider.")
	r.Shots("signin-first")
	// While it's built or starts there's no window to sign in in.
	for _, st := range []state.State{state.Building, state.Starting} {
		r.Daemon.SetState("api", st, "")
		r.Refresh()
		r.Hasnt("isn't signed in yet")
	}
	how("Type /login in its window and choose the provider.")
	r.Has("api isn't signed in yet: do that before you ask it anything.")
	how("")
	r.Hasnt("isn't signed in yet")
}

func TestOwnLoginIsAskedOnce(t *testing.T) {
	r := lacking(t, nil)
	own := func(on bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Cards {
				if m.Snap.Cards[i].Address == "api" {
					m.Snap.Cards[i].OwnLogin = on
				}
			}
		})
		r.Refresh()
	}
	own(true)
	r.Go("api")
	const said = "api was signed in to in its window. No other agent gets that login."
	r.Has(said)
	r.Shots("signin-own")
	r.Click("Not now")
	r.Hasnt(said)
	r.Go("billing")
	r.Go("api")
	r.Hasnt(said)
	own(false)
	own(true) // another one
	r.Has(said)
	r.Click("For this agent only")
	r.Settle()
	r.Hasnt(said)
	if got := calls(r, "OwnLogin"); !strings.HasPrefix(got, "OwnLogin api ") {
		t.Errorf("%s", got)
	}
}

func TestRefusedLoginIsSignedInAgain(t *testing.T) {
	r := lacking(t, nil)
	r.Daemon.Update(func(m *coretest.Mesh) { m.Needs = nil })
	r.Daemon.SetState("api", state.Blocked, string(state.ReasonLoginRefused))
	r.Refresh()
	r.Go("api")
	r.Has("The login api reuses was refused.")
	r.Shots("signin-refused")
	r.Click("Sign in again…")
	r.Has("was refused", "Agents that reuse it can't start without it.")
	r.Hasnt("Sign in for this agent only") // it's the machine's
	r.Click("Cancel")

	// And one that ended at launch for it.
	r.Daemon.SetState("billing", state.Error, string(state.ReasonLoginRefused))
	r.Daemon.Update(func(m *coretest.Mesh) {
		card(m, "billing").StartError = "the harness exited at launch: unauthorized (401)"
	})
	r.Refresh()
	r.Go("billing")
	r.Has("The login billing reuses was refused", "The harness exited at launch: unauthorized (401)", "Sign in again…")
	r.Shots("signin-refused-launch")
}

// The machines' and forms' logins ask over the sheet or dialog they're in.
func TestSignInFromSettings(t *testing.T) {
	r := lacking(t, nil)
	r.Daemon.Update(func(m *coretest.Mesh) {
		x := m.Machines[""]
		for i := range x.Logins {
			x.Logins[i].Here, x.Logins[i].Known, x.Logins[i].Detail = false, true, "no login"
			m.Needs[x.Logins[i].Harness] = m.Needs["codex"]
		}
		m.Machines[""] = x
	})
	r.App.AgentSettings.Set(&app.AgentSettings{Agent: "billing"})
	r.Settle()
	r.Click("Isolation & login")
	r.Click("Sign in on " + forms.Here() + "…")
	r.Has(title)
	r.Shots("signin-over-settings")
	time.Sleep(750 * time.Millisecond)
	r.Settle()
	r.Click("Cancel")
	r.Hasnt(title)
	r.Has("Isolation & login")
}

// Residents that lack the same login ask about it once: cancelled, none of
// that harness starts.
func TestResidentsAskOnce(t *testing.T) {
	r := uitest.New(t)
	n := 0
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Needs = map[string]*signin.Need{}
		for i := range m.Snap.Cards {
			c := &m.Snap.Cards[i]
			if c.Host == nil && c.Lifecycle == "resident" && (c.State == state.Stopped || c.State == state.Error) {
				c.Harness = "codex"
				m.Needs[c.Address] = needs(c.Address)
				n++
			}
		}
	})
	r.Refresh()
	if n < 2 {
		t.Fatalf("the sample has %d to start", n)
	}
	r.App.StartResidents()
	r.Settle()
	r.Has(title)
	r.Click("Cancel")
	r.Hasnt(title)
	if got := calls(r, "Start", "Open"); got != "" {
		t.Errorf("started: %s", got)
	}
}

// A start that fails for something else says so, beside the login's note.
func TestStartFailsBesideTheLogin(t *testing.T) {
	r := lacking(t, nil)
	const lacks = "No Codex login was found on this Mac. Looked in: ~/.codex/auth.json"
	r.Daemon.SetState("billing", state.Error, string(state.ReasonNoLogin))
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Needs = nil
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "billing" {
				c.StartError = lacks
			}
		}
	})
	r.Refresh()
	for _, method := range []string{"RepoSpec", "Open"} {
		r.Daemon.Fail(method, errors.New("the disk is on fire"))
		r.Click("Start billing")
		r.Settle()
		r.Has("the disk is on fire")
		r.Daemon.Fail(method, nil)
	}
	r.Daemon.Fail("Open", errors.New("start failed: "+lacks))
	r.Click("Start billing")
	r.Settle()
	r.Hasnt("start failed: ", "disk is on fire") // the note has it
}

// An agent on a server whose login is this computer's, which has ended.
func TestLoginOfAnotherComputerEnded(t *testing.T) {
	r := lacking(t, nil)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Needs = nil
		c := card(m, "api")
		c.State, c.StateReason, c.LoginEnded = state.Error, nil, "laptop"
	})
	r.Refresh()
	r.Go("api")
	r.Has("api uses laptop's login, and that has ended.", "Sign in again on laptop, not in the window below.")
	r.Hasnt("Sign in again…") // it's another one's
	r.Daemon.Update(func(m *coretest.Mesh) { card(m, "api").LoginEnded = "" })
	r.Refresh()
	r.Hasnt("that has ended.")
}
