package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent's name is unique on its machine: this computer, devbox and orb
// may each have a web, and every way to add, change and remove one of them
// leaves the other two alone.

// machines is this computer's daemon relaying manage requests to the
// machines it dials, each to its own manager, and answering for this
// computer's own agents as local does.
type machines struct {
	*closingDaemon
	far   map[string]*manager
	asked []string // host + " " + method, in order
	// old is a machine with an agentyard from before a name could repeat:
	// its allow_links refuses a name it has.
	old map[string]bool
}

func (d *machines) Manage(ctx context.Context, host, method string, params, out any) error {
	d.asked = append(d.asked, host+" "+method)
	m := d.far[host]
	if m == nil {
		return os.ErrNotExist
	}
	raw, _ := json.Marshal(params)
	if method == manageAllow && d.old[host] {
		return errors.New(host + `: web is already an agent's name here: give the one on mac another`)
	}
	res, err := m.handle(ctx, method, raw)
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	b, _ := json.Marshal(res)
	return json.Unmarshal(b, out)
}

// threeMachines is this computer and two machines, each with a folder
// ~/code/web that isn't a project yet.
func threeMachines(t *testing.T) (f *fixture, d *machines, homes map[string][2]string) {
	t.Helper()
	noDaemon := func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	d = &machines{far: map[string]*manager{}, old: map[string]bool{},
		closingDaemon: &closingDaemon{&lifeDaemon{controlDaemon: controlDaemon{fakeDaemon: fakeDaemon{"web": {State: state.Stopped, Inbox: &registry.Inbox{}}}}}, wire.Terminals{}}}
	homes = map[string][2]string{}
	for _, host := range []string{"devbox", "orb"} {
		home, user := t.TempDir(), t.TempDir()
		if err := os.MkdirAll(filepath.Join(user, "code", "web", ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config.MeshFile(home), []byte("version: 1\nself: "+host+"\nhosts:\n  mac: {}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		d.far[host] = newManager(testEnv(t, home, user, noDaemon))
		homes[host] = [2]string{home, user}
	}
	f = newFixture(t)
	if err := os.MkdirAll(filepath.Join(f.home, "code", "web"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.MeshFile(filepath.Join(f.home, ".agentyard")), []byte("version: 1\nself: mac\nhosts:\n  devbox: { url: ssh://devbox }\n  orb: { url: ssh://orb }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.env.Dial = direct(d)
	return f, d, homes
}

func (f *fixture) mesh(t *testing.T) *config.Mesh {
	t.Helper()
	m, err := config.LoadMesh(config.MeshFile(filepath.Join(f.home, ".agentyard")), f.home)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func (f *fixture) listed(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, p := range f.mesh(t).Projects {
		out = append(out, p.Address().String())
	}
	slices.Sort(out)
	return out
}

func meshOf(t *testing.T, home [2]string) *config.Mesh {
	t.Helper()
	m, err := config.LoadMesh(config.MeshFile(home[0]), home[1])
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestSameNameOnThreeMachines(t *testing.T) {
	for _, order := range [][]string{{"", "devbox", "orb"}, {"devbox", "", "orb"}, {"orb", "devbox", ""}} {
		t.Run(strings.Join(order, ",")+" first", func(t *testing.T) {
			f, d, homes := threeMachines(t)
			b := newUIBackend(f.env)
			ctx := t.Context()
			for _, host := range order {
				path := "~/code/web"
				if host == "" {
					path = filepath.Join(f.home, "code", "web")
				}
				plan, err := b.PlanAdd(ctx, ui.AddRequest{Host: host, Path: path, Isolation: "none"})
				if err != nil || plan.Name != "web" {
					t.Fatalf("plan on %q: %+v %v", host, plan, err)
				}
				if err := b.Add(ctx, plan); err != nil {
					t.Fatalf("add on %q: %v", host, err)
				}
			}
			if got := f.listed(t); !slices.Equal(got, []string{"web", "web@devbox", "web@orb"}) {
				t.Fatalf("listed here: %v", got)
			}
			for _, host := range []string{"devbox", "orb"} {
				if m := meshOf(t, homes[host]); m.Project("web") == nil || len(m.Projects) != 1 {
					t.Errorf("on %s: %+v", host, m.Projects)
				}
			}
			// This computer's own has the key it always had.
			if p := f.mesh(t).Project("web"); p.Key != "web" || p.Path != filepath.Join(f.home, "code", "web") {
				t.Errorf("web here: %+v", p)
			}
			// The same name again is refused where it's taken, and only there.
			for _, host := range []string{"", "devbox", "orb"} {
				path := "~/code/web"
				if host == "" {
					path = filepath.Join(f.home, "code", "web")
				}
				if _, err := b.PlanAdd(ctx, ui.AddRequest{Host: host, Path: path, Isolation: "none"}); err == nil {
					t.Errorf("a second web on %q", host)
				}
			}

			// Settings of each are its own machine's.
			for _, a := range []string{"web@devbox", "web@orb"} {
				host := strings.TrimPrefix(a, "web@")
				st, err := b.Settings(a)
				if err != nil || st.Host != host {
					t.Fatalf("settings of %s: %+v %v", a, st, err)
				}
				st.Description = "The web of " + host + "."
				if err := b.SaveSettings(a, st); err != nil {
					t.Fatal(err)
				}
			}
			st, err := b.Settings("web")
			if err != nil || st.Host != "" || st.Remote || st.Description != "" {
				t.Fatalf("settings of web: %+v %v", st, err)
			}
			st.Description = "The web here."
			if err := b.SaveSettings("web", st); err != nil {
				t.Fatal(err)
			}
			for host, want := range map[string]string{"devbox": "The web of devbox.", "orb": "The web of orb."} {
				if got := meshOf(t, homes[host]).Project("web").Overrides.Description.V; got != want {
					t.Errorf("%s's description = %q", host, got)
				}
			}
			m := f.mesh(t)
			if got := m.Project("web").Overrides.Description.V; got != "The web here." {
				t.Errorf("this computer's description = %q", got)
			}
			for _, host := range []string{"devbox", "orb"} {
				if p := m.ProjectAt(config.Address{Name: "web", Host: host}); p.Overrides.Description.Set {
					t.Errorf("%s's description is in this computer's mesh.yaml", host)
				}
			}

			// A key kept here for orb's is named in orb's entry, and no other.
			ref := config.SecretRef{Scheme: "env", Name: "ORB_KEY"}
			if err := b.setKept(m, "orb", "web", "claude", ref); err != nil {
				t.Fatal(err)
			}
			m = f.mesh(t)
			if got := m.ProjectAt(config.Address{Name: "web", Host: "orb"}).Overrides.Auth.V["claude"].APIKey; got != ref {
				t.Errorf("orb's key = %v", got)
			}
			if m.Project("web").Overrides.Auth.Set || m.ProjectAt(config.Address{Name: "web", Host: "devbox"}).Overrides.Auth.Set {
				t.Error("the key is named for another web")
			}
			s := ui.Settings{Harness: "claude", APIKey: config.RefMachine + ":mac"}
			if b.keyHere(&s, "orb", "web"); !s.KeyHere || s.APIKey != "env:ORB_KEY" {
				t.Errorf("orb's key as the form shows it: %+v", s)
			}
			s = ui.Settings{Harness: "claude", APIKey: config.RefMachine + ":mac"}
			if b.keyHere(&s, "devbox", "web"); !s.KeyHere || s.APIKey != "" {
				t.Errorf("devbox's key as the form shows it: %+v", s)
			}

			// Links: both ways between namesakes, written here and there.
			if err := b.Peer("web", "web@orb", false); err != nil {
				t.Fatal(err)
			}
			if err := b.AllowLinks(ctx, "orb", "mac", [][2]string{{"web", "web@orb"}, {"web@orb", "web"}}); err != nil {
				t.Fatal(err)
			}
			if m := f.mesh(t); !slices.Equal(m.Peers["web"], []string{"web@orb"}) || !slices.Equal(m.Peers["web@orb"], []string{"web"}) {
				t.Errorf("peers here: %v", m.Peers)
			}
			om := meshOf(t, homes["orb"])
			if p := om.ProjectAt(config.Address{Name: "web", Host: "mac"}); p == nil || p.Key != "web@mac" || om.Project("web") == nil {
				t.Errorf("orb lists %+v", om.Projects)
			}
			if !slices.Equal(om.Peers["web@mac"], []string{"web"}) || !slices.Equal(om.Peers["web"], []string{"web@mac"}) {
				t.Errorf("peers on orb: %v", om.Peers)
			}
			// A machine with an older agentyard can't write it: said, with what to do.
			d.old["devbox"] = true
			err = b.AllowLinks(ctx, "devbox", "mac", [][2]string{{"web", "web@devbox"}})
			if err == nil || !strings.Contains(err.Error(), "devbox runs an older agentyard") || !strings.Contains(err.Error(), "update it in Machines") {
				t.Errorf("an older machine's refusal: %v", err)
			}

			// What removing each would take is asked of its own machine.
			d.asked = nil
			if _, err := b.Removal(ctx, "web@orb"); err != nil {
				t.Fatal(err)
			}
			if _, err := b.Removal(ctx, "web"); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(d.asked, []string{"orb " + manageRemoval}) {
				t.Errorf("asked %v", d.asked)
			}

			// Removing one leaves the other two, wherever they are.
			if err := b.Remove(ctx, "web@devbox", false); err != nil {
				t.Fatal(err)
			}
			if got := f.listed(t); !slices.Equal(got, []string{"web", "web@orb"}) || meshOf(t, homes["devbox"]).Project("web") != nil || meshOf(t, homes["orb"]).Project("web") == nil {
				t.Fatalf("after web@devbox went: %v", got)
			}
			if err := b.Remove(ctx, "web", false); err != nil {
				t.Fatal(err)
			}
			if got := f.listed(t); !slices.Equal(got, []string{"web@orb"}) || meshOf(t, homes["orb"]).Project("web") == nil {
				t.Fatalf("after web went: %v", got)
			}
			if m := f.mesh(t); len(m.Peers["web@orb"]) != 0 {
				t.Errorf("a link to the web that went: %v", m.Peers)
			}
			// The one that's left, by the name alone: there is only one now.
			if err := b.Remove(ctx, "web", false); err != nil {
				t.Fatal(err)
			}
			if got := f.listed(t); len(got) != 0 || meshOf(t, homes["orb"]).Project("web") != nil {
				t.Fatalf("after the last went: %v", got)
			}
		})
	}
}

// agentyard remove with a name two could have: this computer's by the bare
// name, another machine's by its address, and never a guess.
func TestRemoveANamesake(t *testing.T) {
	setup := func(t *testing.T, projects string) (*fixture, *machines, map[string][2]string) {
		f, d, homes := threeMachines(t)
		for _, host := range []string{"devbox", "orb"} {
			path := config.MeshFile(homes[host][0])
			b, _ := os.ReadFile(path)
			if err := os.WriteFile(path, append(b, "projects:\n  web: { path: ~/code/web, isolation: none }\n"...), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		path := config.MeshFile(filepath.Join(f.home, ".agentyard"))
		b, _ := os.ReadFile(path)
		if err := os.WriteFile(path, append(b, "projects:\n"+projects...), 0o600); err != nil {
			t.Fatal(err)
		}
		return f, d, homes
	}
	const three = "  web: { path: ~/code/web, isolation: none }\n  web@devbox: {}\n  web@orb: {}\n"
	t.Run("this computer's", func(t *testing.T) {
		f, d, homes := setup(t, three)
		if code := f.run("remove", "web"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if got := f.listed(t); !slices.Equal(got, []string{"web@devbox", "web@orb"}) || len(d.asked) != 0 {
			t.Errorf("listed %v, asked %v", got, d.asked)
		}
		if meshOf(t, homes["devbox"]).Project("web") == nil || meshOf(t, homes["orb"]).Project("web") == nil {
			t.Error("another machine's went too")
		}
		if out := f.out.String(); !strings.Contains(out, "removed web\n") {
			t.Errorf("%s", out)
		}
	})
	t.Run("another machine's", func(t *testing.T) {
		f, _, homes := setup(t, three)
		if code := f.run("remove", "web@orb"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if got := f.listed(t); !slices.Equal(got, []string{"web", "web@devbox"}) {
			t.Errorf("listed %v", got)
		}
		if meshOf(t, homes["devbox"]).Project("web") == nil || meshOf(t, homes["orb"]).Project("web") != nil {
			t.Error("not orb's, or not only orb's")
		}
		if out := f.out.String(); !strings.Contains(out, "removed web on orb, and from this computer's list\n") {
			t.Errorf("%s", out)
		}
	})
	t.Run("off this list only", func(t *testing.T) {
		f, d, homes := setup(t, three)
		if code := f.run("remove", "web@devbox", "--here"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if got := f.listed(t); !slices.Equal(got, []string{"web", "web@orb"}) || len(d.asked) != 0 || meshOf(t, homes["devbox"]).Project("web") == nil {
			t.Errorf("listed %v, asked %v", got, d.asked)
		}
		if code := f.run("remove", "web", "--here"); code == 0 || !strings.Contains(f.err.String(), "--here is for a project on another machine, and web isn't one") {
			t.Errorf("--here for this computer's: exit %d %s", code, f.err)
		}
	})
	t.Run("two it could be", func(t *testing.T) {
		f, d, _ := setup(t, "  web@devbox: {}\n  web: { host: orb }\n")
		for _, args := range [][]string{{"remove", "web"}, {"remove", "web", "--purge"}, {"remove", "web", "--here"}} {
			f.err.Reset()
			if code := f.run(args...); code == 0 || !strings.Contains(f.err.String(), "web is on devbox and orb: write web@devbox or web@orb") {
				t.Errorf("%v: exit %d %s", args, code, f.err)
			}
		}
		if got := f.listed(t); !slices.Equal(got, []string{"web@devbox", "web@orb"}) || len(d.asked) != 0 {
			t.Errorf("listed %v, asked %v", got, d.asked)
		}
	})
	t.Run("the only one, by its name", func(t *testing.T) {
		f, _, homes := setup(t, "  web: { host: orb }\n")
		if code := f.run("remove", "web"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if got := f.listed(t); len(got) != 0 || meshOf(t, homes["orb"]).Project("web") != nil {
			t.Errorf("listed %v", got)
		}
	})
	t.Run("what a removed one left here", func(t *testing.T) {
		// This computer's web was removed and its state kept; orb has a web.
		f, d, homes := setup(t, "  web: { host: orb }\n")
		if err := os.MkdirAll(filepath.Join(f.home, ".agentyard", "state", "web", "claude"), 0o700); err != nil {
			t.Fatal(err)
		}
		if code := f.run("remove", "web", "--purge"); code == 0 || !strings.Contains(f.err.String(), "write web@orb to remove orb's") {
			t.Errorf("exit %d %s", code, f.err)
		}
		if got := f.listed(t); !slices.Equal(got, []string{"web@orb"}) || len(d.asked) != 0 || meshOf(t, homes["orb"]).Project("web") == nil {
			t.Errorf("listed %v, asked %v", got, d.asked)
		}
	})
}

// Adding a machine lists every agent it has, whatever this computer and
// the other machines call theirs; an update lists those an agentyard before
// 0.9.1 left off for their name, and leaves off what was taken off.
func TestListsAMachinesNamesakes(t *testing.T) {
	home, user := t.TempDir(), t.TempDir()
	meshFile := config.MeshFile(home)
	os.WriteFile(meshFile, []byte("version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  web: { path: ~/web }\n  api: { host: orb }\n  docs: { path: ~/docs }\n"), 0o600)
	list := func(t *testing.T, agents []string, first bool) (listed, unlisted []string) {
		t.Helper()
		listed, unlisted, err := listAgentsOf(meshFile, user, "devbox", agents, first)
		if err != nil {
			t.Fatal(err)
		}
		return listed, unlisted
	}
	if err := config.SetHost(meshFile, user, config.Host{Name: "devbox", URL: "ssh://devbox"}); err != nil {
		t.Fatal(err)
	}
	listed, unlisted := list(t, []string{"web", "api", "etl", "orb"}, true)
	if !slices.Equal(listed, []string{"web", "api", "etl"}) || len(unlisted) != 1 || !strings.HasPrefix(unlisted[0], "orb@devbox (orb is a machine's name") {
		t.Errorf("listed %v, not %v", listed, unlisted)
	}
	m, err := config.LoadMesh(meshFile, user)
	if err != nil {
		t.Fatal(err)
	}
	for addr, key := range map[string]string{"web@devbox": "web@devbox", "api@devbox": "api@devbox", "etl@devbox": "etl", "api@orb": "api", "web": "web"} {
		a, _ := config.ParseAddress(addr)
		if p := m.ProjectAt(a); p == nil || p.Key != key {
			t.Errorf("%s: %+v", addr, p)
		}
	}
	// Taken off this list, and the machine updated: it stays off, unless
	// its name is one that an older agentyard wouldn't list.
	for _, addr := range []string{"etl@devbox", "web@devbox"} {
		if _, err := config.RemoveProject(meshFile, user, addr); err != nil {
			t.Fatal(err)
		}
	}
	if listed, _ := list(t, []string{"web", "api", "etl", "new"}, false); !slices.Equal(listed, []string{"web"}) {
		t.Errorf("an update listed %v", listed)
	}
}

// A new agent can't be called mesh, nor have two dashes in a row: by the
// command, by the app's backend, here or on another machine. One that has
// such a name already keeps working.
func TestNamesANewAgentCantHave(t *testing.T) {
	f, _, homes := threeMachines(t)
	for _, dir := range []string{"mesh", "other"} {
		if err := os.MkdirAll(filepath.Join(f.home, "code", dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"add", "~/code/mesh", "--isolation", "none"}, `"mesh" is agentyard's own name for the orchestrators' session: pick another name`},
		{[]string{"add", "~/code/other", "--name", "mesh", "--isolation", "none"}, `"mesh" is agentyard's own name`},
		{[]string{"add", "~/code/other", "--name", "a--b", "--isolation", "none"}, `"a--b" has two dashes in a row`},
	} {
		f.err.Reset()
		if code := f.run(c.args...); code == 0 || !strings.Contains(f.err.String(), c.want) {
			t.Errorf("%v: exit %d %s", c.args, code, f.err)
		}
	}
	if code := f.run("add", "~/code/mesh", "--name", "mesh-site", "--isolation", "none"); code != 0 {
		t.Errorf("the folder mesh under another name: exit %d %s", code, f.err)
	}
	b := newUIBackend(f.env)
	for _, host := range []string{"", "devbox"} {
		for _, name := range []string{"mesh", "x--y"} {
			path := "~/code/web"
			if host == "" {
				path = filepath.Join(f.home, "code", "other")
			}
			if _, err := b.PlanAdd(t.Context(), ui.AddRequest{Host: host, Path: path, Name: name, Isolation: "none"}); err == nil || !strings.Contains(err.Error(), "pick another name") {
				t.Errorf("%s on %q: %v", name, host, err)
			}
		}
	}
	if got := f.listed(t); !slices.Equal(got, []string{"mesh-site"}) || len(meshOf(t, homes["devbox"]).Projects) != 0 {
		t.Errorf("listed %v", got)
	}

	// One from before: started, changed and removed as any other.
	path := config.MeshFile(filepath.Join(f.home, ".agentyard"))
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(data, "  mesh: { path: ~/code/mesh, isolation: none }\n  a--b: { path: ~/code/other, isolation: none }\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := b.Settings("mesh")
	if err != nil {
		t.Fatal(err)
	}
	st.Description = "From before."
	if err := b.SaveSettings("mesh", st); err != nil {
		t.Errorf("settings of one from before: %v", err)
	}
	if err := b.Peer("mesh", "a--b", false); err != nil {
		t.Errorf("a link between two from before: %v", err)
	}
	for _, name := range []string{"a--b", "mesh"} {
		if code := f.run("remove", name); code != 0 {
			t.Errorf("remove %s: exit %d %s", name, code, f.err)
		}
	}
	if got := f.listed(t); !slices.Equal(got, []string{"mesh-site"}) {
		t.Errorf("listed %v", got)
	}
}
