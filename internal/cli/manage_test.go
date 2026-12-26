package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/ui"
)

// managedDaemon is this machine's daemon relaying manage requests to a
// machine it dials: here, straight to that machine's manager, through
// JSON as the link carries them.
type managedDaemon struct {
	host string
	m    *manager
	lost *bool // the machine does what it's asked and its answers are lost
}

func (d managedDaemon) Live(context.Context) (map[string]registry.Live, error) {
	return map[string]registry.Live{}, nil
}

func (d managedDaemon) Manage(ctx context.Context, host, method string, params, out any) error {
	if host != d.host {
		return os.ErrNotExist
	}
	raw, _ := json.Marshal(params)
	res, err := d.m.handle(ctx, method, raw)
	if d.lost != nil && *d.lost {
		return errors.New("devbox: link: session closed")
	}
	if err != nil {
		return err
	}
	b, _ := json.Marshal(res)
	if out == nil {
		return nil
	}
	return json.Unmarshal(b, out)
}

func testEnv(t *testing.T, home, user string, dial func(context.Context, string) (registry.Source, error)) Env {
	return Env{Getenv: func(k string) string {
		if k == "AGENTYARD_HOME" {
			return home
		}
		return ""
	}, UserHome: user, Stdout: io.Discard, Stderr: io.Discard, Dial: dial}
}

// A project added on another machine from here: its folders and
// toolchains come from there, it's written to that machine's mesh.yaml and
// declared in this one's, its settings are read and written there, and
// removing it removes it there.
func TestProjectOnAnotherMachine(t *testing.T) {
	// The other machine: a git repository with a go.mod in ~/code/api.
	rhome, ruser := t.TempDir(), t.TempDir()
	repo := filepath.Join(ruser, "code", "api")
	os.MkdirAll(filepath.Join(repo, ".git"), 0o755)
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module api\n\ngo 1.24\n"), 0o644)
	os.MkdirAll(filepath.Join(ruser, "code", "notes"), 0o755)
	noDaemon := func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	remote := newManager(testEnv(t, rhome, ruser, noDaemon))

	// This machine: devbox in hosts:.
	lhome := t.TempDir()
	os.WriteFile(config.MeshFile(lhome), []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\n"), 0o600)
	b := newUIBackend(testEnv(t, lhome, t.TempDir(), func(context.Context, string) (registry.Source, error) {
		return managedDaemon{host: "devbox", m: remote}, nil
	}))
	ctx := context.Background()

	d, err := b.Dirs(ctx, "devbox", "~/code")
	if err != nil || d.Path != "~/code" || d.Parent != "~" || len(d.Dirs) != 2 || d.Dirs[0] != (ui.Dir{Name: "api", Git: true}) {
		t.Fatalf("dirs: %+v %v", d, err)
	}
	found, err := b.Toolchains(ctx, "devbox", "~/code/api")
	if err != nil || len(found) != 1 || found[0].Key != "go" {
		t.Fatalf("toolchains: %+v %v", found, err)
	}
	plan, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: "~/code/api", Detect: true, Toolchains: []string{"go"}})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Name != "api" || plan.Dir != repo || !strings.Contains(plan.YAML, "api:") || !strings.Contains(plan.Note, "api@devbox") {
		t.Errorf("plan %+v", plan)
	}
	for _, p := range []string{"~", "~/", "/", filepath.Dir(ruser)} {
		if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: p, Isolation: "vm"}); err == nil || !strings.Contains(err.Error(), "home folder") {
			t.Errorf("%s as an isolated project: %v", p, err)
		}
	}
	// Not the machine's name: devbox@devbox mixes the two up.
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: "~/code/api", Name: "devbox"}); err == nil || !strings.Contains(err.Error(), "machine's name") {
		t.Errorf("an agent named like its machine: %v", err)
	}
	// With no isolation it runs as you and sees the home folder anyway.
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: "~", Isolation: "none"}); err != nil {
		t.Errorf("home with no isolation: %v", err)
	}
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: "/", Isolation: "none"}); err == nil {
		t.Error("/ as a project")
	}
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: "devbox", Path: "~/code/api", Peers: []string{"x"}}); err == nil {
		t.Error("peers across machines from the add dialog")
	}
	if err := b.Add(ctx, plan); err != nil {
		t.Fatal(err)
	}
	rm, err := config.LoadMesh(config.MeshFile(rhome), ruser)
	if err != nil {
		t.Fatal(err)
	}
	if p := rm.Project("api"); p == nil || p.Path != repo || p.Host != "" {
		t.Fatalf("there: %+v", p)
	}
	lm, _ := config.LoadMesh(config.MeshFile(lhome), "")
	if p := lm.ProjectAt(config.Address{Name: "api", Host: "devbox"}); p == nil || p.Key != "api" {
		t.Fatalf("here: %+v", p)
	}
	was, _ := os.ReadFile(config.MeshFile(rhome))
	if err := b.Add(ctx, plan); err != nil { // as after an answer that was lost
		t.Errorf("the same plan again: %v", err)
	}
	if now, _ := os.ReadFile(config.MeshFile(rhome)); string(now) != string(was) {
		t.Errorf("the same plan again wrote\n%s", now)
	}

	// Its settings, there.
	st, err := b.Settings("api@devbox")
	if err != nil || st.Host != "devbox" || st.Remote || !slices.Contains(st.Toolchains, "go") {
		t.Fatalf("settings: %+v %v", st, err)
	}
	st.Description = "The API."
	if err := b.SaveSettings("api@devbox", st); err != nil {
		t.Fatal(err)
	}
	if e, err := config.ProjectEntry(config.MeshFile(rhome), ruser, "api"); err != nil || e.Description != "The API." {
		t.Errorf("saved there: %+v %v", e, err)
	}
	// The other machine only answers for its own projects.
	if _, err := remote.handle(ctx, manageSettings, json.RawMessage(`{"agent":"nobody"}`)); err == nil {
		t.Error("settings of an agent that isn't there")
	}

	if err := b.Remove(ctx, "api@devbox", false); err != nil {
		t.Fatal(err)
	}
	rm, _ = config.LoadMesh(config.MeshFile(rhome), ruser)
	lm, _ = config.LoadMesh(config.MeshFile(lhome), "")
	if rm.Project("api") != nil || len(lm.Projects) != 0 {
		t.Error("still in a mesh.yaml after remove")
	}
}

// The connection drops after the other machine added a project and before it
// could say so: the agent is there and isn't listed here. Adding again, in
// the same form or a new one, lists it.
func TestAddWhoseAnswerIsLost(t *testing.T) {
	rhome, ruser := t.TempDir(), t.TempDir()
	repo := filepath.Join(ruser, "api")
	os.MkdirAll(repo, 0o755)
	noDaemon := func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	remote := newManager(testEnv(t, rhome, ruser, noDaemon))
	ctx := context.Background()
	for _, name := range []string{"the same form", "another form", "another name in it"} {
		os.WriteFile(config.MeshFile(rhome), []byte("version: 1\n"), 0o600)
		lhome, lost := t.TempDir(), true
		os.WriteFile(config.MeshFile(lhome), []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\n"), 0o600)
		b := newUIBackend(testEnv(t, lhome, t.TempDir(), func(context.Context, string) (registry.Source, error) {
			return managedDaemon{host: "devbox", m: remote, lost: &lost}, nil
		}))
		req := ui.AddRequest{Host: "devbox", Path: "~/api"}
		lost = false
		plan, err := b.PlanAdd(ctx, req)
		if err != nil {
			t.Fatal(name, ": ", err)
		}
		lost = true
		if err := b.Add(ctx, plan); err == nil {
			t.Fatal(name, ": it didn't notice")
		}
		lost = false
		if name != "the same form" {
			if name == "another name in it" {
				req.Name = "other"
			}
			if plan, err = b.PlanAdd(ctx, req); err != nil {
				t.Error(name, ": ", err)
				continue
			}
			if plan.Name != "api" || plan.Already != "api" || !strings.Contains(plan.Note, "already") {
				t.Errorf("%s: plan %+v", name, plan)
			}
		}
		if err := b.Add(ctx, plan); err != nil {
			t.Error(name, ": ", err)
		}
		m, _ := config.LoadMesh(config.MeshFile(lhome), "")
		if p := m.ProjectAt(config.Address{Name: "api", Host: "devbox"}); p == nil || len(m.Projects) != 1 {
			t.Errorf("%s: here %+v", name, m.Projects)
		}
		if m, _ = config.LoadMesh(config.MeshFile(rhome), ruser); len(m.Projects) != 1 || m.Project("api") == nil {
			t.Errorf("%s: there %+v", name, m.Projects)
		}
		// Listed here too, it's refused.
		if _, err := b.PlanAdd(ctx, req); err == nil || !strings.Contains(err.Error(), "already project api's folder") {
			t.Errorf("%s: once more: %v", name, err)
		}
	}
}

// A link's other machine is told to allow it from here: its mesh.yaml lists
// this one's agent and the link, one way or both, and nothing that isn't
// about an agent of its own.
func TestAllowLinksThere(t *testing.T) {
	rhome, ruser := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(ruser, "api"), 0o755)
	noDaemon := func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	remote := newManager(testEnv(t, rhome, ruser, noDaemon))
	const there = "version: 1\nhosts:\n  mac: {}\nprojects:\n  api: { path: ~/api, isolation: none }\n  web2: { host: mac }\n"
	os.WriteFile(config.MeshFile(rhome), []byte(there), 0o600)
	lhome := t.TempDir()
	os.WriteFile(config.MeshFile(lhome), []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\n"), 0o600)
	b := newUIBackend(testEnv(t, lhome, t.TempDir(), func(context.Context, string) (registry.Source, error) {
		return managedDaemon{host: "devbox", m: remote}, nil
	}))
	peers := func() map[string][]string {
		m, err := config.LoadMesh(config.MeshFile(rhome), ruser)
		if err != nil {
			t.Fatal(err)
		}
		return m.Peers
	}
	ctx := context.Background()
	for range 2 { // again changes nothing
		if err := b.AllowLinks(ctx, "devbox", "mac", [][2]string{{"web", "api@devbox"}}); err != nil {
			t.Fatal(err)
		}
		if got := peers(); len(got) != 1 || !slices.Equal(got["web@mac"], []string{"api"}) {
			t.Fatalf("one way: %v", got)
		}
	}
	if err := b.AllowLinks(ctx, "devbox", "mac", [][2]string{{"api@devbox", "web"}}); err != nil {
		t.Fatal(err)
	}
	if got := peers(); len(got) != 2 || !slices.Equal(got["api"], []string{"web@mac"}) {
		t.Errorf("both: %v", got)
	}
	before, _ := os.ReadFile(config.MeshFile(rhome))
	for _, l := range [][2]string{{"new", "gone@devbox"}, {"new", "new"}, {"api@devbox", "api@devbox"}} {
		if err := b.AllowLinks(ctx, "devbox", "mac", [][2]string{l}); err == nil {
			t.Errorf("%v is allowed", l)
		}
	}
	if after, _ := os.ReadFile(config.MeshFile(rhome)); string(after) != string(before) {
		t.Errorf("a refused link changed\n%s\nto\n%s", before, after)
	}
}
