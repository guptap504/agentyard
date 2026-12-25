package add_test

import (
	"slices"
	"testing"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// inSpace opens the form for devbox, where this computer has a folder of its
// own; change says what logins there are.
func inSpace(t *testing.T, change func(v *core.Machine, l *core.Login)) *uitest.Rig {
	r := rig(t, func(m *coretest.Mesh) {
		m.Hosts[0].Space = "~/.agentyard-k3x9qa"
		v := m.Machines["devbox"]
		v.Space, v.Forwards, v.ForwardFrom, v.Logins = "~/.agentyard-k3x9qa", true, "studio", slices.Clone(v.Logins)
		for i := range v.Logins {
			l := &v.Logins[i]
			l.Known, l.Here, l.Theirs, l.CanForward, l.Forwarding, l.ForwardFrom = true, false, true, true, true, "studio"
			change(&v, l)
		}
		m.Machines["devbox"] = v
	})
	r.App.AddProject.Set(&app.AddProject{Host: "devbox"})
	r.Settle()
	r.Fill("Folder", "~/shop")
	return r
}

// On somebody's machine an agent uses this computer's login, with no question,
// and its owner's only if that's chosen.
func TestSpaceLogin(t *testing.T) {
	r := inSpace(t, func(*core.Machine, *core.Login) {})
	r.Has("Login: studio's login")
	r.Hasnt("no login yet", "Choose how it logs in first.")
	r.Click("Isolation & login")
	r.Has("Use studio's login", "Use the login that's on devbox", "billed as them")
	r.Shots("add-space-login")
	r.Click("Add and start")
	r.Called("Add shop")
	if v := settings(r, "shop@devbox"); v.Auth != "" {
		t.Errorf("settings %+v", v)
	}
	r = inSpace(t, func(*core.Machine, *core.Login) {})
	r.Click("Isolation & login")
	r.Click("Use the login that's on devbox")
	r.Click("Agent")
	r.Has("the login of devbox's owner")
	r.Click("Add and start")
	r.Called("Add shop")
	if v := settings(r, "shop@devbox"); v.Auth != "reuse" {
		t.Errorf("settings %+v", v)
	}
}

// With no login on this computer the form says so and offers its sign-in. It
// can be added all the same, and doesn't take the owner's by itself.
func TestSpaceWithNoLogin(t *testing.T) {
	r := inSpace(t, func(_ *core.Machine, l *core.Login) {
		l.CanForward, l.Forwarding, l.Detail = false, false, "not signed in on studio"
	})
	r.Has("Login: none yet, you sign in to ")
	r.Click("Isolation & login")
	r.Has("Sign in on "+forms.Here()+"…", "Not available yet: studio has no ", "Use the login that's on devbox")
	r.Hasnt("Sign in on devbox…")
	r.Shots("add-space-nologin")
	if r.Off("Add and start") {
		t.Error("it can't be added")
	}
	r.Click("Add and start")
	r.Called("Add shop")
	if v := settings(r, "shop@devbox"); v.Auth != "" {
		t.Errorf("settings %+v", v)
	}
	// Nobody is signed in there either: that one can't be chosen.
	r = inSpace(t, func(_ *core.Machine, l *core.Login) { l.CanForward, l.Forwarding, l.Theirs = false, false, false })
	r.Click("Isolation & login")
	r.Has("devbox isn't signed in to ")
	if r.Off("Add and start") {
		t.Error("a machine with no login on either side can't have an agent")
	}
}

// This computer's logins turned off for the machine: the form asks, and
// neither lends one nor takes the owner's unasked.
func TestSpaceNotLent(t *testing.T) {
	r := inSpace(t, func(v *core.Machine, l *core.Login) { v.Forwards, l.Forwarding = false, false })
	r.Click("Isolation & login")
	r.Has("Agents on devbox don't use studio's logins: turn that on, or choose how this agent logs in.")
	r.Shots("add-space-notlent")
	r.Click("Add and start")
	if r.Daemon.Called("Add shop") {
		t.Fatal("added with no login chosen")
	}
	r.Click("Use studio's logins on devbox")
	r.Called("ForwardLogin devbox true")
}

// A login that some models do without: with none chosen the harness may take
// one of those, which the form says, with the way to choose.
func TestFreeModelSaid(t *testing.T) {
	const says = "may take a free one, which doesn't use this login."
	free := func(_ *core.Machine, l *core.Login) { l.Optional = []string{"free/"} }
	r := inSpace(t, free)
	r.Has("No model chosen: ", says)
	r.Shots("add-free-model")
	r.Click("Choose a model")
	r.Fill("Model", "big-one")
	r.Hasnt(says)
	r = inSpace(t, func(*core.Machine, *core.Login) {})
	r.Hasnt(says)
}

func TestSetupCommand(t *testing.T) {
	for want, m := range map[string]core.Machine{
		"~/.agentyard/bin/agentyard setup && ~/.agentyard/bin/agentyard daemon restart":                                               {OS: "linux"},
		"~/.agentyard-k3x9qa/bin/agentyard setup && ~/.agentyard-k3x9qa/bin/agentyard daemon restart":                                 {OS: "darwin", Space: "~/.agentyard-k3x9qa"},
		`%USERPROFILE%\.agentyard-k3x9qa\bin\agentyard.exe setup && %USERPROFILE%\.agentyard-k3x9qa\bin\agentyard.exe daemon restart`: {OS: "windows", Space: "~/.agentyard-k3x9qa"},
	} {
		if got := forms.SetupCommand(m); got != want {
			t.Errorf("%s\nnot %s", got, want)
		}
	}
}
