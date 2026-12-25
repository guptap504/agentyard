package forms_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
)

func fresh(t *testing.T, change func(*coretest.Mesh)) *uitest.Rig {
	m := coretest.Sample()
	m.Snap.Tasks, m.Snap.Cards = nil, nil
	if change != nil {
		change(m)
	}
	return uitest.New(t, uitest.Options{Mesh: m, Width: 1320, Height: 1100})
}

func TestNewComputer(t *testing.T) {
	r := fresh(t, nil)
	r.Has("No projects yet.", "run in isolation: smolvm microVM", "Logins agents here can reuse", "Nothing is copied out of them")
	r.Shots("new")
	r.Click("Use another machine…")
	r.Has("SSH host")
	r.App.AddMachine.Set(nil)
	r.Settle()
	r.Click("Choose a folder…")
	r.Has("Add a project", "Folder")
}

// Windows with its hypervisor platform off: plainly no isolation, and the
// administrator's command to run by hand.
func TestHypervisorOff(t *testing.T) {
	r := fresh(t, func(m *coretest.Mesh) {
		v := m.Machines[""]
		v.OS, v.Platform, v.Default = "windows", "Windows 11 on amd64", "none"
		v.Sandboxes[0].Available, v.Sandboxes[0].Why, v.Sandboxes[0].Upgrade = false, "the Windows Hypervisor Platform is off",
			&ui.Upgrade{Command: setup.WHPUpgrade.Command, Then: setup.WHPUpgrade.Then, Gives: setup.WHPUpgrade.Gives, Restart: true}
		m.Machines[""] = v
	})
	r.Has("run with no isolation", "an agent runs as you", setup.WHPUpgrade.Command, "agentyard never runs an administrator's command itself.")
	r.Shots("new-whp")
	if r.Daemon.Called("Recheck") {
		t.Error("it set up again by itself")
	}
}

// smolvm missing with nothing an administrator could do: why, and setting up
// again, which finds it.
func TestNoSmolvm(t *testing.T) {
	r := fresh(t, func(m *coretest.Mesh) {
		v := m.Machines[""]
		v.Default = "none"
		v.Sandboxes[0].Available, v.Sandboxes[0].Why = false, "its download failed: no connection"
		m.Machines[""] = v
		m.Recheck = func(m *coretest.Mesh) string {
			v := m.Machines[""]
			v.Default, v.Sandboxes[0].Available, v.Sandboxes[0].Why = "vm", true, ""
			m.Machines[""] = v
			return "Agents here can run in microVMs now."
		}
	})
	r.Has("smolvm microVM isn't usable", "Its download failed: no connection.")
	r.Shots("new-no-smolvm")
	r.Click("Check again")
	r.Until("the setup", func() bool { return r.HasText("run in isolation: smolvm microVM") })
}

// A harness whose free models need no login says so where it has none.
func TestNoLoginNeeded(t *testing.T) {
	r := fresh(t, func(m *coretest.Mesh) {
		v := m.Machines[""]
		v.Logins = []ui.Login{{Harness: "opencode", Known: true, Optional: []string{"opencode/"}}, {Harness: "codex", Known: true}}
		m.Machines[""] = v
	})
	r.Has("OpenCode: no login yet; its free models work without one", "Codex CLI: no login yet")
	r.Hasnt("Codex CLI: no login yet; its")
}
