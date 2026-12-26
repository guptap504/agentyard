package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// closingDaemon is a daemon with terminals open in backend's session.
type closingDaemon struct {
	*lifeDaemon
	open wire.Terminals
}

func (d *closingDaemon) Terminals(_ context.Context, p control.TerminalsParams) (wire.Terminals, error) {
	t := d.open
	if p.Close {
		d.record("close " + p.Agent)
		d.set(p.Agent, state.Stopped)
		d.open = wire.Terminals{}
	}
	return t, nil
}

func (d *closingDaemon) Shutdown(context.Context) error { return nil }

// direct is a connection to a daemon in this process.
func direct(d any) func(context.Context, string) (registry.Source, error) {
	return func(context.Context, string) (registry.Source, error) { return d.(registry.Source), nil }
}

// remove closes the terminals of the agent, stopped or not, and says which;
// with none it says nothing of them.
func TestRemoveClosesTerminals(t *testing.T) {
	for _, c := range []struct {
		name string
		st   state.State
		open wire.Terminals
		want string
	}{
		{"running", state.Idle, wire.Terminals{Open: 3, Programs: []string{"node", "vim"}},
			"backend: stopped\nbackend: closed its 3 open terminals, with what ran in them (node, vim)\nremoved backend"},
		{"stopped", state.Stopped, wire.Terminals{Open: 1}, "backend: closed its open terminal, with what ran in it\nremoved backend"},
		{"none", state.Idle, wire.Terminals{}, "backend: stopped\nremoved backend"},
		{"stopped, none", state.Stopped, wire.Terminals{}, "removed backend"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			d := &closingDaemon{&lifeDaemon{controlDaemon: controlDaemon{fakeDaemon: fakeDaemon{"backend": {State: c.st, Inbox: &registry.Inbox{}}}}}, c.open}
			f.env.Dial = direct(d)
			if code := f.run("remove", "backend"); code != 0 {
				t.Fatalf("exit %d %s", code, f.err)
			}
			if out := f.out.String(); !strings.HasPrefix(out, c.want) {
				t.Errorf("remove:\n%s\nwant:\n%s", out, c.want)
			}
			if !slices.Contains(d.calls, "close backend") {
				t.Errorf("the daemon was asked for %q", d.calls)
			}
		})
	}
}

// What a purge would delete is told before it, and is what it deletes: the
// VM of a running agent and its state, never a template another uses.
func TestPurge(t *testing.T) {
	f := newDiskFixture(t)
	b := newUIBackend(f.env)
	ctx := t.Context()
	r, err := b.Removal(ctx, "backend")
	if err != nil || r.Purge == nil {
		t.Fatalf("removal = %+v, %v", r, err)
	}
	if p := *r.Purge; p.Sandbox != "VM" || !p.State || p.Template || p.Bytes != 905_000_000 {
		t.Errorf("purge = %+v", p)
	}
	if r, err := b.Removal(ctx, "infra"); err != nil || r.Purge != nil {
		t.Errorf("infra never ran: %+v, %v", r.Purge, err)
	}
	m, _ := config.LoadMesh(config.MeshFile(f.dir), f.home)
	folder := m.Project("backend").Path
	if err := b.Remove(ctx, "backend", true); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.vms.deleted, []string{"backend-agent"}) {
		t.Errorf("deleted %v", f.vms.deleted)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "state", "backend")); !errors.Is(err, os.ErrNotExist) {
		t.Error("its state is still there")
	}
	if _, err := os.Stat(folder); err != nil {
		t.Errorf("the project folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.dir, "templates", f.used+".smolmachine")); err != nil {
		t.Errorf("the template others use: %v", err)
	}
}

// Removing an agent deletes agentyard's copy of its API key at once, also
// when its VM and state stay. Another agent's copy, and the files that keys
// are kept in, aren't touched: not even one in agentyard's own folder.
func TestRemoveDeletesTheKeyCopy(t *testing.T) {
	for _, purge := range []bool{false, true} {
		f := newDiskFixture(t)
		in := func(name string) string { return filepath.Join(f.dir, "secrets", name) }
		suf := harness.Default().Auth().KeyFile
		source, spare := filepath.Join(f.home, "my-key"), in("spare"+suf)
		os.MkdirAll(in(""), 0o700)
		os.MkdirAll(filepath.Join(f.dir, "state", "infra"), 0o700)
		for _, at := range []string{source, spare, in("backend" + suf), in("infra" + suf)} {
			if err := os.WriteFile(at, []byte("fake-key"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := newUIBackend(f.env).Remove(t.Context(), "backend", purge); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(in("backend" + suf)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("purge %v: the copy of its API key is still there", purge)
		}
		for _, at := range []string{source, spare, in("infra" + suf)} {
			if _, err := os.Stat(at); err != nil {
				t.Errorf("purge %v: %v", purge, err)
			}
		}
		if _, err := os.Stat(filepath.Join(f.dir, "state", "backend")); purge == (err == nil) {
			t.Errorf("purge %v: its state: %v", purge, err)
		}
	}
}

// staysUp is smolvm with a VM that a stop doesn't stop.
type staysUp struct{ *fakeVMs }

func (staysUp) Stop(context.Context, string) error { return nil }

// A purge that couldn't delete everything says so, and what's left.
func TestPurgeLeavesARunningVM(t *testing.T) {
	f := newDiskFixture(t)
	f.env.Smolvm = staysUp{f.vms}
	err := newUIBackend(f.env).Remove(t.Context(), "backend", true)
	if err == nil || !strings.Contains(err.Error(), "backend is removed, but not all") || !strings.Contains(err.Error(), "VM backend-agent (running") {
		t.Errorf("%v", err)
	}
	if len(f.vms.deleted) > 0 {
		t.Errorf("deleted %v", f.vms.deleted)
	}
}

// Another machine's agent: what goes is asked there, and removing it with
// or without a purge happens there, by the app and by the command.
func TestRemoveOnAnotherMachine(t *testing.T) {
	setup := func(t *testing.T) (*fixture, *diskFixture, *closingDaemon, *manager) {
		far := newDiskFixture(t)
		d := &closingDaemon{&lifeDaemon{controlDaemon: controlDaemon{fakeDaemon: fakeDaemon{"backend": {State: state.Idle, Inbox: &registry.Inbox{}}}}},
			wire.Terminals{Open: 2, Programs: []string{"vim"}}}
		far.env.Dial = direct(d)
		for i := range far.vms.ms { // the fake daemon's stop
			if far.vms.ms[i].Name == "backend-agent" {
				far.vms.ms[i].State = "stopped"
			}
		}
		m := newManager(far.env)
		f := newFixture(t)
		mesh := config.MeshFile(filepath.Join(f.home, ".agentyard"))
		if err := os.WriteFile(mesh, []byte("version: 1\nhosts:\n  devbox: { url: ssh://devbox }\nprojects:\n  backend: { host: devbox }\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		f.env.Dial = direct(managedDaemon{host: "devbox", m: m})
		return f, far, d, m
	}
	gone := func(t *testing.T, dir, home string) bool {
		m, err := config.LoadMesh(config.MeshFile(dir), home)
		if err != nil {
			t.Fatal(err)
		}
		return m.Project("backend") == nil && m.ProjectAt(config.Address{Name: "backend", Host: "devbox"}) == nil
	}

	t.Run("app", func(t *testing.T) {
		f, far, _, _ := setup(t)
		b := newUIBackend(f.env)
		r, err := b.Removal(t.Context(), "backend@devbox")
		if err != nil || r.Terminals.Open != 2 || r.Purge == nil || r.Purge.Bytes != 905_000_000 {
			t.Fatalf("removal = %+v, %v", r, err)
		}
		if err := b.Remove(t.Context(), "backend@devbox", true); err != nil {
			t.Fatal(err)
		}
		if !gone(t, far.dir, far.home) || !gone(t, filepath.Join(f.home, ".agentyard"), f.home) || !slices.Equal(far.vms.deleted, []string{"backend-agent"}) {
			t.Errorf("deleted %v there", far.vms.deleted)
		}
	})
	t.Run("command", func(t *testing.T) {
		f, far, d, _ := setup(t)
		if code := f.run("remove", "backend"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if out := f.out.String(); !strings.Contains(out, "backend@devbox: closed its 2 open terminals, with what ran in them (vim)\nremoved backend on devbox, and from this computer's list\n") {
			t.Errorf("%s", out)
		}
		if !slices.Contains(d.calls, "close backend") || !gone(t, far.dir, far.home) || len(far.vms.deleted) > 0 {
			t.Errorf("there: calls %v, deleted %v", d.calls, far.vms.deleted)
		}
	})
	t.Run("command, here only", func(t *testing.T) {
		f, far, d, _ := setup(t)
		if code := f.run("remove", "backend@devbox", "--here"); code != 0 {
			t.Fatalf("exit %d %s", code, f.err)
		}
		if len(d.calls) > 0 || gone(t, far.dir, far.home) || !gone(t, filepath.Join(f.home, ".agentyard"), f.home) {
			t.Errorf("there: calls %v; here gone: %v", d.calls, gone(t, filepath.Join(f.home, ".agentyard"), f.home))
		}
	})
	t.Run("offline", func(t *testing.T) {
		f, _, _, _ := setup(t)
		f.env.Dial = direct(managedDaemon{host: "nobody"})
		if code := f.run("remove", "backend"); code == 0 || !strings.Contains(f.err.String(), "agentyard remove backend@devbox --here only takes it off this computer's list") {
			t.Errorf("exit %d %s", code, f.err)
		}
		if gone(t, filepath.Join(f.home, ".agentyard"), f.home) {
			t.Error("it's off the list, though it may run on there")
		}
	})
}

// With no daemon, one is started for an agent that still has a session on
// agentyard's own Rex server: only a daemon ends what's in it.
func TestRemoveStartsADaemonForWhatsLeft(t *testing.T) {
	was := RexLabels
	t.Cleanup(func() { RexLabels = was })
	RexLabels = func(context.Context, string) ([]string, error) { return []string{"backend"}, nil }
	f := newFixture(t)
	d := &closingDaemon{&lifeDaemon{controlDaemon: controlDaemon{fakeDaemon: fakeDaemon{"backend": {State: state.Idle, Inbox: &registry.Inbox{}}}}}, wire.Terminals{Open: 1}}
	up := false
	f.env.StartDaemon = func(context.Context, string, string) error { up = true; return nil }
	f.env.Dial = func(context.Context, string) (registry.Source, error) {
		if !up {
			return nil, registry.ErrNoDaemon
		}
		return d, nil
	}
	if code := f.run("remove", "backend"); code != 0 || !slices.Contains(d.calls, "close backend") {
		t.Errorf("exit %d %s, daemon started: %v, asked for %q", code, f.err, up, d.calls)
	}
}
