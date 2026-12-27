package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/testkit"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/detect"
	"github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/template"
	"github.com/guptap504/agentyard/internal/wire"
)

var updateGolden = flag.Bool("update", false, "rewrite the golden files")

var createHash = regexp.MustCompile(`(agentyard\.create(?:=|": "))[0-9a-f]{12}`)

// homeLabel is the agentyard.home label: it hashes the temp home.
var homeLabel = regexp.MustCompile(`(agentyard\.home(?:=|": "))[0-9a-f]{12}`)

// fixture is a fake user home with the PLAN.md §8 example mesh: projects
// under ~/code, specs for backend and frontend, and ~/.agentyard/mesh.yaml.
type fixture struct {
	home string
	env  Env
	out  *bytes.Buffer
	err  *bytes.Buffer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	home := t.TempDir()
	for _, p := range []string{"frontend", "backend", "infra"} {
		if err := os.MkdirAll(filepath.Join(home, "code", p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	copyFile(t, "testdata/backend.agentyard.yaml", filepath.Join(home, "code/backend/.agentyard.yaml"))
	copyFile(t, "testdata/frontend.agentyard.yaml", filepath.Join(home, "code/frontend/.agentyard.yaml"))
	copyFile(t, "testdata/mesh.yaml", filepath.Join(home, ".agentyard/mesh.yaml"))
	// A command that reaches a real smolvm (one on PATH) works in a data
	// dir of its own, never the user's.
	t.Setenv("SMOLVM_DATA_DIR", filepath.Join(home, "smolvm"))
	f := &fixture{home: home, out: &bytes.Buffer{}, err: &bytes.Buffer{}}
	f.env = Env{
		Stdout:   f.out,
		Stderr:   f.err,
		Getenv:   func(k string) string { return map[string]string{"TERM": "xterm-256color"}[k] },
		UserHome: home,
		Cwd:      home,
		TZ:       "Asia/Kolkata",
	}
	return f
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) run(args ...string) int {
	f.out.Reset()
	f.err.Reset()
	return Run(context.Background(), args, f.env)
}

// golden compares got (with the temp home replaced by $HOME) with
// testdata/<name>.golden; go test -update rewrites it.
func (f *fixture) golden(t *testing.T, name string, got string) {
	t.Helper()
	for _, esc := range []string{`\`, `\\`, `\\\\`} { // as is, in JSON, in a file in JSON
		got = strings.ReplaceAll(got, strings.ReplaceAll(f.home, `\`, esc), "$HOME")
	}
	got = testkit.UnixUnder(got, "$HOME")
	// The create label hashes the create argv, which holds the temp home.
	got = createHash.ReplaceAllString(got, "${1}<create-hash>")
	got = homeLabel.ReplaceAllString(got, "${1}<home-id>")
	path := filepath.Join("testdata", name+".golden")
	if *updateGolden {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if got != string(want) {
		t.Errorf("%s differs from %s:\n--- got\n%s\n--- want\n%s", name, path, got, want)
	}
}

func TestListGolden(t *testing.T) {
	for _, tc := range []struct {
		golden string
		tty    bool
		width  int
		args   []string
	}{
		{"list.tsv", false, 0, []string{"list"}},  // piped: TSV is the default
		{"list.table", true, 0, []string{"list"}}, // terminal: table with colour
		{"list.table-nocolor", false, 0, []string{"list", "--format", "table"}},
		{"list.table-narrow", false, 100, []string{"list", "--format", "table"}},
		{"list.json", false, 0, []string{"list", "--json"}},
		{"list.json-format", false, 0, []string{"list", "--format", "json"}},
		{"list.q", true, 0, []string{"list", "-q"}},
		{"list.filter-kind-host", false, 0, []string{"list", "--kind", "project", "--host", "local"}},
		{"list.filter-state-json", false, 0, []string{"list", "--json", "--state", "unknown", "--host", "devbox"}},
		{"list.filter-none", false, 0, []string{"list", "--state", "idle,blocked"}},
	} {
		t.Run(tc.golden, func(t *testing.T) {
			f := newFixture(t)
			f.env.IsTTY, f.env.Width = tc.tty, tc.width
			if code := f.run(tc.args...); code != 0 {
				t.Fatalf("exit %d: %s", code, f.err)
			}
			if f.err.Len() != 0 {
				t.Errorf("stderr: %s", f.err)
			}
			f.golden(t, tc.golden, f.out.String())
		})
	}
}

func TestListJSONLinesShape(t *testing.T) {
	f := newFixture(t)
	f.run("list", "--json")
	lines := strings.Split(strings.TrimSuffix(f.out.String(), "\n"), "\n")
	if len(lines) != 5 {
		t.Fatalf("want one line per agent, got %d", len(lines))
	}
	fields := []string{"address", "name", "host", "kind", "state", "stale", "harness", "model", "lifecycle", "inbound", "approval_required", "inbox", "task", "trace", "path", "rex_session", "description", "updated_at", "state_reason"}
	for _, l := range lines {
		var obj map[string]any
		if err := json.Unmarshal([]byte(l), &obj); err != nil {
			t.Fatal(err)
		}
		for _, k := range fields {
			if _, ok := obj[k]; !ok {
				t.Errorf("%s: field %s missing (absent values must be null)", obj["address"], k)
			}
		}
		if obj["state"] != "unknown" {
			t.Errorf("no daemon: state must be unknown, got %v", obj["state"])
		}
	}
}

// fakeDaemon stands in for the daemon a later slice adds.
type fakeDaemon map[string]registry.Live

func (d fakeDaemon) Live(context.Context) (map[string]registry.Live, error) { return d, nil }

func TestListWithLiveState(t *testing.T) {
	f := newFixture(t)
	at := time.Date(2026, 12, 17, 10, 4, 11, 0, time.UTC)
	stale := false
	task, trace := "t-81", "tr-3"
	f.env.Dial = func(context.Context, string) (registry.Source, error) {
		return fakeDaemon{
			"backend":  {State: state.Working, Stale: &stale, Inbox: &registry.Inbox{Queued: 1}, Task: &task, Trace: &trace, UpdatedAt: &at},
			"frontend": {State: state.Unknown, StateReason: state.ReasonSignalsDisagree, Inbox: &registry.Inbox{}},
			"infra":    {State: state.Blocked, Inbox: &registry.Inbox{AwaitingApproval: 2}},
			"lead":     {State: state.Idle},
		}, nil
	}
	f.env.IsTTY = true
	f.run("list")
	f.golden(t, "list-live.table", f.out.String())
	f.env.IsTTY = false
	f.run("list", "--json", "--state", "working,blocked,unknown", "--host", "local")
	f.golden(t, "list-live.json", f.out.String())
	f.run("list", "-q", "--state", "idle")
	if f.out.String() != "lead\n" {
		t.Errorf("-q --state idle = %q", f.out)
	}
}

func TestListEdgeCases(t *testing.T) {
	f := newFixture(t)
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": filepath.Join(f.home, "empty")}[k] }
	if code := f.run("list"); code != 0 || f.out.Len() != 0 {
		t.Errorf("no mesh.yaml: exit %d, out %q (want 0 and nothing)", code, f.out)
	}
	if code := f.run("list", "--json"); code != 0 || f.out.Len() != 0 {
		t.Errorf("empty --json: exit %d", code)
	}

	f = newFixture(t)
	os.WriteFile(filepath.Join(f.home, ".agentyard/mesh.yaml"), []byte("projects:\n  a: { path: ~/a, inbound: never }\n"), 0o600)
	if code := f.run("list"); code != 1 || !strings.Contains(f.err.String(), `agentyard: ~/.agentyard/mesh.yaml:2:28: projects.a.inbound: "never" is not one of auto, ask, queue`) {
		t.Errorf("bad config: exit %d, stderr %q", code, f.err)
	}

	f = newFixture(t)
	os.WriteFile(filepath.Join(f.home, "code/backend/.agentyard.yaml"), []byte("peers: [x]\n"), 0o600)
	if code := f.run("list"); code != 0 || !strings.Contains(f.out.String(), "backend") || !strings.Contains(f.err.String(), "~/code/backend/.agentyard.yaml:1:1: spec: unknown key \"peers\"") {
		t.Errorf("bad repo spec: exit %d, stderr %q", code, f.err)
	}

	f = newFixture(t)
	os.RemoveAll(filepath.Join(f.home, "code/infra"))
	if code := f.run("list", "-q"); code != 0 || !strings.Contains(f.out.String(), "infra") || !strings.Contains(f.err.String(), "warning: project folder ~/code/infra is missing") {
		t.Errorf("missing folder: exit %d, out %q, err %q", code, f.out, f.err)
	}

	for _, tc := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"list", "--watch", "--json"}, 1, "list --watch needs the agentyard daemon"},
		{[]string{"list", "--watch"}, 2, "--watch prints JSON Lines: add --json"},
		{[]string{"list", "--json", "--format", "tsv"}, 2, "--json conflicts with --format tsv"},
		{[]string{"list", "--format", "yaml"}, 2, `--format "yaml": use table, tsv or json`},
		{[]string{"list", "--state", "sleeping"}, 2, `unknown state "sleeping"`},
		{[]string{"list", "--kind", "vm"}, 2, `--kind "vm"`},
		{[]string{"list", "backend"}, 2, "list takes no arguments"},
		{[]string{"list", "--bogus"}, 2, "flag provided but not defined: -bogus"},
	} {
		f := newFixture(t)
		if code := f.run(tc.args...); code != tc.code || !strings.Contains(f.err.String(), tc.err) {
			t.Errorf("%v: exit %d (want %d), stderr %q (want %q)", tc.args, code, tc.code, f.err, tc.err)
		}
	}
}

func TestSpecGolden(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ golden, agent string }{
		{"spec-backend.txt", "backend"},
		{"spec-frontend.txt", "frontend"},
		{"spec-lead.txt", "lead"},
		{"spec-trainer.txt", "trainer@devbox"},
	} {
		if code := f.run("spec", tc.agent); code != 0 {
			t.Fatalf("%s: exit %d: %s", tc.agent, code, f.err)
		}
		f.golden(t, tc.golden, f.out.String())
	}
	if code := f.run("spec", "--json", "backend"); code != 0 {
		t.Fatal(f.err)
	}
	f.golden(t, "spec-backend.json", f.out.String())

	var out struct {
		Spec     struct{ Name string }
		Template struct{ Hash string }
		Plan     struct {
			Credentials []struct{ Env, Source, File string }
		}
	}
	if err := json.Unmarshal(f.out.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Spec.Name != "backend" || len(out.Template.Hash) != 12 || out.Plan.Credentials[0].Env != "AGENTYARD_CLAUDE_TOKEN" {
		t.Errorf("spec json = %+v", out)
	}

	// A conversation in the state dir turns on --continue; egress_remove shows.
	conv := filepath.Join(f.home, ".agentyard/state/backend/claude/projects/-workspace")
	os.MkdirAll(conv, 0o700)
	os.WriteFile(filepath.Join(conv, "s1.jsonl"), []byte("{}\n"), 0o600)
	mesh, _ := os.ReadFile(filepath.Join(f.home, ".agentyard/mesh.yaml"))
	os.WriteFile(filepath.Join(f.home, ".agentyard/mesh.yaml"),
		[]byte(strings.Replace(string(mesh), "lifecycle: resident }", "lifecycle: resident, egress_remove: [registry.npmjs.org] }", 1)), 0o600)
	if code := f.run("spec", "backend"); code != 0 {
		t.Fatal(f.err)
	}
	for _, want := range []string{"--permission-mode bypassPermissions --continue '<envelope>'", "  egress_remove      registry.npmjs.org  [mesh]\n",
		"  egress             github.com [defaults], proxy.golang.org [defaults], sum.golang.org [repo], mcp.linear.app [repo]\n"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("spec backend with a conversation lacks %q", want)
		}
	}
	if strings.Contains(f.out.String(), "no --continue yet") {
		t.Error("stale note")
	}

	for _, tc := range []struct {
		args []string
		code int
		err  string
	}{
		{[]string{"spec"}, 2, "spec takes one agent"},
		{[]string{"spec", "nope"}, 1, `no agent "nope" (agents: backend, frontend, infra, lead, trainer@devbox; see agentyard list)`},
		{[]string{"spec", "backnd"}, 1, "did you mean backend?"},
		{[]string{"spec", "trainer"}, 1, `no agent "trainer": trainer is on host devbox, so write trainer@devbox`},
	} {
		if code := f.run(tc.args...); code != tc.code || !strings.Contains(f.err.String(), tc.err) {
			t.Errorf("%v: exit %d, stderr %q", tc.args, code, f.err)
		}
	}
}

func TestAddRemove(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "My Docs"), 0o755)
	os.WriteFile(filepath.Join(f.home, "code", "My Docs", ".agentyard.yaml"), []byte("access: { reads: [backend] }\n"), 0o600)
	f.env.Cwd = filepath.Join(f.home, "code")
	if code := f.run("add", "My Docs"); code != 0 {
		t.Fatalf("add: %s", f.err)
	}
	if want := "added my-docs (~/code/My Docs)\n" +
		"  spec      ~/code/My Docs/.agentyard.yaml\n" +
		"  agent     claude, the harness's default model, permissions skip, lifecycle on-demand\n" +
		"  toolchain none detected: the template has git, curl, ripgrep, jq, vim, make, a C compiler and python3 (add toolchain init for more)\n" +
		"  git       not a git repository: checkpoints, rollback and land need git (run git init in it to enable them)\n" +
		"  template  f353c3eb5ebf isn't built yet: the first start builds it (a few minutes), or run agentyard build my-docs now\n" +
		"next: agentyard open my-docs\n"; f.out.String() != want || !strings.Contains(f.err.String(), "access.reads is ignored") {
		t.Errorf("add output %q, stderr %q", f.out, f.err)
	}
	mesh, _ := os.ReadFile(filepath.Join(f.home, ".agentyard/mesh.yaml"))
	if !strings.Contains(string(mesh), "  my-docs: { path: ~/code/My Docs }\n") || !strings.Contains(string(mesh), "# who may message whom") {
		t.Errorf("mesh.yaml after add:\n%s", mesh)
	}
	f.run("list", "-q")
	if !strings.Contains(f.out.String(), "my-docs\n") {
		t.Errorf("list after add: %q", f.out)
	}
	os.WriteFile(filepath.Join(f.home, "code", "My Docs", ".agentyard.yaml"), nil, 0o600)
	if code := f.run("remove", "my-docs"); code != 0 {
		t.Fatal(f.err)
	}
	os.MkdirAll(filepath.Join(f.home, "code", "api"), 0o755)
	copyFile(t, "testdata/backend.agentyard.yaml", filepath.Join(f.home, "code", "api", ".agentyard.yaml"))
	// A cached template: the first start takes seconds.
	s, err := spec.ResolveHeld(mustMesh(t, f), "backend", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.seedCached(t, s)
	if code := f.run("add", "~/code/api"); code != 0 {
		t.Fatal(f.err)
	}
	if want := "added api (~/code/api)\n" +
		"  spec      ~/code/api/.agentyard.yaml\n" +
		"  agent     claude, model opus, permissions skip, lifecycle on-demand\n" +
		"  toolchain the repo's .agentyard.yaml sets its toolchain: detection skipped\n" +
		"  asks      MCP server linear (new: https://mcp.linear.app/mcp)\n" +
		"  asks      MCP server postgres (new: runs npx -y @modelcontextprotocol/server-postgres postgresql://localhost/dev)\n" +
		"  asks      setup command `apk add go postgresql-client`\n" +
		"  asks      MCP packages (none) → @modelcontextprotocol/server-postgres\n" +
		"  asks      cpus (none) → 4\n" +
		"  asks      memory (none) → 4096\n" +
		"  asks      egress +sum.golang.org\n" +
		"  asks      egress +mcp.linear.app\n" +
		"            the first start shows this in full, and applies it only if you allow it\n" +
		"  git       not a git repository: checkpoints, rollback and land need git (run git init in it to enable them)\n" +
		"  template  " + s.TemplateHash() + " is cached: the first start takes seconds\n" +
		"next: agentyard open api\n"; f.out.String() != want {
		t.Errorf("add with requests:\n%s\nwant\n%s", f.out, want)
	}
	// A folder has one agent: adding it again is refused, whatever the name.
	for _, args := range [][]string{{"add", "~/code/backend", "--name", "be2"}, {"add", "~/code/backend"}} {
		if code := f.run(args...); code != 1 || f.err.String() != "agentyard: ~/code/backend is already project backend's folder, and a folder has one agent: open backend, or agentyard remove backend first to add it again\n" {
			t.Errorf("%v: exit %d %q", args, code, f.err)
		}
	}
	if code := f.run("add", "~/nope"); code != 1 || f.err.String() != "agentyard: no folder at ~/nope\n" {
		t.Errorf("missing folder: exit %d %q", code, f.err)
	}
	if code := f.run("add"); code != 2 {
		t.Errorf("add with no path: exit %d", code)
	}
	if code := f.run("remove", "backend"); code != 0 || !strings.HasPrefix(f.out.String(), "removed backend (also from projects.frontend.reads, orchestrator.lead.coordinates, peers.backend, peers.frontend, peers.trainer@devbox)") {
		t.Errorf("remove: exit %d %q %q", code, f.out, f.err)
	}
	if code := f.run("remove", "backend"); code != 1 || !strings.Contains(f.err.String(), `no agent "backend" (agents: api, frontend, infra, lead, trainer@devbox; see agentyard list)`) {
		t.Errorf("remove twice: exit %d %q", code, f.err)
	}
}

func mustMesh(t *testing.T, f *fixture) *config.Mesh {
	t.Helper()
	m, err := config.LoadMesh(filepath.Join(f.home, ".agentyard", "mesh.yaml"), f.home)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// add --isolation none has no sandbox to describe: no template to build,
// and the permissions the agent really has on the host.
func TestAddUnisolated(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "bare"), 0o755)
	if code := f.run("add", "~/code/bare", "--isolation", "none"); code != 0 {
		t.Fatal(f.err)
	}
	out := f.out.String()
	s, err := spec.Resolve(mustMesh(t, f), "bare")
	if err != nil {
		t.Fatal(err)
	}
	if want := "permissions " + spec.HostPermissions(s) + ","; !strings.Contains(out, want) || strings.Contains(out, "permissions skip") {
		t.Errorf("add output lacks %q:\n%s", want, out)
	}
	if !strings.Contains(out, "  sandbox   none (isolation: none): the agent runs as you") || strings.Contains(out, "template") {
		t.Errorf("add output:\n%s", out)
	}
}

// add with no repo spec says so, and names the next command.
func TestAddNoSpec(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "tools"), 0o755)
	if code := f.run("add", "~/code/tools"); code != 0 {
		t.Fatal(f.err)
	}
	out := f.out.String()
	for _, want := range []string{"added tools (~/code/tools)\n", "  spec      none (no .agentyard.yaml in the folder): your mesh defaults apply\n", "  agent     claude, ", "isn't built yet: the first start builds it (a few minutes)", "next: agentyard open tools\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("add output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Errorf("colour in a pipe:\n%q", out)
	}
	f.env.IsTTY = true
	f.run("remove", "tools")
	f.run("add", "~/code/tools")
	if !strings.Contains(f.out.String(), "\x1b[32madded\x1b[0m \x1b[1mtools\x1b[0m") {
		t.Errorf("no colour on a terminal:\n%q", f.out)
	}
	f.env.Getenv = func(k string) string { return map[string]string{"NO_COLOR": "1"}[k] }
	f.run("remove", "tools")
	f.run("add", "~/code/tools")
	if strings.Contains(f.out.String(), "\x1b[") {
		t.Errorf("colour with NO_COLOR:\n%q", f.out)
	}
}

func TestAddCreatesMeshInAgentyardHome(t *testing.T) {
	f := newFixture(t)
	smHome := filepath.Join(f.home, "custom-sm")
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": smHome}[k] }
	if code := f.run("add", filepath.Join(f.home, "code/infra")); code != 0 {
		t.Fatal(f.err)
	}
	b, err := os.ReadFile(filepath.Join(smHome, "mesh.yaml"))
	if err != nil || string(b) != "version: 1\nprojects:\n  infra: { path: ~/code/infra }\n" {
		t.Errorf("new mesh.yaml = %q, %v", b, err)
	}
}

func TestTopLevel(t *testing.T) {
	f := newFixture(t)
	if code := f.run(); code != 0 || !strings.Contains(f.out.String(), "Start here\n") || strings.Contains(f.out.String(), "guest") ||
		strings.Contains(f.out.String(), "PLAN.md") || strings.Contains(f.out.String(), "Getting started") {
		t.Errorf("no args: %d\n%s", code, f.out)
	}
	if code := f.run("help", "guest"); code != 0 || !strings.Contains(f.out.String(), "agentyard guest hook [--harness agy] <Event>") {
		t.Errorf("help guest: %d %q", code, f.out)
	}
	f.env.Getenv = func(k string) string { return map[string]string{"AGENTYARD_HOME": filepath.Join(f.home, "fresh")}[k] }
	if code := f.run(); code != 0 || !strings.HasPrefix(f.out.String(), "Getting started:\n  agentyard add <path>") {
		t.Errorf("no args, no mesh: %d\n%s", code, f.out)
	}
	if code := f.run("frobnicate"); code != 2 || !strings.Contains(f.err.String(), `unknown command "frobnicate"`) {
		t.Errorf("unknown: %d %q", code, f.err)
	}
	if code := f.run("link"); code != 2 || !strings.Contains(f.err.String(), "usage: agentyard link --stdio") {
		t.Errorf("link without --stdio: %d %q", code, f.err)
	}
	if code := f.run("help"); code != 0 || !strings.Contains(f.out.String(), "agentyard list") {
		t.Errorf("help: %d", code)
	}
	if code := f.run("list", "-h"); code != 0 || !strings.Contains(f.err.String(), "Usage: agentyard list") {
		t.Errorf("list -h: %d %q", code, f.err)
	}
}

// controlDaemon is a daemon behind a real control socket.
type controlDaemon struct {
	fakeDaemon
	handed []string
}

func (d *controlDaemon) Subscribe(func(string, registry.Live)) func() { return func() {} }
func (d *controlDaemon) Tasks() []wire.Task {
	return []wire.Task{{TaskID: "t-1", From: "frontend", To: "backend", Status: wire.TaskWorking, PeerState: "working · Editing main.go", Trace: "tr-1", Message: "Add pagination"}}
}
func (d *controlDaemon) Accept(t string) error { d.handed = append(d.handed, "accept "+t); return nil }
func (d *controlDaemon) Approve(t string) error {
	return fmt.Errorf("task %s isn't awaiting approval", t)
}
func (d *controlDaemon) Deny(t string) error { d.handed = append(d.handed, "deny "+t); return nil }

func TestStatusAndHandOver(t *testing.T) {
	f := newFixture(t)
	if code := f.run("status"); code != 0 || !strings.HasPrefix(f.out.String(), "daemon: not running (it starts on demand") || !strings.Contains(f.out.String(), "backend         project       unknown") || !strings.Contains(f.out.String(), "lead            orchestrator  unknown") {
		t.Fatalf("status with no daemon: %d %q %q", code, f.out, f.err)
	}
	dir := testkit.ShortDir(t)
	ln, err := net.Listen("unix", control.SocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	task := "t-1"
	d := &controlDaemon{fakeDaemon: fakeDaemon{
		"backend":  {State: state.Working, Inbox: &registry.Inbox{Queued: 1}, Task: &task},
		"frontend": {State: state.Unknown, StateReason: state.ReasonSignalsDisagree, Inbox: &registry.Inbox{AwaitingAccept: 1}},
	}}
	ctx := t.Context()
	go control.Serve(ctx, ln, d)
	f.env.Dial = func(ctx context.Context, _ string) (registry.Source, error) { return control.Dial(ctx, dir) }

	if code := f.run("status"); code != 0 {
		t.Fatalf("status: %d %s", code, f.err)
	}
	for _, want := range []string{"daemon: running", "backend   working", "1 queued", "frontend  unknown (signals_disagree)  1 awaiting accept",
		"t-1   frontend → backend  working · working · Editing main.go  tr-1   Add pagination"} {
		if !strings.Contains(f.out.String(), want) {
			t.Errorf("status lacks %q:\n%s", want, f.out)
		}
	}
	f.run("status", "--json")
	var st control.Status
	if err := json.Unmarshal(f.out.Bytes(), &st); err != nil || len(st.Tasks) != 1 || st.Live["backend"].State != state.Working {
		t.Errorf("status --json = %s (%v)", f.out, err)
	}
	if code := f.run("accept", "t-1"); code != 0 || f.out.String() != "accept: t-1\n" {
		t.Errorf("accept: %d %q %q", code, f.out, f.err)
	}
	if code := f.run("approve", "t-2"); code != 1 || !strings.Contains(f.err.String(), "isn't awaiting approval") {
		t.Errorf("approve: %d %q", code, f.err)
	}
	if code := f.run("deny"); code != 2 {
		t.Errorf("deny with no task: %d", code)
	}
	f.run("deny", "t-3")
	if strings.Join(d.handed, ",") != "accept t-1,deny t-3" {
		t.Errorf("handed = %v", d.handed)
	}
}

func TestAddHarnessAndModel(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "notes"), 0o755)
	if code := f.run("add", "~/code/notes", "--harness", "agy", "--model", "gemini-3.6-flash-low"); code != 0 {
		t.Fatal(f.err)
	}
	if !strings.Contains(f.out.String(), "  agent     agy, ") {
		t.Errorf("add output doesn't name agy:\n%s", f.out)
	}
	data, _ := os.ReadFile(filepath.Join(f.home, ".agentyard", "mesh.yaml"))
	for _, want := range []string{"    harness: agy\n", "    model: gemini-3.6-flash-low\n"} {
		if !strings.Contains(string(data), want) {
			t.Errorf("mesh.yaml lacks %q:\n%s", want, data)
		}
	}
	os.MkdirAll(filepath.Join(f.home, "code", "other"), 0o755)
	if code := f.run("add", "~/code/other", "--harness", "nope"); code == 0 {
		t.Errorf("an unknown harness was accepted")
	}
	if !strings.Contains(f.err.String(), `"nope" is not a harness agentyard has an adapter for (`+strings.Join(harness.Names(), ", ")+")") {
		t.Errorf("unhelpful error: %s", f.err)
	}
}

// seedCached makes s's template and tool layers look built, so nothing
// the test runs reaches smolvm to build them.
func (f *fixture) seedCached(t *testing.T, s *spec.Spec) {
	t.Helper()
	dir := filepath.Join(f.home, ".agentyard")
	tpl := s.TemplatePath(dir)
	os.MkdirAll(filepath.Dir(tpl), 0o755)
	os.WriteFile(tpl, []byte("pack"), 0o644)
	os.WriteFile(template.ClosedMark(tpl), []byte("no-net\n"), 0o644)
	tools, err := s.ToolLayers()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range tools {
		if err := os.MkdirAll(filepath.Join(dir, layer.Dir, l.Key()), 0o755); err != nil {
			t.Fatal(err)
		}
	}
}

// Layer keys name the guest's architecture: pin it, so expected output is
// the same on every host.
func init() { layer.GuestArch = func() string { return "arm64" } }

// A project whose own .mcp.json starts a server with npx gets the node
// layer, and spec says why.
func TestSpecNodeForNpx(t *testing.T) {
	f := newFixture(t)
	if code := f.run("spec", "frontend"); code != 0 {
		t.Fatal(f.err)
	}
	before := f.out.String()
	os.WriteFile(filepath.Join(f.home, "code/frontend/.mcp.json"), []byte(`{"mcpServers": {"playwright": {"command": "npx", "args": ["@playwright/mcp@latest"]}}}`), 0o600)
	f.out.Reset()
	if code := f.run("spec", "frontend"); code != 0 {
		t.Fatal(f.err)
	}
	want := "  node               the node@" + detect.NodeLatest[detect.NodeDefault] + " layer joins the agent: the MCP server playwright (.mcp.json) starts with npx  [repo]\n"
	if !strings.Contains(f.out.String(), want) || strings.Contains(before, "  node ") {
		t.Errorf("spec frontend lacks %q:\n%s", want, f.out.String())
	}
}

// A new project gets the newest Go the daemon found; one already in mesh.yaml
// keeps its own.
func TestAddNewestToolchain(t *testing.T) {
	f := newFixture(t)
	home := filepath.Join(f.home, ".agentyard")
	os.WriteFile(filepath.Join(home, "mesh.yaml"), []byte("projects: {}\n"), 0o644) // the default image
	mesh := func() string {
		b, err := os.ReadFile(filepath.Join(home, "mesh.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	add := func(name string) {
		t.Helper()
		dir := filepath.Join(f.home, "code", name)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644)
		if code := f.run("add", dir); code != 0 {
			t.Fatal(f.err)
		}
	}
	add("first")
	if !strings.Contains(mesh(), "go@"+detect.GoDefault) {
		t.Fatalf("without a look-up:\n%s", mesh())
	}
	if err := os.WriteFile(filepath.Join(home, detect.ReleasesFile), []byte(`{"go":{"1.99":"1.99.3"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	add("second")
	if s := mesh(); !strings.Contains(s, "go@1.99.3") || !strings.Contains(s, "go@"+detect.GoDefault) {
		t.Fatalf("after one:\n%s", s)
	}
}

// An unisolated agent's spawn plan has no template or instance to build:
// it says so instead of printing a VM's steps with empty names and labels.
func TestSpecUnisolatedPlan(t *testing.T) {
	f := newFixture(t)
	os.MkdirAll(filepath.Join(f.home, "code", "solo"), 0o755)
	mesh := filepath.Join(f.home, ".agentyard", "mesh.yaml")
	b, _ := os.ReadFile(mesh)
	b = []byte(strings.Replace(string(b), "projects:\n", "projects:\n  solo: { path: ~/code/solo, isolation: none }\n", 1))
	os.WriteFile(mesh, b, 0o644)
	if code := f.run("spec", "solo"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.err)
	}
	out := f.out.String()
	if !strings.Contains(out, "1. template: none (no sandbox") || !strings.Contains(out, "2. instance: none\n3. render on the host") {
		t.Errorf("no sandbox steps:\n%s", out)
	}
	if strings.Contains(out, "instance host") || strings.Contains(out, "labels agentyard.agent=,") || strings.Contains(out, "\n     $ \n") {
		t.Errorf("a VM's steps with empty names:\n%s", out)
	}
}
