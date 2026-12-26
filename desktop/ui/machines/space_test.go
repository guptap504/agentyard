package machines_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/native"
	"github.com/guptap504/agentyard/desktop/ui/app"
)

const ours = "~/.agentyard-k3x9qa"

// spaced has devbox as a machine this computer has a folder of its own on.
func spaced(m *coretest.Mesh) {
	m.Hosts[0].Space, m.Hosts[0].ForwardLogin = ours, true
	v := m.Machines["devbox"]
	v.Space, v.Owner, v.Forwards, v.ForwardFrom = ours, true, true, "studio"
	v.Logins = slices.Clone(v.Logins)
	for i := range v.Logins {
		l := &v.Logins[i]
		l.Theirs, l.Here, l.CanForward, l.Forwarding, l.ForwardFrom = l.Harness == "claude", false, true, true, "studio"
	}
	m.Machines["devbox"] = v
	m.HostRemovals = map[string]core.HostRemoval{"devbox": {
		Space: ours, Bytes: 5 << 30, Logins: []string{"Claude Code"},
		Agents:    []core.RemovedAgent{{Name: "infra", Path: "/home/me/infra", Running: true}, {Name: "etl", Path: "/home/me/etl"}},
		Sandboxes: []core.RemovedSandbox{{Agent: "infra", Name: "ay-infra-1", Kind: "microVM", Bytes: 3 << 30}},
	}}
}

func removal(fn func(v *core.HostRemoval)) func(*coretest.Mesh) {
	return func(m *coretest.Mesh) {
		spaced(m)
		v := m.HostRemovals["devbox"]
		fn(&v)
		m.HostRemovals["devbox"] = v
	}
}

// Removing says what goes, by name and size, and does nothing before a yes.
func TestRemoveSpace(t *testing.T) {
	r := rig(t, spaced)
	r.Click("Remove devbox")
	r.Has("Remove devbox?", "deletes everything of yours on devbox", "It can't be undone.", "infra (running)", "etl", "With their conversations.",
		"MicroVM of infra, 3.", "Its copies of your logins: Claude Code", ours, "project folders stay as they are")
	r.Shots("machine-remove")
	r.Click("Cancel")
	r.Hasnt("Remove devbox?")
	if r.Daemon.Called("RemoveHost devbox") {
		t.Fatal("removed without a yes")
	}
	r.Click("Remove devbox")
	r.Click("Delete it all")
	r.Called("RemoveHost devbox")
	r.Has("devbox is removed", "No other machines yet")
	if len(r.Sys.Asked()) != 0 {
		t.Error("asked in a native question too")
	}
}

// A failure says why and can be tried again, from the same place.
func TestRemoveFails(t *testing.T) {
	r := rig(t, spaced)
	r.Daemon.Fail("RemoveHost", errors.New("stopping its agents: devbox went away"))
	r.Click("Remove devbox")
	r.Click("Delete it all")
	r.Has("devbox isn't removed", "It's still in your list.", "devbox went away")
	r.Shots("machine-remove-failed")
	r.Daemon.Fail("RemoveHost", nil)
	r.Click("Try again")
	r.Has("No other machines yet")

	// It couldn't say what's there: asked again, not removed unseen.
	r = rig(t, spaced)
	r.Daemon.Fail("HostRemoval", errors.New("no answer"))
	r.Click("Remove devbox")
	r.Has("no answer")
	r.Daemon.Fail("HostRemoval", nil)
	r.Click("Try again")
	r.Has("infra (running)")
	if r.Daemon.Called("RemoveHost devbox") {
		t.Fatal("removed before it said what goes")
	}
}

func TestRemoveUnreachable(t *testing.T) {
	const wipe = ours + "/bin/agentyard space remove --for k3x9qa"
	r := rig(t, removal(func(v *core.HostRemoval) {
		*v = core.HostRemoval{Space: ours, Unreachable: "ssh: connect to host devbox port 22: Operation timed out", Command: wipe}
	}))
	r.Click("Remove devbox")
	r.Has("devbox can't be reached", wipe, "Operation timed out", "Try to reach it again")
	r.Hasnt("Delete it all")
	r.Shots("machine-remove-unreachable")
	r.Click("Remove here only")
	r.Called("RemoveHost devbox here")
	r.Has("devbox is removed", ours+" is still on it. To delete it, run there: "+wipe)
}

func TestRemoveOther(t *testing.T) {
	r := rig(t, removal(func(v *core.HostRemoval) { v.Shared = []string{"Laptop"} }))
	r.Click("Remove devbox")
	r.Has("This computer leaves "+ours, "Laptop uses it too")
	r.Hasnt("Delete it all")
	r.Shots("machine-remove-shared")
	r = rig(t, removal(func(v *core.HostRemoval) { *v = core.HostRemoval{Space: ours, Gone: true} }))
	r.Click("Remove devbox")
	r.Has("isn't on devbox any more")
	r = rig(t, removal(func(v *core.HostRemoval) { v.Inside = []string{ours + "/work/shop"} }))
	r.Click("Remove devbox")
	r.Has("Move this out first", "work/shop")
	if !r.Off("Delete it all") {
		t.Error("a project folder can be deleted with it")
	}
}

// It goes on without its dialog, and says so when it fails there.
func TestRemoveInBackground(t *testing.T) {
	r := rig(t, spaced)
	r.Click("Remove devbox")
	release := r.Daemon.Hold("RemoveHost")
	r.Daemon.Fail("RemoveHost", errors.New("the network went"))
	click := func(label string) {
		t.Helper()
		if err := r.Tester.Click(label); err != nil {
			t.Fatal(err)
		}
		for range 5 {
			r.App.Drain()
			r.Frame()
		}
	}
	click("Delete it all")
	// Its first step comes from the removal itself, which has only begun.
	for range 2000 {
		if r.App.Drain(); r.HasText("Stopping its agents and its daemon") {
			break
		}
		r.Frame()
		time.Sleep(time.Millisecond)
	}
	r.Has("Removing devbox", "Stopping its agents and its daemon", "You can close this")
	r.Shots("machine-removing")
	click("Continue in the background")
	r.Hasnt("You can close this")
	release()
	r.Until("a word of it", func() bool { return r.HasText("devbox isn't removed") })
	r.Has("the network went")
}

// The sheet says where our folder is. Another's there is offered in small
// print, asked about once, and only while nothing of ours is there.
func TestSpaceSheet(t *testing.T) {
	r := rig(t, spaced)
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Has("Everything of yours there is in "+ours, "Its owner's own agentyard is left alone.", "Use studio's logins", "The login that's on the machine belongs to its owner")
	r.Shots("machine-sheet-space")
	others := []core.OtherSpace{{ID: "aaaaaa", Names: []string{"Ann's Mac"}, Used: time.Now()}, {ID: "bbbbbb", Names: []string{"Work"}, Used: time.Now().AddDate(0, 0, -1), Linked: true}}
	with := func(agents ...string) func(*coretest.Mesh) {
		return func(m *coretest.Mesh) {
			spaced(m)
			m.Hosts[0].Agents = agents
			v := m.Machines["devbox"]
			v.Others = others
			m.Machines["devbox"] = v
		}
	}
	r = rig(t, with("infra@devbox"))
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Hasnt("Also there")
	r = rig(t, with())
	r.App.HostSheet.Set("devbox")
	r.Settle()
	r.Has("Also there: the folder of Ann's Mac, last used today.")
	r.Hasnt("Work")
	r.Shots("machine-sheet-others")
	r.Sys.Answer = func(q native.Question) int { return q.Cancel }
	r.Click("Use the folder of Ann's Mac instead")
	if q := r.Sys.Asked(); len(q) != 1 || !strings.Contains(q[0].Detail, "This is the space of Ann's Mac. Use it only if that's your own other computer") {
		t.Errorf("asked %+v", q)
	}
	if r.Daemon.Called("AddHost devbox") {
		t.Fatal("switched without a yes")
	}
	r.Sys.Answer = func(native.Question) int { return 0 }
	r.Click("Use the folder of Ann's Mac instead")
	r.Called("AddHost devbox")
	if got := spaceOf(r.Daemon, "devbox"); got != "~/.agentyard-aaaaaa" {
		t.Errorf("it's in %q", got)
	}
}

func spaceOf(f *coretest.Fake, host string) (space string) {
	f.Update(func(m *coretest.Mesh) {
		for _, h := range m.Hosts {
			if h.Name == host {
				space = h.Space
			}
		}
	})
	return space
}

// A folder of our own needs no choice; the machine's own agentyard does.
func TestAddIntoSpace(t *testing.T) {
	r := rig(t)
	r.App.AddMachine.Set(&app.AddMachine{Target: "buildbox"})
	r.Settle()
	r.Has("Makes a folder there that's yours alone", "Removing the machine deletes that folder.")
	r.Click("Set it up")
	r.Has("buildbox is set up", "Everything of yours there is in "+ours)
	if got := spaceOf(r.Daemon, "buildbox"); got != ours {
		t.Errorf("it's in %q", got)
	}
	r = rig(t)
	r.App.AddMachine.Set(&app.AddMachine{Target: "buildbox"})
	r.Settle()
	r.Click("Use the agentyard that's already on that machine")
	r.Hasnt("Makes a folder there that's yours alone")
	r.Shots("machine-add-own")
	r.Click("Set it up")
	r.Has("buildbox is set up", "It uses buildbox's own agentyard, in ~/.agentyard")
	if got := spaceOf(r.Daemon, "buildbox"); got != "" {
		t.Errorf("it's in %q", got)
	}
	// Removing that one deletes nothing there, and asks as ever.
	r.Click("Done")
	r.Click("Remove buildbox")
	if q := r.Sys.Asked(); len(q) != 1 || !strings.Contains(q[0].Detail, "Nothing changes on buildbox") {
		t.Errorf("asked %+v", q)
	}
}
