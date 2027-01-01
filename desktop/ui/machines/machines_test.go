package machines_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/forms"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/versions"
)

func rig(t *testing.T, change ...func(*coretest.Mesh)) *uitest.Rig {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	for _, fn := range change {
		fn(m)
	}
	r := uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1600})
	r.App.Show(app.View{Kind: app.Machines})
	r.Settle()
	return r
}

// details opens a machine's, "" this computer's.
func details(r *uitest.Rig, host string) {
	r.T.Helper()
	if host == "" {
		host = app.ThisComputer
	}
	r.App.HostSheet.Set(host)
	r.Settle()
}

// remove asks to remove devbox, in its details.
func remove(r *uitest.Rig) {
	r.T.Helper()
	details(r, "devbox")
	r.Click("Remove…")
}

func link(r *uitest.Rig, fn func(m *coretest.Mesh)) {
	r.Daemon.Update(fn)
	r.Refresh()
}

func TestList(t *testing.T) {
	r := rig(t)
	r.Has("This computer", "daemon running", "me@devbox.example.com", "linked · 18 ms", "2, 1 running", "no login yet for its agents")
	r.Hasnt("Ubuntu 26.04 on amd64")
	r.Shots("machines")
	r.Click("Details of devbox")
	r.Has("Ubuntu 26.04 on amd64", "infra@devbox", "None yet: sign in below", "sudo usermod -aG kvm $USER", "agentyard never runs an administrator's command itself.")
	r.Shots("machines-details")
	row, _ := r.AccessByRole(ui.RoleButton, "Details of This computer") // the next one, with the first still open over its right half
	r.ClickAt(ui.Point{X: row.Bounds.X + 60, Y: row.Bounds.Center().Y})
	r.Settle()
	r.Has("macOS on arm64", "Add an agent here")
	r.Hasnt("Ubuntu 26.04 on amd64")
	r.Shots("machines-details-here")
	r.Click("Check for updates…")
	if n := r.Sys.UpdateChecks(); n != 1 {
		t.Errorf("looked for an update %d times", n)
	}
	r.Sys.FindUpdate("1.1.0", time.Now())
	r.Settle()
	r.Has("1.0.0 · 1.1.0 is available", "Update to agentyard 1.1.0…")
	r.Shots("machines-details-here-update")
	r.Sys.InstallUpdate()
	r.Until("it's installed", func() bool { return r.HasText("Restart to finish updating") })
	r.ClickAt(ui.Point{X: row.Bounds.X + 60, Y: row.Bounds.Center().Y})
	r.Settle()
	r.Hasnt("Add an agent here")
	r.Click("Details of devbox")
	r.Click("Show infra@devbox")
	if v := r.App.View.Peek(); v.Agent != "infra@devbox" {
		t.Errorf("shows %+v", v)
	}
}

// What a machine's state is and, when ssh failed, why and what to do.
func TestTrouble(t *testing.T) {
	r := rig(t)
	details(r, "devbox")
	for err, want := range map[string][]string{
		"me@devbox.example.com: Permission denied (publickey).":                 {"didn't let you in", "ssh agent", "ssh -o BatchMode=yes me@devbox.example.com hostname"},
		"ssh: connect to host devbox port 22: Connection refused":               {"takes no ssh connections"},
		"ssh: Could not resolve hostname devbox: nodename nor":                  {"that this computer can find", "VPN"},
		"ssh: connect to host devbox port 22: Operation timed out":              {"doesn't answer"},
		"REMOTE HOST IDENTIFICATION HAS CHANGED! Host key verification failed.": {"its host key changed", "If you don't know why, don't connect."},
		"Host key verification failed.":                                         {"doesn't know me@devbox.example.com yet"},
		"bash: agentyard: command not found":                                    {"agentyard isn't on me@devbox.example.com any more"},
		"something nobody has seen":                                             {"something nobody has seen"},
	} {
		link(r, func(m *coretest.Mesh) { m.Snap.Links[0].Up, m.Snap.Links[0].LastError = false, err })
		r.Has(append(want, "not linked since", err)...)
		if strings.Contains(err, "publickey") {
			r.Shots("machines-trouble")
		}
	}
	if !r.Off("Add a project") {
		t.Error("a project can be added on a machine that isn't linked")
	}
	link(r, func(m *coretest.Mesh) { m.Snap.Links = nil })
	r.Has("linking…")
}

func TestOutdated(t *testing.T) {
	r := rig(t)
	link(r, func(m *coretest.Mesh) { m.Snap.Links[0].Outdated, m.Snap.Links[0].Outbox = true, 2 })
	r.Has("runs an older agentyard (0.8.5) than this app")
	details(r, "devbox")
	r.Has("devbox runs an older agentyard (0.8.5) than this app", "its agents keep running", "2 messages to deliver when it's linked")
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.HostSteps = []progress.Event{{Step: "copy", Status: progress.Start, Msg: "copying agentyard"}}
	})
	release := r.Daemon.Hold("AddHost")
	if err := r.Tester.Click("Update"); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		r.App.Drain()
		r.Frame()
	}
	r.Has("Updating devbox", "so far", "You can close this")
	release()
	r.Until("the update", func() bool { return r.HasText("devbox is up to date") })
	r.Called("AddHost devbox")
	r.Hasnt("Add a project on devbox, ")
	r.Click("Done")
	r.Hasnt("devbox is up to date")
}

// The servers in ~/.ssh/config are offered by name: the ones added already
// marked, and of many those like what's typed.
func TestServersOffered(t *testing.T) {
	r := rig(t)
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Has("Servers named in ~/.ssh/config.", "added")
	if !r.Off("Use devbox") || r.Off("Use buildbox") {
		t.Error("only the one that isn't added can be chosen")
	}
	r = rig(t, func(m *coretest.Mesh) {
		m.Targets = nil
		for i := range 40 {
			m.Targets = append(m.Targets, core.SSHTarget{Alias: fmt.Sprintf("node-%02d", i)})
		}
	})
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Has("Servers named in ~/.ssh/config: 40, type to find one.", "node-11")
	r.Hasnt("node-12")
	r.Fill("SSH host", "33")
	r.Hasnt("node-01")
	r.Click("Use node-33")
	r.Has("name@node-33", "node-33", "node-01") // chosen: it stays, and others are there again
	r.Shots("machine-servers")
	r = rig(t, func(m *coretest.Mesh) { m.Targets = nil })
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Hasnt("Servers named in")
	r.Has("SSH host")
}

func TestAdd(t *testing.T) {
	r := rig(t)
	r.App.AddMachine.Set(&app.AddMachine{})
	r.Settle()
	r.Has("What it does there, as you", "Set up as your user there, never as root.")
	if !r.Off("Set it up") {
		t.Error("it can be set up with no host")
	}
	r.Fill("SSH host", "me@new box")
	r.Has("An ssh host has no spaces")
	r.Fill("SSH host", "me@web.example.com")
	r.Has("web is already an agent's name here")
	if !r.Off("Set it up") {
		t.Error("it can be set up under an agent's name")
	}
	// Another machine's agent too: etl@etl reads as one thing, and the
	// backend refuses it.
	for name, want := range map[string]string{"etl": "etl is already an agent's name on devbox", "infra": "infra is already an agent's name on devbox", "lead": "lead is already an agent's name here"} {
		r.Fill("Name", name)
		r.Has(want)
		if !r.Off("Set it up") {
			t.Errorf("it can be set up under the name %s", name)
		}
	}
	r.Fill("SSH host", "me@etl.example.com") // the name it gets from the host
	r.Fill("Name", "")
	r.Has("etl is already an agent's name on devbox")
	r.Fill("SSH host", "me@web.example.com")
	r.Fill("Name", "local")
	r.Has("local means this computer")
	r.Fill("Name", "devbox")
	r.Has("devbox is another machine here already")
	r.Fill("Name", "")
	r.Click("Use buildbox")
	r.Has("name@buildbox")
	r.Shots("machine-add")
	r.Daemon.Fail("AddHost", errors.New("ssh buildbox: Permission denied (publickey)"))
	r.Click("Set it up")
	r.Has("buildbox isn't set up", "buildbox didn't let you in", "Permission denied (publickey)")
	r.Shots("machine-failed")
	r.Click("Back")
	r.Has("SSH host", "name@buildbox")
	r.Daemon.Fail("AddHost", nil)
	r.Click("Set it up")
	r.Has("buildbox is set up", "Isolation", "Logins")
	r.Shots("machine-done")
	r.Click("Add a project on buildbox")
	if q := r.App.AddProject.Peek(); q == nil || q.Host != "buildbox" {
		t.Errorf("asks for %+v", q)
	}
}

// Closing the dialog leaves a setup running; Stop ends it, and says how to
// carry on.
func TestLeaveAndStop(t *testing.T) {
	r := rig(t)
	frames := func() {
		for range 5 {
			r.App.Drain()
			r.Frame()
		}
	}
	start := func() func() {
		r.App.AddMachine.Set(&app.AddMachine{Target: "buildbox"})
		r.Settle()
		release := r.Daemon.Hold("AddHost")
		if err := r.Tester.Click("Set it up"); err != nil {
			t.Fatal(err)
		}
		frames()
		return release
	}
	click := func(label string) {
		t.Helper()
		if err := r.Tester.Click(label); err != nil {
			t.Fatal(err)
		}
		frames()
	}
	release := start()
	click("Continue in the background")
	r.Frame()
	if r.App.AddMachine.Peek() != nil {
		t.Fatal("still open")
	}
	r.Has("Setting up buildbox")
	r.Shots("machine-background")
	click("Show the setup of buildbox")
	r.Has("You can close this")
	click("Continue in the background")
	release()
	r.Until("the setup", func() bool { return r.HasText("buildbox is set up") })
	r.Click("Dismiss the setup of buildbox")

	release = start()
	click("Stop")
	r.Until("it to stop", func() bool { return r.HasText("Stopped: buildbox isn't finished") })
	r.Has("steps already done are skipped")
	release()
	r.Click("Try again")
	r.Has("buildbox is set up")
}

func TestRemove(t *testing.T) {
	r := rig(t)
	r.Sys.Answer = func(q native.Question) int { return q.Cancel }
	remove(r)
	if q := r.Sys.Asked(); len(q) != 1 || !strings.Contains(q[0].Detail, "Nothing changes on devbox") {
		t.Fatalf("asked %+v", q)
	}
	if r.Daemon.Called("RemoveHost devbox") {
		t.Fatal("removed without a yes")
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.App.HostSheet.Set("") // it's over the row's middle
	r.Settle()
	r.Choose("Details of devbox", "Remove…")
	r.Called("RemoveHost devbox")
	r.Has("No other machines yet")
	r.Hasnt("Find by name, address, state or agent")
	if r.App.HostSheet.Peek() != "" {
		t.Error("the details of a machine that's gone stay open")
	}
	r.Shots("machines-none")
}

func TestSheet(t *testing.T) {
	r := rig(t)
	details(r, "devbox")
	r.Has("Ubuntu 26.04 on amd64", "its default", "How should its agents sign in?", "Never a refresh token")
	r.Shots("machine-sheet")
	r.Click("Use " + forms.Here() + "'s logins")
	r.Called("ForwardLogin devbox true")
	r.Hasnt("How should its agents sign in?")
	r.Daemon.Fail("ForwardLogin", errors.New("mesh.yaml is read-only"))
	r.Click("Log in on that machine")
	r.Has("mesh.yaml is read-only")
	r.Has("Its own, else this computer's")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	r.Daemon.Fail("Machine", errors.New("devbox isn't linked"))
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Has("devbox isn't linked", "Ask again")

	// It's linked a moment later: nothing to press.
	link := func(up bool) {
		r.Daemon.Update(func(m *coretest.Mesh) {
			for i := range m.Snap.Links {
				if m.Snap.Links[i].Host == "devbox" {
					m.Snap.Links[i].Up = up
				}
			}
		})
		r.Refresh()
		r.Settle()
	}
	link(false)
	r.Daemon.Fail("Machine", nil)
	r.Has("show here once it's linked")
	r.Hasnt("Ask again", "its default")
	link(true)
	r.Hasnt("Ask again")
	r.Has("its default")
}

// What a machine's agents run in by default is chosen in its details, and told
// wherever it shows.
func TestDefaultIsolation(t *testing.T) {
	r := rig(t)
	for _, host := range []string{"", "devbox"} {
		details(r, host)
		r.Click("Default isolation")
		r.Shots("machine-default-choices")
		r.Click("No isolation")
		r.Called("DefaultIsolation " + host + " none")
		r.Has("run as you from their next start")
		r.Shots("machine-default-none")
		r.Daemon.Fail("DefaultIsolation", errors.New("mesh.yaml is read-only"))
		r.Click("Default isolation")
		r.Click("Automatic")
		r.Has("mesh.yaml is read-only", "run as you from their next start") // as it was
		r.Daemon.Fail("DefaultIsolation", nil)
		r.Click("Default isolation")
		r.Click("Automatic")
		r.Hasnt("mesh.yaml is read-only", "run as you from their next start")
		r.Key(0, ui.KeyEscape)
		r.Settle()
	}
	r.Daemon.Update(func(m *coretest.Mesh) {
		v := m.Machines["devbox"]
		v.CanChoose = false
		m.Machines["devbox"] = v
	})
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Has("too old to have its default chosen here")
}

// The guide to a permission starts on the user's click, and only then.
func TestMacPermissions(t *testing.T) {
	guided := 0
	r := uitest.New(t, uitest.Options{Width: 1320, Height: 1600})
	r.Daemon.Update(func(m *coretest.Mesh) { m.Snap.Tasks = nil })
	r.Sys.Guide = func(context.Context, native.Permission, string, string) (bool, error) { guided++; return true, nil }
	r.App.Show(app.View{Kind: app.Machines})
	details(r, "")
	r.Click("Screen Recording: off for agents without isolation")
	r.Has("Example Terminal", "can see your screen or control your Mac")
	if guided != 0 {
		t.Fatal("the guide started by itself")
	}
	r.Shots("machines-mac")
	r.Click("Turn on Screen Recording")
	if guided != 1 {
		t.Errorf("the guide ran %d times", guided)
	}
	// This app has it but the agents' app doesn't: by hand.
	r.Has("click +, choose Example Terminal")
	r.Click("Copy path")
	r.Daemon.Update(func(m *coretest.Mesh) { m.Mac.ScreenRecording = true })
	r.Click("Check the permissions again")
	r.Has("on for agents without isolation (via Example Terminal)")
}

// Agents there use another computer's logins until this one's user switches.
func TestSheetLentByAnother(t *testing.T) {
	r := rig(t, func(m *coretest.Mesh) {
		m.Hosts[0].ForwardLogin = true
		v := m.Machines["devbox"]
		v.Forwards, v.Logins = true, slices.Clone(v.Logins)
		for i := range v.Logins {
			l := &v.Logins[i]
			l.Here, l.CanForward, l.Forwarding, l.ForwardFrom, l.LentBy, l.Detail = false, true, true, "laptop", "laptop", "uses laptop's login"
		}
		m.Machines["devbox"] = v
	})
	details(r, "devbox")
	r.Has("Its own, else laptop's")
	r.Has("Agents there use laptop's logins", "They stay with laptop until you switch", "'s logins too", "uses laptop's login")
	r.Shots("machine-sheet-lent")
	r.Daemon.Fail("UseLogins", errors.New("devbox isn't linked"))
	r.Click("Use this computer's logins on devbox")
	r.Has("devbox isn't linked", "Agents there use laptop's logins")
	r.Daemon.Fail("UseLogins", nil)
	r.Click("Use this computer's logins on devbox")
	r.Called("UseLogins devbox")
	r.Hasnt("Agents there use laptop's logins", "uses laptop's login")

	// Not offered before this computer lends its own at all.
	r.Daemon.Update(func(m *coretest.Mesh) {
		v := m.Machines["devbox"]
		v.Forwards, v.Logins = false, slices.Clone(v.Logins)
		for i := range v.Logins {
			v.Logins[i].LentBy, v.Logins[i].ForwardFrom = "laptop", "laptop"
		}
		m.Machines["devbox"] = v
	})
	r.App.HostSheet.Set("")
	r.Settle()
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Has("Agents there use laptop's logins")
	r.Hasnt("Use this computer's instead", "How should its agents sign in?")
	r.Click("Lend " + forms.Here() + "'s logins too")
	r.Called("ForwardLogin devbox true")
}

// What each machine runs agents with: its version, whether it's the newest that
// works there, and a look for newer ones now. Coding agents aren't in it, nor is
// the browser.
func TestVersions(t *testing.T) {
	r := rig(t)
	first := versions.Status{Harness: "smolvm", Label: "smolvm"}
	// A line each at first, with what's wrong if anything is.
	details(r, "")
	r.Hasnt("Newest that works", "Check now")
	r.Has("1.0.2 waits: this computer's battery is low")
	r.Shots("machines-versions-closed")
	r.Click("Versions on " + forms.Here())
	r.Has("Check now", "up to date", "1.0.2 waits: this computer's battery is low")
	details(r, "devbox")
	r.Has("didn't pass")
	r.Click("Versions on devbox")
	r.Has(first.Label, "Newest that works", "1.45.4",
		"1.46.0 didn't pass: it starts a microVM; 1.45.4 stays in use")
	for _, h := range core.HarnessChoices() {
		r.Hasnt(h.Label + "'s version on devbox")
	}
	r.Shots("machines-versions")
	newer := []versions.Status{{Harness: first.Harness, Label: first.Label, Version: "1.46.1", State: versions.Current, Looked: time.Now()}}
	r.Daemon.Update(func(m *coretest.Mesh) { m.NewVersions = map[string][]versions.Status{"devbox": newer, "": newer} })
	release := r.Daemon.Hold("CheckVersions")
	_ = r.Tester.Click("Look for newer versions on devbox")
	for range 5 {
		r.App.Drain()
		r.Frame()
	}
	r.Has("checking")
	if !r.Off("Look for newer versions on devbox") {
		t.Error("the button pressed isn't busy")
	}
	release()
	r.Settle()
	r.Called("CheckVersions devbox")
	r.Has(first.Label + " 1.46.1")
	r.Hasnt("didn't pass", "checking")
	details(r, "")
	r.Click("Versions on " + forms.Here())
	r.Daemon.Fail("CheckVersions", errors.New("the daemon can't look for newer versions"))
	r.Click("Look for newer versions on " + forms.Here())
	r.Has("the daemon can't look for newer versions")
	r.Daemon.Fail("CheckVersions", nil)
	r.Click("Look for newer versions on " + forms.Here())
	r.Settle()
	r.Hasnt("1.45.4", "can't look for newer versions")

	// One to stay on, and back; a refusal leaves the menu as it was.
	r = rig(t)
	details(r, "")
	r.Click("Versions on " + forms.Here())
	menu := first.Label + "'s version on " + forms.Here()
	r.Click(menu)
	r.Has("the one in use now")
	r.Shots("machines-versions-menu")
	r.Click("Stay on 1.45.1")
	r.Called("UseVersion " + first.Harness + " 1.45.1")
	r.Has("Stay on 1.45.1", "you keep it at this version")
	r.Shots("machines-versions-kept")
	r.Daemon.Fail("UseVersion", errors.New("it hasn't passed its checks"))
	r.Click(menu)
	r.Click("Stay on 1.45.4")
	r.Has("Stay on 1.45.1", "it hasn't passed its checks")
	r.Hasnt("Stay on 1.45.4")
	r.Daemon.Fail("UseVersion", nil)
	r.Click(menu)
	r.Click("Newest that works")
	r.Has("Newest that works", "1.45.4")
	r.Hasnt("you keep it at this version")
	details(r, "devbox")
	r.Click("Versions on devbox")
	r.Click(first.Label + "'s version on devbox")
	r.Click("Stay on 1.45.1")
	r.Called("UseVersion devbox " + first.Harness + " 1.45.1")

	// An agentyard that's too old to say, or a machine without agents.
	r = rig(t, func(m *coretest.Mesh) {
		m.Snap.Versions = nil
		for _, host := range []string{"", "devbox"} {
			v := m.Machines[host]
			v.Versions, v.Available = nil, nil
			m.Machines[host] = v
		}
	})
	for _, host := range []string{"", "devbox"} {
		details(r, host)
		r.Hasnt("Versions", "Check now")
	}
}

// What no agent uses is in the list too: installed at a version of the
// user's choice before an agent needs it, and removed again.
func TestInstallAhead(t *testing.T) {
	r := rig(t)
	absent := versions.Status{Harness: "gvisor", Label: "gVisor"}
	here := func() []versions.Status { return r.App.Snap.Peek().Versions }
	details(r, "")
	r.Click("Versions on " + forms.Here())
	r.Has("Not used here", "not installed", "installed", "devcontainer CLI")
	r.Hasnt("browser", "ad blocker")
	r.Shots("machines-available")
	if r.Tester.Click("Install devcontainer CLI on "+forms.Here()) == nil || r.Tester.Click("Remove "+absent.Label+" from "+forms.Here()) == nil || r.Tester.Click("Remove smolvm from "+forms.Here()) == nil {
		t.Error("what setup put there can be installed, or what isn't there or is used removed")
	}

	// It fails, and works with the version that's chosen.
	r.Daemon.Fail("InstallVersion", errors.New("the network is away"))
	r.Click("Install " + absent.Label + " on " + forms.Here())
	r.Called("InstallVersion " + absent.Harness)
	r.Has("the network is away", "not installed")
	r.Shots("machines-available-failed")
	r.Daemon.Fail("InstallVersion", nil)
	r.Click(absent.Label + "'s version on " + forms.Here())
	r.Click("Stay on 20261201.0")
	release := r.Daemon.Hold("InstallVersion")
	_ = r.Tester.Click("Install " + absent.Label + " on " + forms.Here())
	r.Daemon.Update(func(m *coretest.Mesh) {
		v := m.Machines[""]
		v.Available = slices.Clone(v.Available)
		v.Available[0].State, v.Available[0].Doing = versions.Checking, "downloading it: 12.0 MB of 80.0 MB"
		m.Machines[""] = v
	})
	for end := time.Now().Add(5 * time.Second); !r.HasText("downloading it: 12.0 MB of 80.0 MB") && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r.App.Drain()
		r.Frame()
	}
	r.Has("downloading it: 12.0 MB of 80.0 MB")
	r.Shots("machines-available-installing")
	if !r.Off("Install " + absent.Label + " on " + forms.Here()) {
		t.Error("the button pressed isn't busy")
	}
	release()
	r.Settle()
	r.Called("InstallVersion " + absent.Harness + " 20261201.0")
	if !slices.ContainsFunc(here(), func(v versions.Status) bool { return v.Harness == absent.Harness && v.Kept }) {
		t.Errorf("installed: %+v", here())
	}
	r.Has("you keep it at this version")
	r.Shots("machines-available-installed")

	// Another version of one that no agent uses is installed when chosen.
	r.Click(absent.Label + "'s version on " + forms.Here())
	r.Click("Newest that works")
	r.Called("InstallVersion " + absent.Harness)
	r.Daemon.Fail("RemoveVersion", errors.New("an agent uses it"))
	r.Click("Remove " + absent.Label + " from " + forms.Here())
	r.Has("an agent uses it")
	r.Daemon.Fail("RemoveVersion", nil)
	r.Click("Remove " + absent.Label + " from " + forms.Here())
	r.Called("RemoveVersion " + absent.Harness)
	r.Has("Install " + absent.Label)

	// Another machine's, one with no agents.
	r = rig(t, func(m *coretest.Mesh) {
		v := m.Machines["devbox"]
		v.Versions = nil
		m.Machines["devbox"] = v
	})
	details(r, "devbox")
	r.Has("nothing in use yet")
	r.Click("Versions on devbox")
	r.Click("Install gVisor on devbox")
	r.Called("InstallVersion devbox gvisor")
}
