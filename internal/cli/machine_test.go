package cli

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/ui"
)

func sandboxNamed(m ui.Machine, id string) ui.Sandbox {
	for _, s := range m.Sandboxes {
		if s.ID == id {
			return s
		}
	}
	return ui.Sandbox{}
}

// Each card that an admin step would make available carries its own
// command, never another sandbox's: a cloud VM with no /dev/kvm under
// Ubuntu's AppArmor rule must not show the runsc profile as the way to get
// microVMs.
func TestMachineCardsCarryTheirOwnAdminStep(t *testing.T) {
	apparmor := &setup.Upgrade{Command: "sudo install -m 644 /h/runtime/gvisor/agentyard-runsc.apparmor /etc/apparmor.d/agentyard-runsc && sudo apparmor_parser -r /etc/apparmor.d/agentyard-runsc", Then: "run agentyard daemon restart", Gives: "isolation in gVisor sandboxes"}
	kvm := &setup.Upgrade{Command: "sudo usermod -aG kvm civo", Gives: "isolation in smolvm microVMs", Relogin: true}
	podman := &setup.Upgrade{Command: "sudo apt-get install -y podman", Gives: "dev containers in rootless Podman"}
	cases := map[string]struct {
		man           setup.Manifest
		vm, gv, ctr   string // the commands each card should carry
		relogin       bool
		defaultIsNone bool
	}{
		// civo: /dev/kvm without the group, AppArmor on, rootless Docker.
		"civo": {
			man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "/dev/kvm is there, but this account isn't in the kvm group", Upgrade: kvm,
				GVisor:    &setup.GVisor{Why: "this machine's AppArmor doesn't let unprivileged programs make user namespaces", Upgrade: apparmor},
				Container: &setup.Container{Engine: "/usr/bin/docker", Kind: "docker", Rootless: true, CLI: "/x", AgentUID: 100999}},
			vm: kvm.Command, gv: apparmor.Command, ctr: "", relogin: true, defaultIsNone: true,
		},
		// No /dev/kvm, AppArmor on, and a manifest from before AdminStep,
		// which copied gVisor's step into Upgrade.
		"cloud": {
			man: setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "this machine has no /dev/kvm, as most cloud VMs don't", Upgrade: apparmor,
				GVisor:    &setup.GVisor{Why: "AppArmor", Upgrade: apparmor},
				Container: &setup.Container{Why: "no Docker or Podman on this machine", Fix: "an admin installs Podman, which runs rootless", Upgrade: podman}},
			vm: "", gv: apparmor.Command, ctr: podman.Command, defaultIsNone: true,
		},
	}
	previews := map[string]ui.Machine{}
	for name, c := range cases {
		m := machineOf("linux", "amd64", c.man, ui.Login{Harness: "claude"}, "unset")
		m.Host = name
		previews[name] = m
		for id, want := range map[string]string{"vm": c.vm, "gvisor": c.gv, "devcontainer": c.ctr} {
			s := sandboxNamed(m, id)
			got := ""
			if s.Upgrade != nil {
				got = s.Upgrade.Command
			}
			if got != want {
				t.Errorf("%s: the %s card's admin step is %q, want %q", name, id, got, want)
			}
			if s.Available != (name == "civo" && id == "devcontainer") {
				t.Errorf("%s: %s available %v", name, id, s.Available)
			}
		}
		if vm := sandboxNamed(m, "vm"); vm.Upgrade != nil && vm.Upgrade.Relogin != c.relogin {
			t.Errorf("%s: relogin %v", name, vm.Upgrade.Relogin)
		}
		if (m.Default == "none") != c.defaultIsNone {
			t.Errorf("%s: default %q", name, m.Default)
		}
		if s := sandboxNamed(m, "devcontainer"); strings.Contains(s.Why, "sudo") {
			t.Errorf("%s: a command is buried in the reason: %q", name, s.Why)
		}
		// Rootless Docker runs, with a warning that names the agent's uid.
		if s := sandboxNamed(m, "devcontainer"); name == "civo" && !strings.Contains(s.Warning, "uid 100999") {
			t.Errorf("civo: dev container warning %q", s.Warning)
		}
	}
	if out := os.Getenv("AGENTYARD_MACHINE_PREVIEW"); out != "" { // for a UI preview
		b, _ := json.MarshalIndent(previews, "", "  ")
		os.WriteFile(out, b, 0o644)
	}
}

// Check again says what changed, or that nothing did and why that may be.
func TestRecheckSummary(t *testing.T) {
	none := setup.Manifest{Sandbox: setup.SandboxNone, SandboxWhy: "/dev/kvm is there, but this account isn't in the kvm group"}
	vm := setup.Manifest{Sandbox: setup.SandboxSmolvm}
	if s := recheckSummary(none, vm); !strings.Contains(s, "now run in smolvm microVMs") {
		t.Errorf("to vm: %q", s)
	}
	if s := recheckSummary(none, none); !strings.Contains(s, "Nothing changed") || !strings.Contains(s, "log out and back in") || !strings.Contains(s, "kvm group") {
		t.Errorf("unchanged: %q", s)
	}
	ctr := none
	ctr.Container = &setup.Container{Engine: "/usr/bin/podman", Kind: "podman", Rootless: true, CLI: "/x"}
	if s := recheckSummary(none, ctr); !strings.Contains(s, "dev containers are available") {
		t.Errorf("podman: %q", s)
	}
}

// With no sandbox, the forms say how the agent's own harness asks before
// it uses tools, never another harness's words: each one that runs
// unisolated gives its own, and the No isolation card names none.
func TestMachineSaysHowEachHarnessAsks(t *testing.T) {
	m := machineOf("windows", "amd64", setup.Manifest{Sandbox: setup.SandboxNone}, ui.Login{}, "")
	if len(m.Asks) == 0 {
		t.Fatal("no harness says how it asks")
	}
	for _, h := range m.Harnesses {
		asks, ok := m.Asks[h.ID]
		if !ok {
			continue // it doesn't run unisolated
		}
		if asks == "" {
			t.Errorf("%s says nothing about how it asks", h.ID)
		}
		for _, o := range m.Harnesses {
			if o.ID != h.ID && strings.HasPrefix(asks, o.Label+" ") {
				t.Errorf("%s's text names %s: %q", h.ID, o.Label, asks)
			}
		}
	}
	none := sandboxNamed(m, "none").Detail
	for _, h := range m.Harnesses {
		if strings.Contains(none, h.Label) {
			t.Errorf("the No isolation card names %s: %q", h.Label, none)
		}
	}
}

// Another machine offers what it has, whatever this computer has: one that's
// only there by the names and abilities it gives, and its logins. An older one
// that doesn't say goes by this computer's.
func TestItsOwnHarnesses(t *testing.T) {
	names := harness.Names()
	apart := "its folder is shared"
	m := remoteMachineOf("box", "mac", "linux", "amd64", setup.Manifest{Sandbox: setup.SandboxNone}, false, true, true, &control.SpaceInfo{ID: "k3f9x2"})
	m.Logins = append(m.Logins, ui.Login{Harness: names[1], Known: true}, ui.Login{Harness: "quill", Known: true})
	old := m
	old.Logins = slices.Clone(m.Logins)

	itsOwn(&m, control.MachineInfo{OS: "linux", Harnesses: []harness.Offer{
		{Name: names[1], Label: "Second", Isolations: []string{"vm"}},
		{Name: "quill", Label: "Quill", Detail: "a small one", Isolations: []string{"none"}, Asks: "never", SharedLogin: "no", Apart: &apart}}})
	if len(m.Harnesses) != 2 || m.Harnesses[0].Label != "Second" || m.Harnesses[0].Available || m.Harnesses[1].Label != "Quill" || !m.Harnesses[1].Available {
		t.Errorf("its coding agents: %+v", m.Harnesses)
	}
	if !slices.Equal(m.Runs["quill"], []string{"none"}) || m.Asks["quill"] != "never" || m.SharedLogin["quill"] != apart {
		t.Errorf("what it says of its own: %v %q %q", m.Runs["quill"], m.Asks["quill"], m.SharedLogin["quill"])
	}
	if !slices.Equal(m.Runs[names[1]], []string{"vm"}) {
		t.Errorf("its own word goes first: %v", m.Runs[names[1]])
	}
	if len(m.Runs[names[2]]) < 2 { // this computer's, which it gets with the first agent that is one
		t.Errorf("one from here: %v", m.Runs[names[2]])
	}
	var logins []string
	for _, l := range m.Logins {
		logins = append(logins, l.Harness)
	}
	if !slices.Equal(logins, []string{names[1], "quill"}) {
		t.Errorf("logins of %v", logins)
	}

	itsOwn(&old, control.MachineInfo{OS: "linux"})
	if len(old.Harnesses) != len(names) || len(old.Logins) != 3 {
		t.Errorf("an older one: %+v, %+v", old.Harnesses, old.Logins)
	}
}
