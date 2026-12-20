package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
)

// freshHome points the fixture at an empty agentyard home whose defaults
// use the real base image (debian:trixie-slim), and makes a Go project.
func freshHome(t *testing.T, f *fixture) (smHome, proj string) {
	t.Helper()
	smHome = filepath.Join(f.home, "sm")
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": smHome}[k] }
	proj = filepath.Join(f.home, "code", "api")
	os.MkdirAll(filepath.Join(proj, ".git"), 0o755)
	os.WriteFile(filepath.Join(proj, "go.mod"), []byte("module example.com/api\n\ngo 1.27\n"), 0o644)
	return smHome, proj
}

func TestAddDetectsGo(t *testing.T) {
	f := newFixture(t)
	smHome, _ := freshHome(t, f)
	if code := f.run("add", "~/code/api"); code != 0 {
		t.Fatalf("add: %d %s", code, f.err)
	}
	out := f.out.String()
	for _, want := range []string{
		"  toolchain Go 1.27.5 (go.mod go 1.27)\n",
		"  layers    + go@1.27.5\n",
		"  layers    shared and read-only: each is filled once into ~/.agentyard/layers",
		"  egress    + proxy.golang.org (Go module downloads), sum.golang.org (Go checksum database): at run time\n",
		"  written   to ~/sm/mesh.yaml (projects.api); agentyard detect api re-checks it, add --no-detect skips it\n",
		"isn't built yet: the first start builds it (about a minute)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("add output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "git ") {
		t.Errorf("a git repo got the git warning:\n%s", out)
	}
	mesh, _ := os.ReadFile(filepath.Join(smHome, "mesh.yaml"))
	if !strings.Contains(string(mesh), "    # toolchain detected by agentyard add: Go 1.27.5 (go.mod go 1.27)\n") || !strings.Contains(string(mesh), "    layers: [go@1.27.5]\n") ||
		!strings.Contains(string(mesh), "    egress: [proxy.golang.org, sum.golang.org] # at run time: Go module downloads, Go checksum database\n") {
		t.Errorf("mesh.yaml:\n%s", mesh)
	}
	m, err := config.LoadMesh(filepath.Join(smHome, "mesh.yaml"), f.home)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := spec.Resolve(m, "api")
	if len(s.Toolchain.Init) != 0 || len(s.Toolchain.Layers) != 1 || s.EntrySources["layers"][0] != spec.FromMesh || !strings.Contains(strings.Join(s.Egress, ","), "proxy.golang.org") {
		t.Errorf("spec: init %v layers %v egress %v", s.Toolchain.Init, s.Toolchain.Layers, s.Egress)
	}

	// detect: nothing to change; after a toolchain bump, the diff.
	if code := f.run("detect", "api"); code != 0 || !strings.Contains(f.out.String(), "nothing to change: api's entry in ~/sm/mesh.yaml is up to date") {
		t.Errorf("detect, up to date: %d %q %q", code, f.out, f.err)
	}
	os.WriteFile(filepath.Join(f.home, "code/api/go.mod"), []byte("module example.com/api\n\ngo 1.26\n\ntoolchain go1.26.12\n"), 0o644)
	if code := f.run("detect", "api"); code != 0 {
		t.Fatal(f.err)
	}
	for _, want := range []string{"  layers    + go@1.26.12\n", "            - go@1.27.5\n",
		"  cost      the next start fills go@1.26.12 once", "next: agentyard detect api --apply writes this to ~/sm/mesh.yaml (projects.api)"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("detect diff lacks %q:\n%s", want, f.out)
		}
	}
	if code := f.run("detect", "api", "--apply"); code != 0 || !strings.Contains(f.out.String(), "wrote ~/sm/mesh.yaml (projects.api)") {
		t.Fatalf("detect --apply: %d %q %q", code, f.out, f.err)
	}
	mesh, _ = os.ReadFile(filepath.Join(smHome, "mesh.yaml"))
	if !strings.Contains(string(mesh), "go@1.26.12") || strings.Contains(string(mesh), "go@1.27.5") || strings.Count(string(mesh), "proxy.golang.org") != 1 {
		t.Errorf("after --apply:\n%s", mesh)
	}

	// An entry from before layers: detection's own init lines give way to
	// the layer, and lines you wrote stay.
	old := strings.Replace(string(mesh), "    layers: [go@1.26.12]\n", "    init:\n      - curl -fsSL https://go.dev/dl/go1.26.12.linux-arm64.tar.gz | tar -C /usr/local -xz\n      - ln -sf /usr/local/go/bin/go /usr/local/bin/go && ln -sf /usr/local/go/bin/gofmt /usr/local/bin/gofmt\n      - apt-get install -y sqlite3\n", 1)
	if old == string(mesh) {
		t.Fatalf("no layers line to replace in:\n%s", mesh)
	}
	os.WriteFile(filepath.Join(smHome, "mesh.yaml"), []byte(old), 0o600)
	if code := f.run("detect", "api", "--apply"); code != 0 {
		t.Fatalf("detect --apply (migrate): %d %s", code, f.err)
	}
	for _, want := range []string{"  init      - curl -fsSL https://go.dev/dl/go1.26.12", "  layers    + go@1.26.12\n"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("migration lacks %q:\n%s", want, f.out)
		}
	}
	mesh, _ = os.ReadFile(filepath.Join(smHome, "mesh.yaml"))
	if !strings.Contains(string(mesh), "layers: [go@1.26.12]") || strings.Contains(string(mesh), "go.dev/dl") || !strings.Contains(string(mesh), "apt-get install -y sqlite3") {
		t.Errorf("after migrating:\n%s", mesh)
	}
	if code := f.run("detect", "api", "--json"); code != 0 || !strings.Contains(f.out.String(), `"applied":false`) || !strings.Contains(f.out.String(), `"add_init":[]`) {
		t.Errorf("detect --json: %q", f.out)
	}
	for _, tc := range []struct{ args []string }{{[]string{"detect"}}, {[]string{"detect", "nope"}}} {
		if code := f.run(tc.args...); code == 0 {
			t.Errorf("%v: exit 0", tc.args)
		}
	}
}

func TestAddDetectionOptions(t *testing.T) {
	f := newFixture(t)
	smHome, proj := freshHome(t, f)
	// --no-detect: the one-line entry, no toolchain line.
	if code := f.run("add", "--no-detect", "~/code/api"); code != 0 || strings.Contains(f.out.String(), "toolchain") {
		t.Fatalf("--no-detect: %d %q", code, f.out)
	}
	if b, _ := os.ReadFile(filepath.Join(smHome, "mesh.yaml")); string(b) != "version: 1\nprojects:\n  api: { path: ~/code/api }\n" {
		t.Errorf("mesh.yaml = %q", b)
	}
	f.run("remove", "api")

	// A repo spec that sets its toolchain is left alone.
	os.WriteFile(filepath.Join(proj, ".agentyard.yaml"), []byte("toolchain:\n  init: [\"apt-get install -y golang\"]\n"), 0o644)
	f.run("add", "~/code/api")
	if !strings.Contains(f.out.String(), "toolchain the repo's .agentyard.yaml sets its toolchain: detection skipped") {
		t.Errorf("repo toolchain: %q", f.out)
	}
	f.run("remove", "api")
	os.Remove(filepath.Join(proj, ".agentyard.yaml"))

	// Mesh defaults that already install Go: nothing proposed twice.
	os.WriteFile(filepath.Join(smHome, "mesh.yaml"), []byte("version: 1\ndefaults:\n  init: [\"curl -fsSL https://go.dev/dl/go1.27.5.linux-arm64.tar.gz | tar -C /usr/local -xz\"]\n  egress: [proxy.golang.org]\n"), 0o600)
	f.run("add", "~/code/api")
	if !strings.Contains(f.out.String(), "Go 1.27.5 (go.mod go 1.27; already installed by your other init lines)") || strings.Contains(f.out.String(), "+ curl") {
		t.Errorf("covered by defaults: %q", f.out)
	}
	f.run("remove", "api")

	// Another image: shown, not written.
	os.WriteFile(filepath.Join(smHome, "mesh.yaml"), []byte("version: 1\ndefaults:\n  image: alpine:3\n"), 0o600)
	f.run("add", "~/code/api")
	if !strings.Contains(f.out.String(), "these commands are for debian:trixie, and api's image is alpine:3") ||
		!strings.Contains(f.out.String(), "not written: agentyard detect api --apply writes it anyway") {
		t.Errorf("other image: %q", f.out)
	}
	if b, _ := os.ReadFile(filepath.Join(smHome, "mesh.yaml")); strings.Contains(string(b), "go.dev") {
		t.Errorf("written for another image:\n%s", b)
	}
	// A non-git folder gets the warning.
	os.RemoveAll(filepath.Join(proj, ".git"))
	f.run("remove", "api")
	f.run("add", "~/code/api", "--no-detect")
	if !strings.Contains(f.out.String(), "  git       not a git repository: checkpoints, rollback and land need git (run git init in it to enable them)\n") {
		t.Errorf("no git warning: %q", f.out)
	}
	// A file, not a folder.
	if code := f.run("add", "~/code/api/go.mod"); code != 1 || !strings.Contains(f.err.String(), "is a file, not a folder") {
		t.Errorf("file: %d %q", code, f.err)
	}
}

func TestPeerCommands(t *testing.T) {
	f := newFixture(t)
	if code := f.run("peer", "infra", "frontend"); code != 0 {
		t.Fatal(f.err)
	}
	if want := "✓ infra may now message frontend\n✓ frontend may now message infra\nupdated peers in ~/.agentyard/mesh.yaml (infra → frontend, frontend → infra); agentyard list shows them\n"; f.out.String() != want {
		t.Errorf("peer:\n%s", f.out)
	}
	f.run("list")
	if !strings.Contains(f.out.String(), "\t~/code/infra\t-\tfrontend\n") {
		t.Errorf("list after peer:\n%s", f.out)
	}
	if code := f.run("peer", "frontend", "backend", "--one-way"); code != 0 || f.out.String() != "· frontend → backend: already allowed\nnothing to change in ~/.agentyard/mesh.yaml\n" {
		t.Errorf("peer again: %d %q", code, f.out)
	}
	if code := f.run("unpeer", "frontend", "infra"); code != 0 || !strings.Contains(f.out.String(), "✗ frontend may no longer message infra\n✗ infra may no longer message frontend\n") {
		t.Errorf("unpeer: %d %q", code, f.out)
	}
	for _, tc := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"peer", "frontend"}, 2, "usage: agentyard peer <a> <b>"},
		{[]string{"peer", "frontend", "nope"}, 1, `no agent "nope" (agents: backend, frontend, infra, lead, trainer@devbox; see agentyard list)`},
		{[]string{"peer", "--one-way", "frontend", "lead"}, 1, "lead is an orchestrator: it takes tasks only from you"},
		{[]string{"peer", "frontnd", "backend"}, 1, "did you mean frontend?"},
	} {
		if code := f.run(tc.args...); code != tc.code || !strings.Contains(f.err.String(), tc.err) {
			t.Errorf("%v: exit %d, stderr %q", tc.args, code, f.err)
		}
	}

	// add --peer, repeatable, checked before anything is written.
	os.MkdirAll(filepath.Join(f.home, "code", "docs"), 0o755)
	if code := f.run("add", "~/code/docs", "--peer", "nope"); code != 1 || !strings.Contains(f.err.String(), `--peer: no agent "nope"`) {
		t.Errorf("--peer nope: %d %q", code, f.err)
	}
	if code := f.run("add", "~/code/docs", "--peer", "backend", "--peer", "frontend"); code != 0 || !strings.Contains(f.out.String(), "  peers     backend, frontend (both ways)\n") {
		t.Fatalf("add --peer: %d %q %q", code, f.out, f.err)
	}
	m := mustMesh(t, f)
	if strings.Join(m.Peers["docs"], ",") != "backend,frontend" || !strings.Contains(strings.Join(m.Peers["backend"], ","), "docs") {
		t.Errorf("peers = %v", m.Peers)
	}
}

func TestOfflineStateFromSmolvm(t *testing.T) {
	f := newFixture(t)
	calls := 0
	f.env.Machines = func(context.Context) ([]driver.Machine, error) {
		calls++
		return []driver.Machine{
			{Name: "backend-agent", Exists: true, Running: true, Labels: map[string]string{spec.LabelAgent: "backend"}},
			{Name: "frontend-agent", Exists: true, Running: false},
			{Name: "tessera-agent", Exists: true, Running: true},
			// An ephemeral worker's VM is labelled with its project, but isn't the project's agent.
			{Name: "infra-t-3", Exists: true, Running: true, Labels: map[string]string{spec.LabelAgent: "infra", spec.LabelTask: "t-3", spec.LabelRole: spec.RoleWorker}},
		}, nil
	}
	f.run("list")
	want := "backend\tproject\tunknown\t"
	if !strings.HasPrefix(f.out.String(), want) || !strings.Contains(f.out.String(), "frontend\tproject\tstopped\t") ||
		!strings.Contains(f.out.String(), "infra\tproject\tstopped\t") || !strings.Contains(f.out.String(), "trainer@devbox\tproject\tunknown\t") || calls != 1 {
		t.Errorf("list offline (%d smolvm calls):\n%s", calls, f.out)
	}
	f.run("list", "--json", "-q")
	f.run("list", "--json")
	if !strings.Contains(f.out.String(), `"state":"unknown","stale":null`) || !strings.Contains(f.out.String(), `"state_reason":"daemon_down"`) {
		t.Errorf("list --json offline: %s", f.out)
	}

	if code := f.run("status"); code != 0 {
		t.Fatalf("status: %d %s", code, f.err)
	}
	for _, want := range []string{"daemon: not running (it starts on demand: agentyard up, open or restart)\n", "backend         project       unknown (daemon_down)", "frontend        project       stopped", "lead            orchestrator  stopped", "load: 0 of 5 agents active"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, f.out)
		}
	}
	f.run("status", "--json")
	var st struct {
		DaemonRunning *bool                    `json:"daemon_running"`
		Live          map[string]registry.Live `json:"live"`
		Tasks         []any                    `json:"tasks"`
	}
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || st.DaemonRunning == nil || *st.DaemonRunning || st.Live["frontend"].State != "stopped" || st.Tasks == nil {
		t.Errorf("status --json: %s (%v)", f.out, err)
	}

	// smolvm failing: everything unknown, list still works.
	f.env.Machines = func(context.Context) ([]driver.Machine, error) { return nil, errors.New("no smolvm") }
	if code := f.run("list"); code != 0 || strings.Contains(f.out.String(), "stopped") {
		t.Errorf("smolvm failing: %d %q", code, f.out)
	}
}

func TestEmptyListHint(t *testing.T) {
	f := newFixture(t)
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": filepath.Join(f.home, "none")}[k] }
	f.env.IsTTY = true
	if code := f.run("list"); code != 0 || f.out.Len() != 0 || f.err.String() != "no agents yet: agentyard add <path>\n" {
		t.Errorf("empty list on a tty: %d %q %q", code, f.out, f.err)
	}
	f.env.IsTTY = false
	if code := f.run("list"); code != 0 || f.out.Len() != 0 || f.err.Len() != 0 {
		t.Errorf("empty list piped: %d %q %q", code, f.out, f.err)
	}
	f = newFixture(t)
	f.env.IsTTY = true
	f.run("list", "--state", "idle")
	if f.err.String() != "no agents match (5 in the mesh; agentyard list shows them all)\n" {
		t.Errorf("no match: %q", f.err)
	}
	f.run("status")
	if f.env.IsTTY && !strings.Contains(f.out.String(), "daemon: not running") {
		t.Error("status")
	}
}

func TestLogSentences(t *testing.T) {
	f := newFixture(t)
	db, err := audit.Open(filepath.Join(f.home, ".agentyard", "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().Truncate(time.Second)
	for i, e := range []audit.Entry{
		{Kind: "spawned", Agent: "backend", Detail: map[string]any{"template": "3f2a9c1b04de", "built": false, "created": true, "continue": false}},
		{Kind: "task_created", Agent: "frontend", Task: "t-1", Trace: "tr-1", Detail: map[string]any{"to": "backend", "hop": 1, "wait": true, "bytes": 826}},
		{Kind: "queued", Agent: "backend", Task: "t-1", Detail: map[string]any{"kind": "a2a", "bytes": 900}},
		{Kind: "delivered", Agent: "backend", Task: "t-1", Detail: map[string]any{"kind": "a2a", "attempts": 1, "latency_ms": 312}},
		{Kind: "checkpoint", Agent: "backend", Task: "t-1", Detail: map[string]any{"sha": "a1ed283f00ba"}},
		{Kind: "replied", Agent: "backend", Task: "t-1", Detail: map[string]any{"commit": "a1ed283beef", "breaking": true, "deviations": false}},
		{Kind: "reply_returned", Agent: "frontend", Task: "t-1", Detail: map[string]any{"elapsed_s": 30.2}},
		{Kind: "stopped", Agent: "backend", Detail: map[string]any{"by": "user", "failed": []any{}}},
		{Kind: "brand_new_kind", Agent: "backend", Detail: map[string]any{"x": 1}},
	} {
		e.At = at.Add(time.Duration(i*10) * time.Second)
		if err := db.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	f.env.IsTTY = true
	f.env.Getenv = func(k string) string { return map[string]string{"NO_COLOR": "1"}[k] }
	if code := f.run("log"); code != 0 {
		t.Fatal(f.err)
	}
	clock := func(i int) string {
		return at.Add(time.Duration(i*10) * time.Second).In(mustLoc(t, f.env.TZ)).Format("15:04:05")
	}
	for _, want := range []string{
		clock(0) + "  backend             -      started (template 3f2a9c1b04de, new VM)",
		clock(1) + "  frontend → backend  t-1    task created (826 bytes, waits)",
		clock(3) + "  backend             t-1    delivered the task in 0.3 s",
		clock(4) + "  backend             t-1    checkpoint a1ed283 (agentyard rollback backend t-1 goes back to it)",
		clock(5) + "  backend             t-1    replied in 40 s, commit a1ed283 (breaking)",
		clock(6) + "  frontend            t-1    got the reply as its tool result after 30 s",
		"stopped by user", `brand new kind (x=1)`,
	} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("log lacks %q:\n%s", want, f.out)
		}
	}
	// Piped, and --json: today's format.
	f.env.IsTTY = false
	f.run("log", "-n", "1")
	if !strings.Contains(f.out.String(), "brand_new_kind  backend") {
		t.Errorf("piped log: %q", f.out)
	}
	f.env.IsTTY = true
	f.run("log", "--json", "-n", "1")
	if !strings.HasPrefix(f.out.String(), `{"id":9,`) {
		t.Errorf("log --json: %q", f.out)
	}
}

// log --task on a terminal ends with the task's git trail: the checkpoint
// and the reply's commit, and the rollback that undoes it.
func TestLogTaskFooter(t *testing.T) {
	f := newFixture(t)
	db, err := audit.Open(filepath.Join(f.home, ".agentyard", "audit.db"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range []audit.Entry{
		{Kind: "task_created", Agent: "lead", Task: "t-1", Trace: "tr-1", Detail: map[string]any{"to": "backend", "hop": 1, "wait": true, "bytes": 80}},
		{Kind: "checkpoint", Agent: "backend", Task: "t-1", Detail: map[string]any{"sha": "3589f60aa1"}},
		{Kind: "replied", Agent: "backend", Task: "t-1", Detail: map[string]any{"commit": "a1ed283beef"}},
		{Kind: "task_created", Agent: "lead", Task: "t-2", Trace: "tr-2", Detail: map[string]any{"to": "frontend", "hop": 1, "wait": true, "bytes": 80}},
	} {
		e.At = time.Now()
		if err := db.Record(e); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()
	f.env.IsTTY = true
	f.env.Getenv = func(k string) string { return map[string]string{"NO_COLOR": "1"}[k] }
	f.run("log", "--task", "t-1")
	if !strings.HasSuffix(f.out.String(), "\nt-1: checkpoint 3589f60 before it (refs/agentyard/checkpoints/t-1); reply commit a1ed283. agentyard rollback backend t-1 shows what undoing it removes.\n") {
		t.Errorf("log --task t-1:\n%s", f.out)
	}
	t.Logf("$ agentyard log --task t-1\n%s", f.out)
	f.run("log", "--task", "t-2")
	if strings.Contains(f.out.String(), "checkpoint") {
		t.Errorf("log --task t-2 (no checkpoint, no reply):\n%s", f.out)
	}
	f.env.IsTTY = false
	f.run("log", "--task", "t-1")
	if strings.Contains(f.out.String(), "rollback backend t-1 shows") {
		t.Errorf("piped log --task has the footer:\n%s", f.out)
	}
}

func mustLoc(t *testing.T, tz string) *time.Location {
	l, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// fakeRex is a RexApp: clients appear after Launch if launches is set.
type fakeRex struct {
	clients  []RexClient
	appear   []RexClient // connected once Launch has been called
	selErr   error
	calls    []string
	launched bool
}

func (r *fakeRex) AppClients(_ context.Context, server string) ([]RexClient, error) {
	r.calls = append(r.calls, "ls "+server)
	if r.launched {
		return r.appear, nil
	}
	return r.clients, nil
}
func (r *fakeRex) Select(_ context.Context, server, client, id, window string) error {
	c := "select " + server + " " + client + " " + id
	if window != "" {
		c += " " + window
	}
	r.calls = append(r.calls, c)
	return r.selErr
}
func (r *fakeRex) Launch(context.Context) error {
	r.calls = append(r.calls, "launch")
	r.launched = true
	return nil
}

func TestOpenFocusesRexApp(t *testing.T) {
	app := RexClient{ID: "client:app", Name: "Rex", Local: true}
	for _, tc := range []struct {
		name   string
		server string
		rex    *fakeRex
		args   []string
		calls  string
		hint   string
	}{
		{"focused", "", &fakeRex{clients: []RexClient{app}}, nil, "ls ,select  client:app session:1", ""},
		{"remote control off", "", &fakeRex{clients: []RexClient{app}, selErr: errors.New(`client.perform: refused: Remote Control is off`)}, nil,
			"ls ,select  client:app session:1", "Turn on Rex.app › Settings › General › Remote Control so agentyard open can switch to the session, or press ⌘K S and pick frontend\n"},
		{"launched", "", &fakeRex{appear: []RexClient{app}}, nil, "ls ,launch,ls ,select  client:app session:1", ""},
		{"never connects", "", &fakeRex{}, nil, "ls ,launch,", "Rex.app didn't connect within 300ms: once it's up, press ⌘K S in Rex.app and pick frontend\n"},
		{"other server", "unix:///tmp/rx.sock", &fakeRex{}, nil, "ls unix:///tmp/rx.sock",
			"Rex.app isn't connected to unix:///tmp/rx.sock, so it can't show frontend there; see it with rex -S unix:///tmp/rx.sock capture -s frontend, or connect Rex.app to that server\n"},
		{"--no-focus", "", &fakeRex{clients: []RexClient{app}}, []string{"--no-focus"}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := appConnectWait
			appConnectWait = 300 * time.Millisecond
			defer func() { appConnectWait = old }()
			f := newFixture(t)
			serveLife(t, f)
			f.env.RexServer = "unix:///tmp/rx.sock" // the fake daemon's server
			f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
			f.env.RexServer = tc.server
			f.env.RexApp = tc.rex
			if code := f.run(append([]string{"open", "frontend"}, tc.args...)...); code != 0 {
				t.Fatalf("open: %d %q", code, f.err)
			}
			if f.out.String() != "frontend: open in Rex (session frontend)\n" {
				t.Errorf("stdout = %q", f.out)
			}
			got := strings.Join(tc.rex.calls, ",")
			if tc.name == "never connects" {
				got = got[:len("ls ,launch,")]
			}
			if got != tc.calls {
				t.Errorf("calls = %q, want %q", got, tc.calls)
			}
			if f.err.String() != tc.hint {
				t.Errorf("hint = %q, want %q", f.err, tc.hint)
			}
		})
	}
	// --json: the ids and the outcome in the final event.
	f := newFixture(t)
	serveLife(t, f)
	f.env.StartDaemon(context.Background(), "", "unix:///tmp/rx.sock")
	f.env.RexApp = &fakeRex{clients: []RexClient{app}}
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_REX_SERVER": "unix:///tmp/rx.sock"}[k] }
	f.run("open", "frontend", "--json")
	if !strings.Contains(f.out.String(), `"session_id":"session:1"`) || !strings.Contains(f.out.String(), `"focused":true`) {
		t.Errorf("open --json: %s", f.out)
	}
}

func TestUnknownAgentBeforeDaemon(t *testing.T) {
	f := newFixture(t)
	started := false
	f.env.StartDaemon = func(context.Context, string, string) error { started = true; return errors.New("no") }
	for _, args := range [][]string{{"open", "backnd"}, {"stop", "backnd"}, {"restart", "backnd"}, {"up", "backnd"}, {"reset", "backnd", "--yes"}, {"rollback", "backnd", "t-1"}, {"detect", "backnd"}} {
		if code := f.run(args...); code != 1 || !strings.Contains(f.err.String(), `no agent "backnd" (agents: backend, frontend, infra, lead, trainer@devbox; see agentyard list)`) ||
			!strings.Contains(f.err.String(), "did you mean backend?") {
			t.Errorf("%v: %d %q", args, code, f.err)
		}
	}
	if started {
		t.Error("a typo started the daemon")
	}
}

// RexCLI parses `rex client ls --json` and builds the right command lines.
func TestRexCLI(t *testing.T) {
	var ran []string
	r := RexCLI{Run: func(_ context.Context, name string, args ...string) ([]byte, []byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		if len(args) > 3 && args[len(args)-3] == "client" {
			return []byte(`{"clients":[{"client_id":"client:cli","info":{"kind":"cli","name":"rex"},"principal":{"transport":"unix"},"connection_state":"connected"},
{"client_id":"client:far","label":"studio","info":{"kind":"app","name":"Rex"},"principal":{"transport":"tls"},"connection_state":"connected"},
{"client_id":"client:mac","info":{"kind":"app","name":"Rex"},"principal":{"transport":"unix"},"connection_state":"connected"}]}`), nil, nil
		}
		return nil, []byte("Error: client.perform: refused\n"), errors.New("exit status 3")
	}}
	cl, err := r.AppClients(context.Background(), "")
	if err != nil || len(cl) != 2 || cl[0].ID != "client:mac" || cl[1].Label != "studio" {
		t.Errorf("clients = %+v, %v", cl, err)
	}
	err = r.Select(context.Background(), "unix:///x.sock", "client:mac", "session:9", "")
	if err == nil || err.Error() != "client.perform: refused" || !refusedByApp(err) {
		t.Errorf("select err = %v", err)
	}
	want := []string{"rex --autostart=false --timeout 8s client ls --json", "rex -S unix:///x.sock --autostart=false --timeout 8s -C client:mac do session.select session_id=session:9"}
	if strings.Join(ran, "\n") != strings.Join(want, "\n") {
		t.Errorf("ran:\n%s", strings.Join(ran, "\n"))
	}
}

// The Phase 3 audit kinds read as sentences.
func TestLogSentencesPhase3(t *testing.T) {
	p := newLogPrinter(nil, time.UTC, false, time.Now())
	for _, c := range []struct {
		e    audit.Entry
		want string
	}{
		{audit.Entry{Kind: "paused", Detail: map[string]any{"open": []any{"t-1", "t-2"}, "all": true}}, "paused all delivery (agentyard pause); open: t-1, t-2"},
		{audit.Entry{Kind: "resumed", Trace: "tr-3", Detail: map[string]any{"all": false}}, "resumed trace tr-3 (agentyard resume)"},
		{audit.Entry{Kind: "killed", Trace: "tr-3", Detail: map[string]any{"tasks": []any{"t-4"}}}, "killed trace tr-3 (agentyard kill); cancelled: t-4"},
		{audit.Entry{Kind: "task_canceled", Detail: map[string]any{"killed": true, "delivered": true}}, "killed the task (agentyard kill) (after it was delivered)"},
		{audit.Entry{Kind: "deferred"}, "deferred (agentyard defer): typed in once nobody is at the pane"},
		{audit.Entry{Kind: "touched", Detail: map[string]any{"how": "focused"}}, "a person focused it: idle_timeout no longer applies"},
		{audit.Entry{Kind: "idle_stopped", Detail: map[string]any{"idle_s": 1800, "idle_timeout_s": 1800}}, "idle_timeout: stopping it after 30 min idle"},
		{audit.Entry{Kind: "guardrail", Detail: map[string]any{"limit": "killed", "to": "frontend"}}, "send refused: you killed this trace (agentyard kill) (sending to frontend)"},
		{audit.Entry{Kind: "orchestrator_action", Detail: map[string]any{"did": "stopped backend", "reason": "free memory"}}, "stopped backend (free memory)"},
		{audit.Entry{Kind: "orchestrator_action", Detail: map[string]any{"did": "added docs", "approved_task": "t-4"}}, "added docs, approved by you as t-4"},
		{audit.Entry{Kind: "orchestrator_refused", Detail: map[string]any{"action": "remove_project", "target": "infra", "error": "no such project"}}, "couldn't remove project infra: no such project"},
		{audit.Entry{Kind: "peer_added", Detail: map[string]any{"peer": "infra"}}, "may now send tasks to infra"},
		{audit.Entry{Kind: "settings_changed", Detail: map[string]any{"changes": []any{"model haiku → opus", "inbound auto → queue"}}}, "settings changed: model haiku → opus; inbound auto → queue"},
	} {
		if got, _ := p.sentence(c.e); got != c.want {
			t.Errorf("%s: %q, want %q", c.e.Kind, got, c.want)
		}
	}
}

func TestDiscardUsage(t *testing.T) {
	f := newFixture(t)
	for _, args := range [][]string{{"discard"}, {"discard", "backend"}, {"discard", "backend#x"}, {"discard", "-h"}} {
		if code := f.run(args...); code != 2 {
			t.Errorf("%v: exit %d, %s", args, code, f.err)
		}
	}
	if code := f.run("discard", "nope#t-1"); code == 0 || !strings.Contains(f.err.String(), "nope") {
		t.Errorf("unknown project: %d %s", code, f.err)
	}
	if code := f.run("list", "--kind", "worker"); code != 0 {
		t.Errorf("list --kind worker: %d %s", code, f.err)
	}
}
