package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
)

// Turning the forward off says that the copies there go, and when.
func TestForwardOffSaysWhatGoes(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.env.dir(), "mesh.yaml"), []byte("version: 1\nself: here\nhosts:\n  devbox: { url: ssh://devbox, forward_login: true }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.run("host", "forward", "devbox", "off"); code != 0 || !strings.Contains(f.out.String(), "the copies there are deleted, now or once it's linked") {
		t.Errorf("%d %q %q", code, f.out, f.err)
	}
}

// An agent on another machine with an API key kept on this one: that machine
// is told only that it's here, and the settings show where.
func TestKeyKeptHereForAnAgentThere(t *testing.T) {
	rhome, ruser, lhome := t.TempDir(), t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(ruser, "api"), 0o755)
	os.WriteFile(config.MeshFile(rhome), []byte("version: 1\nself: devbox\nprojects:\n  api: { path: ~/api, harness: codex }\n"), 0o600)
	mesh := func(forward string) {
		os.WriteFile(config.MeshFile(lhome), []byte("version: 1\nself: mac\nhosts:\n  devbox: { url: ssh://devbox, forward_login: "+forward+" }\nprojects:\n  api: { host: devbox }\n"), 0o600)
	}
	remote := newManager(testEnv(t, rhome, ruser, func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }))
	b := newUIBackend(testEnv(t, lhome, t.TempDir(), func(context.Context, string) (registry.Source, error) {
		return managedDaemon{host: "devbox", m: remote}, nil
	}))
	save := func(change func(*ui.Settings)) (ui.Settings, error) {
		t.Helper()
		st, err := b.Settings("api@devbox")
		if err != nil {
			t.Fatal(err)
		}
		was := st
		st.Was = &was
		change(&st)
		err = b.SaveSettings("api@devbox", st)
		now, _ := b.Settings("api@devbox")
		return now, err
	}
	here := func(s *ui.Settings) { s.Auth, s.APIKey, s.KeyHere = "api_key", "env:SHOP_KEY", true }
	mesh("false")
	if _, err := save(here); err == nil || !strings.Contains(err.Error(), "turn on its logins for devbox") {
		t.Errorf("with forwarding off: %v", err)
	}
	mesh("true")
	st, err := save(here)
	there, _ := os.ReadFile(config.MeshFile(rhome))
	ours, _ := os.ReadFile(config.MeshFile(lhome))
	if err != nil || !st.KeyHere || st.APIKey != "env:SHOP_KEY" || st.Auth != "api_key" {
		t.Errorf("settings %+v, %v", st, err)
	}
	if !strings.Contains(string(there), "machine:mac") || strings.Contains(string(there), "SHOP_KEY") || !strings.Contains(string(ours), "env:SHOP_KEY") {
		t.Errorf("there:\n%s\nhere:\n%s", there, ours)
	}
	// Something else changes, then the key is that machine's own.
	if st, err = save(func(s *ui.Settings) { s.Description = "The API." }); err != nil || !st.KeyHere || st.APIKey != "env:SHOP_KEY" || st.Description != "The API." {
		t.Errorf("another change: %+v, %v", st, err)
	}
	st, err = save(func(s *ui.Settings) { s.APIKey, s.KeyHere = "env:THERE", false })
	ours, _ = os.ReadFile(config.MeshFile(lhome))
	if err != nil || st.KeyHere || st.APIKey != "env:THERE" || strings.Contains(string(ours), "SHOP_KEY") {
		t.Errorf("kept there: %+v, %v\nhere:\n%s", st, err, ours)
	}
	if m, err := config.LoadMesh(config.MeshFile(lhome), ""); err != nil || m.ProjectAt(config.Address{Name: "api", Host: "devbox"}) == nil {
		t.Errorf("our mesh.yaml: %v\n%s", err, ours)
	}
}

// Whose login stands in for one a machine doesn't have, for every harness,
// and why one can't.
func TestStandIn(t *testing.T) {
	all := []control.HarnessLogin{{Harness: "codex", Here: true, Detail: "reused: ChatGPT login"}, {Harness: "pi"}}
	for _, x := range []struct {
		l          ui.Login
		mi         control.MachineInfo
		can, on    bool
		saysDetail string
	}{
		{ui.Login{Harness: "codex", Here: true, Detail: "its own"}, control.MachineInfo{Forwardable: all, ForwardLogin: true, AnyLogin: true}, false, false, "its own"},
		{ui.Login{Harness: "codex"}, control.MachineInfo{Forwardable: all, ForwardLogin: true, AnyLogin: true}, true, true, "uses mac's login: ChatGPT login"},
		{ui.Login{Harness: "codex"}, control.MachineInfo{Forwardable: all, AnyLogin: true}, true, false, "mac has one"},
		{ui.Login{Harness: "pi"}, control.MachineInfo{Forwardable: all, ForwardLogin: true, AnyLogin: true}, false, false, "no pi login there or on mac"},
		{ui.Login{Harness: "codex"}, control.MachineInfo{Forwardable: all, ForwardLogin: true}, false, false, "too old to use mac's: update it in Machines"},
		{ui.Login{Harness: "codex"}, control.MachineInfo{Forwardable: all, ForwardLogin: true, AnyLogin: true, LoginsOf: map[string]string{"codex": ""}}, true, true, "uses mac's login"},
	} {
		l := x.l
		standIn(&l, "box", "mac", x.mi)
		if l.CanForward != x.can || l.Forwarding != x.on || !strings.Contains(l.Detail, x.saysDetail) || l.ForwardFrom != "mac" {
			t.Errorf("%+v from %+v: %+v", x.l, x.mi, l)
		}
	}
	// Another computer's is used, whether or not this one lends its own.
	for _, on := range []bool{true, false} {
		for name, can := range map[string]bool{"codex": true, "pi": false} {
			l := ui.Login{Harness: name}
			standIn(&l, "box", "mac", control.MachineInfo{Forwardable: all, ForwardLogin: on, AnyLogin: true, LoginsOf: map[string]string{name: "studio"}})
			if l.LentBy != "studio" || l.ForwardFrom != "studio" || !l.Forwarding || l.CanForward != can || l.Detail != "uses studio's login" {
				t.Errorf("%s, lent by another, with ours %v: %+v", name, on, l)
			}
		}
	}
	own := ui.Login{Harness: "codex", Here: true, Detail: "its own"}
	if standIn(&own, "box", "mac", control.MachineInfo{Forwardable: all, LoginsOf: map[string]string{"codex": "studio"}}); own.LentBy != "" || own.Forwarding {
		t.Errorf("its own login: %+v", own)
	}
}
