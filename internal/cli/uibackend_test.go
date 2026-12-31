package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/rexattach"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/ui"
	"github.com/guptap504/agentyard/internal/update"
)

func TestUIBackendNoDaemon(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	ctx := context.Background()
	s := b.Snapshot(ctx)
	if s.Err != nil {
		t.Fatal(s.Err)
	}
	if s.Daemon != nil {
		t.Error("no daemon runs")
	}
	var names []string
	for _, c := range s.Cards {
		names = append(names, c.Address)
	}
	if !slices.Contains(names, "backend") || !slices.Contains(names, "frontend") {
		t.Errorf("cards %v", names)
	}
	if lines, err := b.Log(ctx, 0, 10); err != nil || len(lines) != 0 {
		t.Errorf("no audit log yet: %v %v", lines, err)
	}
	if _, err := b.Pause(ctx, ""); err == nil || !strings.Contains(err.Error(), "isn't running") {
		t.Errorf("pause without a daemon: %v", err)
	}

	// Add ops (an empty folder: nothing to detect), peered with backend.
	if err := os.MkdirAll(filepath.Join(f.home, "code/ops"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := b.PlanAdd(ctx, ui.AddRequest{Path: "~/code/ops", Peers: []string{"backend"}, Detect: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "ops" || !strings.Contains(p.YAML, "ops:") || !strings.Contains(p.YAML, "~/code/ops") {
		t.Errorf("plan %+v", p)
	}
	if err := b.Add(ctx, p); err != nil {
		t.Fatal(err)
	}
	if _, err := b.PlanAdd(ctx, ui.AddRequest{Path: "~/code/ops"}); err == nil || !strings.Contains(err.Error(), "already project ops's folder") {
		t.Errorf("re-adding: %v", err)
	}
	s = b.Snapshot(ctx)
	if !slices.Contains(s.Peers["ops"], "backend") || !slices.Contains(s.Peers["backend"], "ops") {
		t.Errorf("peers %v", s.Peers)
	}

	// Settings round trip.
	set, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	set.Model, set.Inbound, set.CPUs, set.Approval, set.Egress = "opus", "ask", "4", "true", []string{"github.com"}
	if err := b.SaveSettings("ops", set); err != nil {
		t.Fatal(err)
	}
	got, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "opus" || got.Inbound != "ask" || got.CPUs != "4" || got.Approval != "true" || !slices.Equal(got.Egress, []string{"github.com"}) {
		t.Errorf("settings %+v", got)
	}
	if err := b.SaveSettings("ops", ui.Settings{CPUs: "lots"}); err == nil {
		t.Error("CPUs lots")
	}

	// Access, tools and MCP: saved, read back, and kept by a save that
	// doesn't touch them (the dashboard's form loads, edits, saves).
	got.Reads, got.Ports, got.Permissions, got.Allow = []string{"backend"}, []string{"8080"}, "allow", []string{"Bash(go test:*)"}
	got.MCP = []ui.MCPServer{{Name: "docs", URL: "https://mcp.example.com/sse"}}
	if err := b.SaveSettings("ops", got); err != nil {
		t.Fatal(err)
	}
	meshPath := filepath.Join(f.home, ".agentyard/mesh.yaml")
	before, _ := os.ReadFile(meshPath)
	again, err := b.Settings("ops")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(again.Reads, []string{"backend"}) || again.Permissions != "allow" || len(again.MCP) != 1 || again.MCP[0].URL != "https://mcp.example.com/sse" {
		t.Errorf("access settings %+v", again)
	}
	if err := b.SaveSettings("ops", again); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(meshPath); string(after) != string(before) {
		t.Errorf("a save of what was loaded changed mesh.yaml:\n%s\nto\n%s", before, after)
	}
	if err := b.SaveSettings("ops", ui.Settings{Permissions: "allow"}); err == nil || !strings.Contains(err.Error(), "at least one rule") {
		t.Errorf("allow with no rules: %v", err)
	}
	got = again
	got.Reads, got.Ports, got.Permissions, got.Allow, got.MCP = nil, nil, "", nil, nil
	got.Model, got.Approval, got.CPUs, got.Egress, got.Inbound = "", "", "", nil, ""
	if err := b.SaveSettings("ops", got); err != nil {
		t.Fatal(err)
	}
	mesh, _ := os.ReadFile(filepath.Join(f.home, ".agentyard/mesh.yaml"))
	if !strings.Contains(string(mesh), "  ops: { path: ~/code/ops }\n") {
		t.Errorf("clearing every setting should leave ops as it was added:\n%s", mesh)
	}

	// One-way unpeer, then remove.
	if err := b.Unpeer("backend", "ops", true); err != nil {
		t.Fatal(err)
	}
	s = b.Snapshot(ctx)
	if slices.Contains(s.Peers["backend"], "ops") || !slices.Contains(s.Peers["ops"], "backend") {
		t.Errorf("peers after one-way unpeer %v", s.Peers)
	}
	if err := b.Remove(ctx, "ops", false); err != nil {
		t.Fatal(err)
	}
	for _, c := range b.Snapshot(ctx).Cards {
		if c.Address == "ops" {
			t.Error("ops still listed")
		}
	}
}

// Look reads windows and a preview from the agent's Rex server.
func TestUIBackendLook(t *testing.T) {
	f := newFixture(t)
	f.env.RexServer = "unix:///tmp/smtest-rx.sock"
	var asked rexattach.LookOptions
	f.env.Look = func(_ context.Context, o rexattach.LookOptions) (rexattach.Peek, error) {
		asked = o
		return rexattach.Peek{Windows: []rexattach.Window{{ID: "w1", Label: "agent", Active: true}, {ID: "w2", Label: "shell"}}, Window: "w2", Lines: []string{"$ ls"}}, nil
	}
	b := newUIBackend(f.env)
	ctx := context.Background()
	if _, err := b.Look(ctx, "backend", "w2", 10); err == nil || !strings.Contains(err.Error(), "isn't in the mesh") {
		t.Errorf("look before any snapshot: %v", err)
	}
	b.Snapshot(ctx)
	l, err := b.Look(ctx, "backend", "w2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if asked.Addr != "unix:///tmp/smtest-rx.sock" || asked.Session != "backend" || asked.Window != "w2" || asked.Lines != 10 {
		t.Errorf("asked %+v", asked)
	}
	if len(l.Windows) != 2 || l.Windows[1].Label != "shell" || l.Window != "w2" || l.Lines[0] != "$ ls" {
		t.Errorf("look %+v", l)
	}
	if _, err := b.Look(ctx, "trainer@devbox", "", 10); err == nil || !strings.Contains(err.Error(), "runs on devbox") {
		t.Errorf("remote look: %v", err)
	}

}

// A linked host is outdated when its build isn't the one host add would
// copy there (the CLI's linux-<arch> build beside it), or when its hello
// has no build at all; a build it can't install here isn't judged.
func TestLinkOutdated(t *testing.T) {
	// The machine's arch, and one that has no build beside the CLI: neither
	// is this host's own (binaryFor gives the CLI itself for that).
	arch, other := "amd64", "riscv64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		arch = "arm64"
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "agentyard")
	os.WriteFile(exe, []byte("the cli"), 0o755)
	linux := filepath.Join(dir, "linux-"+arch, "agentyard")
	os.MkdirAll(filepath.Dir(linux), 0o755)
	os.WriteFile(linux, []byte("linux build one"), 0o755)
	b := newUIBackend(Env{Exe: exe})
	cur := update.BuildIDOf(linux)
	for _, c := range []struct {
		l    control.LinkInfo
		want bool
	}{
		{control.LinkInfo{Up: true, Build: cur, Platform: "linux/" + arch}, false},
		{control.LinkInfo{Up: true, Build: "0123456789ab", Platform: "linux/" + arch}, true},
		{control.LinkInfo{Up: true}, true},                                                     // predates builds in hellos
		{control.LinkInfo{Up: false, Build: "0123456789ab", Platform: "linux/" + arch}, false}, // not linked: unknown
		{control.LinkInfo{Up: true, Build: "0123456789ab", Platform: "linux/" + other}, false}, // no build for it here
	} {
		if got := b.outdated(c.l); got != c.want {
			t.Errorf("outdated(%+v) = %v, want %v", c.l, got, c.want)
		}
	}
	// A new build there (make linux, or a new app): the cache sees it.
	os.WriteFile(linux, []byte("linux build two, longer"), 0o755)
	if !b.outdated(control.LinkInfo{Up: true, Build: cur, Platform: "linux/" + arch}) {
		t.Error("the old build isn't outdated after a new one replaced it")
	}
}

// Saving a form writes what the user changed in it: an edit of mesh.yaml
// made while it was open stays.
func TestSaveSettingsOverAHandEdit(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	before := "version: 1\nprojects:\n  backend:\n    path: ~/code/backend\n    init:\n      - |\n        cat <<X\n        two\n        X\n    egress: [a.com]\n"
	os.WriteFile(path, []byte(before), 0o600)
	was, err := b.Settings("backend")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte(before+"    model: opus # mine\n    approval_required: true\n"), 0o600)
	next := was
	next.Was, next.Description, next.Egress = &was, "the API", nil
	if err := b.SaveSettings("backend", next); err != nil {
		t.Fatal(err)
	}
	got, _ := b.Settings("backend")
	text, _ := os.ReadFile(path)
	if got.Model != "opus" || got.Approval != "true" || got.Description != "the API" || len(got.Egress) != 0 || !slices.Equal(got.Init, was.Init) || !strings.Contains(string(text), "# mine") {
		t.Errorf("%+v\n%s", got, text)
	}
}

// Start commands are saved as they were typed, for a project and an
// orchestrator; a form that knows none of them (an older app's) leaves them.
func TestStartCommandsSettings(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	os.WriteFile(path, []byte("version: 1\nprojects:\n  backend: { path: ~/code/backend, model: opus } # mine\norchestrator:\n  lead: { coordinates: [backend] }\n"), 0o600)
	for _, name := range []string{"backend", "lead"} {
		for _, text := range []string{
			"source .venv/bin/activate",
			"source .venv/bin/activate\nexport A='it is' B=\"$HOME: #1\"\n\n  # 日本 \\ {x}\n",
			"cat <<'X'\n---\n\ttab: yes\nX\n: \"%s\" `date` $(id)",
		} {
			was, err := b.Settings(name)
			if err != nil || was.ShellStart == nil {
				t.Fatalf("%s: %+v, %v", name, was, err)
			}
			next := was
			next.Was, next.ShellStart = &was, &text
			if err := b.SaveSettings(name, next); err != nil {
				t.Fatalf("%s: %q: %v", name, text, err)
			}
			got, err := b.Settings(name)
			if err != nil || strings.TrimSpace(*got.ShellStart) != strings.TrimSpace(text) {
				t.Errorf("%s: saved %q, read %q (%v)", name, text, *got.ShellStart, err)
			}
		}
		was, _ := b.Settings(name)
		old := was
		old.ShellStart, old.Description = nil, "changed"
		old.Was = &was
		if err := b.SaveSettings(name, old); err != nil {
			t.Fatal(err)
		}
		if got, _ := b.Settings(name); *got.ShellStart != *was.ShellStart {
			t.Errorf("%s: an older app's save changed them to %q", name, *got.ShellStart)
		}
		was, _ = b.Settings(name)
		none, next := "", was
		next.Was, next.ShellStart = &was, &none
		if err := b.SaveSettings(name, next); err != nil {
			t.Fatal(err)
		}
	}
	if text, _ := os.ReadFile(path); strings.Contains(string(text), "shell_start") || !strings.Contains(string(text), "# mine") {
		t.Errorf("after clearing them:\n%s", text)
	}
}

// The settings of an orchestrator are read and saved like a project's, with
// the projects it coordinates.
func TestOrchestratorSettings(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	os.WriteFile(path, []byte("version: 1\nprojects:\n  backend: { path: ~/code/backend }\n  web: { path: ~/code/web }\n# mine\norchestrator:\n  lead: { coordinates: [backend], model: opus, layers: [go@1.27.5] } # plans\n"), 0o600)
	was, err := b.Settings("lead")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(was.Coordinates, []string{"backend"}) || was.Model != "opus" || was.Toolchains != nil {
		t.Errorf("%+v", was)
	}
	next := was
	next.Was, next.Coordinates, next.Model, next.Egress = &was, []string{"backend", "web"}, "sonnet", []string{"github.com"}
	if err := b.SaveSettings("lead", next); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(path)
	for _, want := range []string{"# mine", "coordinates: [backend, web]", "model: sonnet", "layers: [go@1.27.5]", "egress: [github.com]", "# plans"} {
		if !strings.Contains(string(text), want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	next.Was, next.Isolation = &was, "none"
	if err := b.SaveSettings("lead", next); err == nil || !strings.Contains(err.Error(), "always has a sandbox") {
		t.Errorf("no isolation: %v", err)
	}
}

// A project whose folder was moved is told where it is now; what else its
// entry has stays.
func TestMoveFolder(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	os.WriteFile(path, []byte("version: 1\nprojects:\n  backend: { path: ~/code/gone, model: opus } # mine\n  web: { path: ~/code/web }\n"), 0o600)
	for _, d := range []string{"code/web", "code/new"} {
		os.MkdirAll(filepath.Join(f.home, d), 0o755)
	}
	for dir, want := range map[string]string{"code/web": "already project web's", "code/none": "no folder at", "..": "above the home folder"} {
		if err := b.MoveFolder("backend", filepath.Join(f.home, dir)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", dir, err)
		}
	}
	if err := b.MoveFolder("backend", filepath.Join(f.home, "code/new")); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); !strings.Contains(string(got), "path: ~/code/new, model: opus } # mine") {
		t.Errorf("%s", got)
	}
}

// Of two asks for one orchestrator the second is refused; it doesn't change
// the first's.
func TestAddOrchestratorTwice(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	os.WriteFile(path, []byte("version: 1\nprojects:\n  backend: { path: ~/code/backend }\n"), 0o600)
	errs := make(chan error, 8)
	for i := range cap(errs) {
		go func() {
			errs <- b.AddOrchestrator(context.Background(), ui.OrchestratorRequest{Name: "boss", Model: "m" + strconv.Itoa(i), Coordinates: []string{"backend"}})
		}()
	}
	added := 0
	for range cap(errs) {
		if err := <-errs; err == nil {
			added++
		} else if !strings.Contains(err.Error(), "already") {
			t.Error(err)
		}
	}
	if added != 1 {
		t.Errorf("added %d times", added)
	}
}

// mesh.yaml gone for a moment, as an editor saving it does, isn't a mesh of
// no agents.
func TestSnapshotMeshGone(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	path := filepath.Join(f.home, ".agentyard/mesh.yaml")
	good := []byte("version: 1\nprojects:\n  backend: { path: ~/code/backend }\n")
	os.WriteFile(path, good, 0o600)
	if s := b.Snapshot(context.Background()); s.Err != nil || len(s.Cards) != 1 {
		t.Fatal(s.Err, s.Cards)
	}
	os.WriteFile(path, nil, 0o600)
	if s := b.Snapshot(context.Background()); s.Err == nil {
		t.Error("empty: no error")
	}
	os.Remove(path)
	if s := b.Snapshot(context.Background()); s.Err == nil {
		t.Error("missing: no error")
	}
	b.goneAt = time.Now().Add(-time.Minute)
	if s := b.Snapshot(context.Background()); s.Err != nil || len(s.Cards) != 0 {
		t.Error("gone for good:", s.Err)
	}
	os.WriteFile(path, good, 0o600)
	if s := b.Snapshot(context.Background()); s.Err != nil || len(s.Cards) != 1 {
		t.Error("back:", s.Err)
	}
}

// With a typo in mesh.yaml the daemon still says how the agents are.
func TestSnapshotMeshTypo(t *testing.T) {
	f := newFixture(t)
	f.env.Dial = func(context.Context, string) (registry.Source, error) {
		return fakeDaemon{"backend": {State: state.Working}}, nil
	}
	b := newUIBackend(f.env)
	os.WriteFile(filepath.Join(f.home, ".agentyard/mesh.yaml"), []byte("projects: [\n"), 0o600)
	if s := b.Snapshot(context.Background()); s.Err == nil || s.Live["backend"].State != state.Working {
		t.Errorf("%v, %+v", s.Err, s.Live)
	}
}

// A folder that went away between the check and the add isn't added.
func TestAddFolderGone(t *testing.T) {
	f := newFixture(t)
	b := newUIBackend(f.env)
	dir := filepath.Join(t.TempDir(), "new")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err := b.PlanAdd(t.Context(), ui.AddRequest{Path: dir, Name: "new"})
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(dir)
	before, _ := os.ReadFile(b.meshFile())
	if err := b.Add(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "isn't there any more") {
		t.Errorf("added: %v", err)
	}
	if after, _ := os.ReadFile(b.meshFile()); string(after) != string(before) {
		t.Error("mesh.yaml changed")
	}
}

// A stream of events that the daemon's end ended is let go of then: the app
// opens one for every daemon that comes, for as long as it runs.
func TestEventsLeaveNothing(t *testing.T) {
	f := newFixture(t)
	dir := testkit.ShortDir(t)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }
	b := newUIBackend(f.env)
	ctx, quit := context.WithCancel(context.Background()) // the app's
	defer quit()
	before := runtime.NumGoroutine()
	const daemons = 20
	for range daemons {
		ln, err := net.Listen("unix", control.SocketPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		sctx, stop := context.WithCancel(context.Background())
		served := make(chan struct{})
		go func() {
			defer close(served)
			control.Serve(sctx, ln, &eventDaemon{lifeDaemon: &lifeDaemon{fakeDaemon: fakeDaemon{}}, hub: &progress.Hub{}})
		}()
		c, err := b.Events(ctx)
		if err != nil {
			t.Fatal(err)
		}
		stop()
		late := time.After(30 * time.Second)
		for open := true; open; {
			select {
			case _, open = <-c:
			case <-late:
				t.Fatal("the daemon ended, and its events haven't")
			}
		}
		<-served
	}
	for i := 0; runtime.NumGoroutine() >= before+daemons; i++ {
		if i == 100 {
			buf := make([]byte, 4<<10)
			t.Fatalf("%d goroutines before, %d after %d daemons:\n%s", before, runtime.NumGoroutine(), daemons, buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(20 * time.Millisecond)
	}
}
