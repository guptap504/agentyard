package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// noDaemon is a computer on which none runs, nor may one be started.
func noDaemon(t *testing.T, f *fixture) *fixture {
	f.env.Dial = func(context.Context, string) (registry.Source, error) { return nil, registry.ErrNoDaemon }
	f.env.StartDaemon = func(context.Context, string, string) error { t.Error("it started a daemon"); return nil }
	return f
}

// setup --export and --import carry the settings to an empty home, ask
// first, and start nothing.
func TestSetupExportImport(t *testing.T) {
	f := noDaemon(t, newFixture(t))
	dir := t.TempDir()
	file := filepath.Join(dir, "mine.zip")
	if code := f.run("setup", "--export", file); code != 0 || !strings.Contains(f.out.String(), "Saved agentyard's settings to "+file) || !strings.Contains(f.out.String(), "Not in it: sign-ins") {
		t.Fatalf("export: %d %s%s", code, f.out, f.err)
	}
	if code := f.run("setup", "--export", file); code == 0 || !strings.Contains(f.err.String(), "is there already") {
		t.Errorf("over a file: %d %s", code, f.err)
	}
	if code := f.run("setup", "--export", dir); code != 0 {
		t.Errorf("to a folder: %d %s", code, f.err)
	} else if m, _ := filepath.Glob(filepath.Join(dir, "agentyard-*.zip")); len(m) != 1 {
		t.Errorf("to a folder: %v", m)
	}
	was, err := os.ReadFile(config.MeshFile(filepath.Join(f.home, ".agentyard")))
	if err != nil {
		t.Fatal(err)
	}

	g := noDaemon(t, newFixture(t))
	home := filepath.Join(g.home, ".agentyard")
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(g.home, "code", "backend")); err != nil {
		t.Fatal(err)
	}
	if code := g.run("setup", "--import", file); code == 0 || !strings.Contains(g.err.String(), "--yes does it without asking") {
		t.Errorf("no terminal: %d %s", code, g.err)
	}
	g.env.IsTTY, g.env.Stdin = true, strings.NewReader("\n")
	if code := g.run("setup", "--import", file); code == 0 || !strings.Contains(g.err.String(), "nothing was imported") {
		t.Errorf("Enter: %d %s", code, g.err)
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("asking made %s: %v", home, err)
	}
	g.env.Stdin = strings.NewReader("y\n")
	if code := g.run("setup", "--import", file); code != 0 {
		t.Fatalf("import: %d %s", code, g.err)
	}
	for _, want := range []string{"Agents: ", "Their folder isn't on this computer", "backend (~", "takes the place of", "Imported."} {
		if !strings.Contains(g.out.String(), want) {
			t.Errorf("it doesn't say %q:\n%s", want, g.out)
		}
	}
	a, err := config.ParseMesh("a", was, g.home)
	if err != nil {
		t.Fatal(err)
	}
	b, err := config.LoadMesh(config.MeshFile(home), g.home)
	if err != nil || len(a.Projects) != len(b.Projects) || len(a.Orchestrators) != len(b.Orchestrators) || len(a.Hosts) != len(b.Hosts) {
		t.Errorf("%+v is now %+v, %v", a, b, err)
	}
}

func TestSetupImportFlags(t *testing.T) {
	f := noDaemon(t, newFixture(t))
	for _, args := range [][]string{{"--export", "a", "--import", "b"}, {"--check", "--import", "b"}, {"--id", "own"}, {"--yes"}, {"--import", "b", "--id", "both"}, {"--export", "a", "--yes"}} {
		if code := f.run(append([]string{"setup"}, args...)...); code != 2 {
			t.Errorf("%q: %d %s%s", args, code, f.out, f.err)
		}
	}
	bad := filepath.Join(t.TempDir(), "x.zip")
	if err := os.WriteFile(bad, []byte("PK\x03\x04 no"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.run("setup", "--import", bad, "--yes"); code != 1 || !strings.Contains(f.err.String(), "x.zip can't be imported: it isn't a backup") {
		t.Errorf("damaged: %d %s", code, f.err)
	}
}

// A daemon that runs begins anew only when there's more to read than
// mesh.yaml, and its agents aren't stopped.
func TestImportRestartsTheDaemon(t *testing.T) {
	file := filepath.Join(t.TempDir(), "mine.zip")
	if code := noDaemon(t, newFixture(t)).run("setup", "--export", file); code != 0 {
		t.Fatal("no backup")
	}
	f := newFixture(t)
	dir := filepath.Join(f.home, ".agentyard")
	if err := os.WriteFile(filepath.Join(dir, "id"), []byte("zzz999\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := &lifeDaemon{fakeDaemon: fakeDaemon{"backend": {State: state.Working, Inbox: &registry.Inbox{}}, "frontend": {State: state.Stopped}, "infra@box": {State: state.Idle}}}
	var ctrl registry.Source
	ctrl = &quitting{lifeDaemon: d}
	starts := 0
	f.env.Dial = func(context.Context, string) (registry.Source, error) {
		if ctrl == nil {
			return nil, registry.ErrNoDaemon
		}
		return ctrl, nil
	}
	d.quit = func() { ctrl = nil }
	was := processAlive
	processAlive = func(int) bool { return false }
	t.Cleanup(func() { processAlive = was })
	f.env.StartDaemon = func(context.Context, string, string) error { starts++; ctrl = &quitting{lifeDaemon: d}; return nil }

	if code := f.run("setup", "--import", file, "--id", "own", "--yes"); code != 0 || starts != 0 {
		t.Fatalf("with its own id: %d, %d starts\n%s%s", code, starts, f.out, f.err)
	}
	if out := f.out.String(); !strings.Contains(out, "They run, and go on as they are until you restart or stop them: backend\n") || !strings.Contains(out, "What was here is kept in ~") {
		t.Errorf("it says\n%s", out)
	}
	if code := f.run("setup", "--import", file, "--id", "backup", "--yes"); code != 0 || starts != 1 {
		t.Fatalf("with the backup's id: %d, %d starts\n%s%s", code, starts, f.out, f.err)
	}
	for _, c := range d.calls {
		if !strings.HasPrefix(c, "shutdown") {
			t.Errorf("the daemon was asked to %s", c)
		}
	}
}

// quitting is a daemon in this process that ends when it's asked to.
type quitting struct{ *lifeDaemon }

func (q *quitting) Shutdown(context.Context) error { q.record("shutdown"); q.quit(); return nil }

func (q *quitting) Status(context.Context) (control.Status, error) {
	return control.Status{Daemon: &control.DaemonInfo{PID: 99}}, nil
}
