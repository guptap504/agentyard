package config

import (
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/testkit"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const updateMesh = `version: 1
hosts:
  devbox: ssh://me@devbox

defaults:
  harness: claude
  idle_timeout: off            # opt-in
  inbound: auto                # auto | ask | queue

# my projects
projects:
  # the API
  backend:  { path: ~/code/backend, lifecycle: resident }   # always on
  infra:
    path: ~/code/infra   # terraform
    # gate every task
    approval_required: true
    egress: [registry.terraform.io]  # providers
  docs: { path: ~/code/docs }
  trainer:  { path: ~/code/ml, host: devbox, inbound: auto }
  web:
    path: ~/code/web
    harness: agy

# coordination
orchestrator:
  lead: { coordinates: [backend, infra] }

peers:                         # who may message whom
  backend: [infra]
`

func ptr[T any](v T) *T { return &v }

func writeMesh(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUpdateProject(t *testing.T) {
	const (
		backend = "  backend:  { path: ~/code/backend, lifecycle: resident }   # always on\n"
		docs    = "  docs: { path: ~/code/docs }\n"
		infra   = "  infra:\n    path: ~/code/infra   # terraform\n    # gate every task\n    approval_required: true\n    egress: [registry.terraform.io]  # providers\n"
		web     = "  web:\n    path: ~/code/web\n    harness: agy\n"
	)
	long := "Go/Postgres API service; owns the OpenAPI schema and the migrations."
	for _, tc := range []struct {
		name, project string
		u             ProjectUpdate
		old, new      string // the entry's lines before and after; the rest stays as it was
	}{
		// one-line entries stay one line while they fit
		{"set model", "backend", ProjectUpdate{Model: ptr("sonnet")}, backend,
			"  backend: { path: ~/code/backend, lifecycle: resident, model: sonnet } # always on\n"},
		{"change lifecycle", "backend", ProjectUpdate{Lifecycle: ptr("on-demand")}, backend,
			"  backend: { path: ~/code/backend, lifecycle: on-demand } # always on\n"},
		{"remove lifecycle", "backend", ProjectUpdate{Lifecycle: ptr("")}, backend,
			"  backend: { path: ~/code/backend } # always on\n"},
		{"harness", "docs", ProjectUpdate{Harness: ptr("agy")}, docs,
			"  docs: { path: ~/code/docs, harness: agy }\n"},
		{"inbound", "docs", ProjectUpdate{Inbound: ptr("ask")}, docs,
			"  docs: { path: ~/code/docs, inbound: ask }\n"},
		{"idle timeout", "docs", ProjectUpdate{IdleTimeout: ptr("30m")}, docs,
			"  docs: { path: ~/code/docs, idle_timeout: 30m }\n"},
		{"its subagents", "docs", ProjectUpdate{SubagentIdleTimeout: ptr("15m"), MaxRunningSubagents: ptr(5)}, docs,
			"  docs:\n    path: ~/code/docs\n    subagent_idle_timeout: 15m\n    max_running_subagents: 5\n"},
		{"check", "docs", ProjectUpdate{Check: ptr("npm test && echo ok")}, docs,
			"  docs: { path: ~/code/docs, check: npm test && echo ok }\n"},
		{"idle timeout off", "docs", ProjectUpdate{IdleTimeout: ptr("off")}, docs,
			"  docs: { path: ~/code/docs, idle_timeout: off }\n"},
		{"approval false", "docs", ProjectUpdate{ApprovalRequired: ptr(false)}, docs,
			"  docs: { path: ~/code/docs, approval_required: false }\n"},
		{"resources", "docs", ProjectUpdate{CPUs: ptr(4), Memory: ptr(4096)}, docs,
			"  docs: { path: ~/code/docs, cpus: 4, memory: 4096 }\n"},
		{"short egress", "docs", ProjectUpdate{Egress: &[]string{"github.com", "pypi.org"}}, docs,
			"  docs: { path: ~/code/docs, egress: [github.com, pypi.org] }\n"},
		{"description that needs quotes", "docs", ProjectUpdate{Description: ptr("docs: the site")}, docs,
			"  docs: { path: ~/code/docs, description: 'docs: the site' }\n"},

		// flow → block: too long, or init (one command per line)
		{"long description", "docs", ProjectUpdate{Description: ptr(long)}, docs,
			"  docs:\n    path: ~/code/docs\n    description: " + long + "\n"},
		{"init", "docs", ProjectUpdate{Init: &[]string{"apt-get install -y hugo"}}, docs,
			"  docs:\n    path: ~/code/docs\n    init:\n      - apt-get install -y hugo\n"},
		{"many keys", "backend", ProjectUpdate{Model: ptr("sonnet"), Inbound: ptr("queue"), CPUs: ptr(8)}, backend,
			"  backend: # always on\n    path: ~/code/backend\n    lifecycle: resident\n    model: sonnet\n    inbound: queue\n    cpus: 8\n"},

		// block entries keep their comments
		{"change approval", "infra", ProjectUpdate{ApprovalRequired: ptr(false)}, infra,
			"  infra:\n    path: ~/code/infra # terraform\n    # gate every task\n    approval_required: false\n    egress: [registry.terraform.io] # providers\n"},
		{"clear approval", "infra", ProjectUpdate{ClearApprovalRequired: true}, infra,
			"  infra:\n    path: ~/code/infra # terraform\n    egress: [registry.terraform.io] # providers\n"},
		{"change egress", "infra", ProjectUpdate{Egress: &[]string{"registry.terraform.io", "github.com"}}, infra,
			"  infra:\n    path: ~/code/infra # terraform\n    # gate every task\n    approval_required: true\n    egress: [registry.terraform.io, github.com] # providers\n"},
		{"add to block", "infra", ProjectUpdate{Memory: ptr(2048)}, infra,
			"  infra:\n    path: ~/code/infra # terraform\n    # gate every task\n    approval_required: true\n    egress: [registry.terraform.io] # providers\n    memory: 2048\n"},
		// only path left: one line again, unless a comment would be lost
		{"block back to one line", "web", ProjectUpdate{Harness: ptr("")}, web,
			"  web: { path: ~/code/web }\n"},
		{"block with comments stays block", "infra", ProjectUpdate{ClearApprovalRequired: true, Egress: &[]string{}}, infra,
			"  infra:\n    path: ~/code/infra # terraform\n"},
		{"change last entry", "web", ProjectUpdate{Harness: ptr("claude"), Model: ptr("opus")}, web,
			"  web:\n    path: ~/code/web\n    harness: claude\n    model: opus\n"},
		{"address form", "docs@local", ProjectUpdate{Harness: ptr("agy")}, docs,
			"  docs: { path: ~/code/docs, harness: agy }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeMesh(t, updateMesh)
			if err := UpdateProject(path, home, tc.project, tc.u); err != nil {
				t.Fatal(err)
			}
			want := strings.Replace(updateMesh, tc.old, tc.new, 1)
			if got := string(mustRead(t, path)); got != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
			if _, err := LoadMesh(path, home); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestUpdateProjectRoundTrip(t *testing.T) {
	path := writeMesh(t, updateMesh)
	u := ProjectUpdate{
		Harness: ptr("agy"), Model: ptr("gemini-3"), Description: ptr("the docs site"),
		Lifecycle: ptr("ephemeral"), Inbound: ptr("queue"), IdleTimeout: ptr("1h30m"),
		ApprovalRequired: ptr(true), CPUs: ptr(2), Memory: ptr(1024),
		Egress: &[]string{"github.com"}, Init: &[]string{"apt-get install -y hugo", "npm i -g pnpm"},
	}
	if err := UpdateProject(path, home, "docs", u); err != nil {
		t.Fatal(err)
	}
	got, err := ProjectEntry(path, home, "docs")
	if err != nil {
		t.Fatal(err)
	}
	want := ProjectFields{
		Path: "~/code/docs", Harness: "agy", Model: "gemini-3", Description: "the docs site",
		Lifecycle: "ephemeral", Inbound: "queue", IdleTimeout: "1h30m",
		ApprovalRequired: ptr(true), CPUs: 2, Memory: 1024,
		Egress: []string{"github.com"}, Init: []string{"apt-get install -y hugo", "npm i -g pnpm"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ProjectEntry =\n%+v\nwant\n%+v", got, want)
	}
	m, err := LoadMesh(path, home)
	if err != nil {
		t.Fatal(err)
	}
	if o := m.Project("docs").Overrides; o.IdleTimeout.V.Minutes() != 90 || o.Lifecycle.V != "ephemeral" || !o.ApprovalRequired.V {
		t.Errorf("parsed overrides = %+v", o)
	}

	// Clearing everything gives back the one-line entry, and the file.
	none := ProjectUpdate{
		Harness: ptr(""), Model: ptr(""), Description: ptr(""), Lifecycle: ptr(""), Inbound: ptr(""), IdleTimeout: ptr(""),
		ClearApprovalRequired: true, CPUs: ptr(0), Memory: ptr(0), Egress: &[]string{}, Init: &[]string{},
	}
	if err := UpdateProject(path, home, "docs", none); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, path)); got != updateMesh {
		t.Errorf("after clearing:\n%s", got)
	}
	got, err = ProjectEntry(path, home, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, ProjectFields{Path: "~/code/docs"}) {
		t.Errorf("cleared ProjectEntry = %+v", got)
	}
}

func TestProjectEntry(t *testing.T) {
	path := writeMesh(t, updateMesh)
	got, err := ProjectEntry(path, home, "infra")
	if err != nil {
		t.Fatal(err)
	}
	want := ProjectFields{Path: "~/code/infra", ApprovalRequired: ptr(true), Egress: []string{"registry.terraform.io"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("infra = %+v", got)
	}
	got, err = ProjectEntry(path, home, "trainer")
	if err != nil || got.Host != "devbox" || got.Path != "~/code/ml" || got.Inbound != "auto" {
		t.Errorf("trainer = %+v, %v", got, err)
	}
	got, err = ProjectEntry(path, home, "backend")
	if err != nil || got.Lifecycle != "resident" || got.IdleTimeout != "" || got.Egress != nil {
		t.Errorf("backend = %+v, %v", got, err)
	}

	other := writeMesh(t, "projects:\n  a: { path: /a, reads: [b], egress: [], windows: { sh: {} } }\n  b: { path: /b }\n")
	got, err = ProjectEntry(other, home, "a")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Other, []string{"windows"}) || !reflect.DeepEqual(got.Reads, []string{"b"}) || got.Egress == nil || len(got.Egress) != 0 {
		t.Errorf("a = %+v", got)
	}
	for name, want := range map[string]string{
		"nope": `no agent "nope"`,
	} {
		if _, err := ProjectEntry(path, home, name); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ProjectEntry(%s) = %v, want %q", name, err, want)
		}
	}
	if got, err = ProjectEntry(path, home, "lead"); err != nil || !reflect.DeepEqual(got.Coordinates, []string{"backend", "infra"}) || got.Other != nil {
		t.Errorf("lead = %+v, %v", got, err)
	}
}

// An orchestrator's entry is edited like a project's: only its own lines
// change, and it always has a project and a sandbox.
func TestUpdateOrchestrator(t *testing.T) {
	path := writeMesh(t, updateMesh)
	if err := UpdateProject(path, home, "lead", ProjectUpdate{Model: ptr("opus"), Coordinates: &[]string{"docs", "trainer@devbox"}}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(updateMesh, "{ coordinates: [backend, infra] }", "{ coordinates: [docs, trainer@devbox], model: opus }", 1)
	if got := string(mustRead(t, path)); got != want {
		t.Errorf("got\n%s", got)
	}
}

func TestUpdateProjectRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, project string
		u             ProjectUpdate
		want          string
	}{
		{"unknown", "nope", ProjectUpdate{Model: ptr("x")}, `no agent "nope" (agents: backend, docs, infra, lead, trainer@devbox, web; see agentyard list)`},
		{"typo", "infr", ProjectUpdate{Model: ptr("x")}, "did you mean infra?"},
		{"remote", "trainer", ProjectUpdate{Model: ptr("x")}, "trainer@devbox runs on host devbox: change its settings in the mesh.yaml on devbox"},
		{"remote address", "trainer@devbox", ProjectUpdate{Model: ptr("x")}, "runs on host devbox"},
		{"wrong host", "docs@devbox", ProjectUpdate{Model: ptr("x")}, `no agent "docs@devbox"`},
		{"orchestrator of itself", "lead", ProjectUpdate{Coordinates: &[]string{"lead"}}, "lead"},
		{"orchestrator without a sandbox", "lead", ProjectUpdate{Isolation: ptr("none")}, "it always has a sandbox"},
		{"orchestrator that reads", "lead", ProjectUpdate{Reads: &[]string{"docs"}}, "it has no project folder"},
		{"project that coordinates", "docs", ProjectUpdate{Coordinates: &[]string{"web"}}, "only an orchestrator coordinates"},
		{"approval both ways", "docs", ProjectUpdate{ApprovalRequired: ptr(true), ClearApprovalRequired: true}, "set it or clear it, not both"},

		// values the parser refuses
		{"lifecycle", "docs", ProjectUpdate{Lifecycle: ptr("sometimes")}, `projects.docs.lifecycle: "sometimes" is not one of resident, on-demand, ephemeral`},
		{"inbound", "docs", ProjectUpdate{Inbound: ptr("never")}, `projects.docs.inbound: "never" is not one of auto, ask, queue`},
		{"harness", "docs", ProjectUpdate{Harness: ptr("gpt")}, `projects.docs.harness: "gpt" is not a harness agentyard has an adapter for (` + strings.Join(harness.Names(), ", ") + ")"},
		{"duration without unit", "docs", ProjectUpdate{IdleTimeout: ptr("30")}, `projects.docs.idle_timeout: "30" is not off or a positive duration like 30m`},
		{"subagents' duration", "docs", ProjectUpdate{SubagentIdleTimeout: ptr("soon")}, `projects.docs.subagent_idle_timeout: "soon" is not off or a positive duration like 30m`},
		{"no subagents at once", "docs", ProjectUpdate{MaxRunningSubagents: ptr(-1)}, `max_running_subagents`},
		{"zero duration", "docs", ProjectUpdate{IdleTimeout: ptr("0s")}, `"0s" is not off or a positive duration`},
		{"cpus", "docs", ProjectUpdate{CPUs: ptr(-1)}, "projects.docs.cpus: must be at least 1, got -1"},
		{"memory", "docs", ProjectUpdate{Memory: ptr(100)}, "projects.docs.memory: must be at least 256, got 100"},
		{"egress url", "infra", ProjectUpdate{Egress: &[]string{"https://github.com"}}, `projects.infra.egress[0]: "https://github.com" is not a host name`},
		{"invalid in a block entry", "web", ProjectUpdate{Harness: ptr("vim")}, `projects.web.harness: "vim" is not a harness agentyard has an adapter for`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeMesh(t, updateMesh)
			err := UpdateProject(path, home, tc.project, tc.u)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if got := string(mustRead(t, path)); got != updateMesh {
				t.Errorf("a refused edit changed the file:\n%s", got)
			}
			entries, _ := os.ReadDir(filepath.Dir(path))
			if len(entries) != 2 { // the file and its lock
				t.Errorf("temp file left behind: %v", entries)
			}
		})
	}
}

func TestUpdateProjectNoChange(t *testing.T) {
	path := writeMesh(t, updateMesh)
	for _, u := range []ProjectUpdate{
		{},
		{Lifecycle: ptr("resident")},
		{Model: ptr("")}, // not set: nothing to remove
		{ClearApprovalRequired: true},
	} {
		if err := UpdateProject(path, home, "backend", u); err != nil {
			t.Fatal(err)
		}
	}
	if err := UpdateProject(path, home, "infra", ProjectUpdate{ApprovalRequired: ptr(true), Egress: &[]string{"registry.terraform.io"}}); err != nil {
		t.Fatal(err)
	}
	if got := string(mustRead(t, path)); got != updateMesh {
		t.Errorf("a no-op update rewrote the file:\n%s", got)
	}
}

func TestUpdateProjectOtherShapes(t *testing.T) {
	// projects: as a flow mapping: the whole file is re-encoded.
	path := writeMesh(t, "projects: { a: { path: /a }, b: { path: /b } } # two\n")
	if err := UpdateProject(path, home, "a", ProjectUpdate{Model: ptr("opus")}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(mustRead(t, path)), "projects: {a: {path: /a, model: opus}, b: {path: /b}} # two\n"; got != want {
		t.Errorf("flow projects:\n%s\nwant\n%s", got, want)
	}

	// No trailing newline, last entry, a multi-line flow entry.
	path = writeMesh(t, "projects:\n  a: { path: /a,\n       model: x }")
	if err := UpdateProject(path, home, "a", ProjectUpdate{Model: ptr("y")}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(mustRead(t, path)), "projects:\n  a: { path: /a, model: y }\n"; got != want {
		t.Errorf("multi-line flow entry:\n%q\nwant\n%q", got, want)
	}

	// An anchored value isn't changed in place under its other uses.
	path = writeMesh(t, "projects:\n  a: { path: /a, egress: &eg [github.com] }\n  b: { path: /b, egress: *eg }\n")
	err := UpdateProject(path, home, "a", ProjectUpdate{Egress: &[]string{"pypi.org"}})
	if err == nil || !strings.Contains(err.Error(), "was not changed") {
		t.Errorf("anchored egress: %v", err)
	}
	if err := UpdateProject(path, home, "b", ProjectUpdate{Egress: &[]string{"pypi.org"}}); err != nil {
		t.Fatal(err)
	}
	if got, want := string(mustRead(t, path)), "projects:\n  a: { path: /a, egress: &eg [github.com] }\n  b: { path: /b, egress: [pypi.org] }\n"; got != want {
		t.Errorf("aliased egress:\n%s\nwant\n%s", got, want)
	}

	// The PLAN example keeps every other line byte for byte.
	plan := string(mustRead(t, "testdata/mesh.yaml"))
	path = writeMesh(t, plan)
	if err := UpdateProject(path, home, "frontend", ProjectUpdate{Model: ptr("haiku")}); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(plan, "  frontend: { path: ~/code/frontend, reads: [backend] }\n", "  frontend: { path: ~/code/frontend, reads: [backend], model: haiku }\n", 1)
	if got := string(mustRead(t, path)); got != want {
		t.Errorf("PLAN example:\n%s", got)
	}

	// A missing file and an invalid one.
	if err := UpdateProject(filepath.Join(t.TempDir(), "mesh.yaml"), home, "a", ProjectUpdate{}); err == nil || !strings.Contains(err.Error(), "the mesh is empty") {
		t.Errorf("missing file: %v", err)
	}
	bad := writeMesh(t, "projects:\n  a: { path: rel }\n")
	if err := UpdateProject(bad, home, "a", ProjectUpdate{Model: ptr("x")}); err == nil || !strings.Contains(err.Error(), "before editing it") {
		t.Errorf("invalid file: %v", err)
	}
}

// The access, tool and MCP keys: written so the parser reads them back,
// in a style a person would write, and removed when cleared.
func TestUpdateProjectAccessKeys(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "mesh.yaml")
	if err := os.WriteFile(path, []byte(updateMesh), 0o600); err != nil {
		t.Fatal(err)
	}
	reads, ports, instr := []string{"backend"}, []string{"8080", "5433:5432"}, "Run make test before you reply."
	mcp := map[string]MCPServer{
		"docs":   {URL: "https://mcp.example.com/sse"},
		"github": {Command: []string{"npx", "-y", "@modelcontextprotocol/server-github"}, Env: map[string]string{"GITHUB_TOKEN": "${GITHUB_TOKEN}"}},
	}
	u := ProjectUpdate{Reads: &reads, Ports: &ports, Instructions: &instr,
		Permissions: &Permissions{Mode: PermAllow, Allow: []string{"Bash(go test:*)", "Read"}}, MCP: &mcp}
	if err := UpdateProject(path, home, "infra", u); err != nil {
		t.Fatal(err)
	}
	f, err := ProjectEntry(path, home, "infra")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Reads, reads) || !reflect.DeepEqual(f.Ports, ports) || f.Instructions != instr {
		t.Errorf("reads %v ports %v instructions %q", f.Reads, f.Ports, f.Instructions)
	}
	if f.Permissions == nil || f.Permissions.Mode != PermAllow || !reflect.DeepEqual(f.Permissions.Allow, []string{"Bash(go test:*)", "Read"}) {
		t.Errorf("permissions %+v", f.Permissions)
	}
	if !reflect.DeepEqual(f.MCP, mcp) {
		t.Errorf("mcp %+v", f.MCP)
	}
	if len(f.Other) != 0 {
		t.Errorf("other keys %v", f.Other)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), "# terraform") || !strings.Contains(string(data), "reads: [backend]") || !strings.Contains(string(data), `ports: [8080, "5433:5432"]`) {
		t.Errorf("comments or style lost:\n%s", data)
	}

	// The same again changes nothing; skip is a scalar; clearing removes.
	before, _ := os.ReadFile(path)
	if err := UpdateProject(path, home, "infra", u); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("an unchanged update rewrote the file:\n%s", after)
	}
	none, empty := []string{}, ""
	nomcp := map[string]MCPServer{}
	if err := UpdateProject(path, home, "infra", ProjectUpdate{Reads: &none, Ports: &none, Instructions: &empty, Permissions: &Permissions{Mode: PermSkip}, MCP: &nomcp}); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	for _, gone := range []string{"reads:", "ports:", "instructions:", "mcp:", "allow:"} {
		if strings.Contains(string(data), gone) {
			t.Errorf("%s still there:\n%s", gone, data)
		}
	}
	if !strings.Contains(string(data), "permissions: skip") {
		t.Errorf("no permissions: skip:\n%s", data)
	}
	// A bad value is refused with the parser's word, and the file kept.
	bad := []string{"nosuch"}
	before, _ = os.ReadFile(path)
	if err := UpdateProject(path, home, "infra", ProjectUpdate{Reads: &bad}); err == nil || !strings.Contains(err.Error(), "nosuch") {
		t.Errorf("reads of an unknown project: %v", err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Error("a refused update changed the file")
	}
}

func TestUpdateProjectIsolationAndAuth(t *testing.T) {
	path := writeMesh(t, updateMesh)
	u := ProjectUpdate{Isolation: ptr(IsolationNone), Auth: map[string]HarnessAuth{"claude": {Mode: AuthForward}}}
	if err := UpdateProject(path, testkit.Abs("/home/me"), "docs", u); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "docs: { path: ~/code/docs, isolation: none, auth: {claude: {mode: forward}} }") {
		t.Errorf("written:\n%s", b)
	}
	f, err := ProjectEntry(path, testkit.Abs("/home/me"), "docs")
	if err != nil {
		t.Fatal(err)
	}
	if f.Isolation != IsolationNone || f.Auth["claude"].Mode != AuthForward {
		t.Errorf("read back %q %+v", f.Isolation, f.Auth)
	}
	// Clearing both removes the keys.
	if err := UpdateProject(path, testkit.Abs("/home/me"), "docs", ProjectUpdate{Isolation: ptr(""), Auth: map[string]HarnessAuth{"claude": {}}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "  docs: { path: ~/code/docs }\n") {
		t.Errorf("after clearing:\n%s", b)
	}
	// A repo spec can't choose its own isolation.
	if _, err := ParseRepoSpec("x/.agentyard.yaml", []byte("isolation: none\n")); err == nil {
		t.Error("a repo spec set isolation")
	}
}

// The app sets a harness's mode or key, never its endpoint: an endpoint
// the file names stays.
func TestUpdateProjectAuthKeepsEndpoint(t *testing.T) {
	path := writeMesh(t, strings.Replace(updateMesh, "docs: { path: ~/code/docs }",
		"docs: { path: ~/code/docs, harness: copilot, auth: { copilot: { mode: reuse, endpoint: https://api.business.githubcopilot.com } } }", 1))
	u := ProjectUpdate{Auth: map[string]HarnessAuth{"copilot": {Mode: "login"}}}
	if err := UpdateProject(path, testkit.Abs("/home/me"), "docs", u); err != nil {
		t.Fatal(err)
	}
	f, err := ProjectEntry(path, testkit.Abs("/home/me"), "docs")
	if err != nil {
		t.Fatal(err)
	}
	if ha := f.Auth["copilot"]; ha.Mode != "login" || ha.Endpoint != "https://api.business.githubcopilot.com" {
		b, _ := os.ReadFile(path)
		t.Errorf("read back %+v:\n%s", ha, b)
	}
}

func TestSetHost(t *testing.T) {
	path := writeMesh(t, updateMesh)
	if err := SetHost(path, testkit.Abs("/home/me"), Host{Name: "orb", URL: "ssh://orb", Agentyard: "~/.agentyard/bin/agentyard"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "  orb: { url: ssh://orb, agentyard: ~/.agentyard/bin/agentyard }\n") || !strings.Contains(string(b), "# my projects") {
		t.Errorf("written:\n%s", b)
	}
	m, err := ParseMesh("mesh.yaml", b, testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	if h := m.Host("orb"); h == nil || h.Agentyard != "~/.agentyard/bin/agentyard" {
		t.Errorf("host %+v", h)
	}
	if err := SetHost(path, testkit.Abs("/home/me"), Host{Name: "docs", URL: "ssh://x"}); err == nil {
		t.Error("a host took a project's name")
	}
}

func TestSetHostNewSection(t *testing.T) {
	path := writeMesh(t, "version: 1\n# mine\nprojects:\n  a: { path: ~/a }\n")
	if err := SetHost(path, testkit.Abs("/home/me"), Host{Name: "orb", URL: "ssh://orb"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if want := "version: 1\nhosts:\n  orb: { url: ssh://orb }\n\n# mine\nprojects:\n  a: { path: ~/a }\n"; string(b) != want {
		t.Errorf("got:\n%s", b)
	}
	// Again: replaced in place.
	if err := SetHost(path, testkit.Abs("/home/me"), Host{Name: "orb", URL: "ssh://me@orb"}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "  orb: { url: ssh://me@orb }\n") || strings.Count(string(b), "orb:") != 1 {
		t.Errorf("replaced:\n%s", b)
	}
}

func TestRemoveHost(t *testing.T) {
	path := writeMesh(t, `version: 1
# mine
hosts:
  orb: { url: ssh://orb }
  wtt: { url: ssh://wtt }
projects:
  a: { path: ~/a }
  trainer: { host: orb }
peers:
  a: [trainer@orb]
  trainer@orb: [a]
orchestrator:
  lead: { coordinates: [trainer@orb] }
`)
	refs, err := RemoveHost(path, testkit.Abs("/home/me"), "orb")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	m, err := ParseMesh("mesh.yaml", b, testkit.Abs("/home/me"))
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if m.Host("orb") != nil || m.Host("wtt") == nil || m.ProjectAt(Address{Name: "trainer", Host: "orb"}) != nil || len(m.Projects) != 1 || m.Project("a") == nil || len(m.Peers["a"]) != 0 || !strings.Contains(string(b), "# mine") {
		t.Errorf("after:\n%s", b)
	}
	if !slices.Equal(refs, []string{"projects.trainer", "orchestrator.lead.coordinates", "peers.a", "peers.trainer@orb"}) {
		t.Errorf("refs = %q", refs)
	}
	if m.Orchestrator("lead") == nil || len(m.PeersOf("lead")) != 0 {
		t.Errorf("an orchestrator of agents there only:\n%s", b)
	}
	if _, err := RemoveHost(path, testkit.Abs("/home/me"), "orb"); err == nil {
		t.Error("removed a host that isn't there")
	}
	if _, err := RemoveHost(path, testkit.Abs("/home/me"), "wtt"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "hosts") {
		t.Errorf("an empty hosts: stayed:\n%s", b)
	}
}

func TestAddRemoteProject(t *testing.T) {
	path := writeMesh(t, "version: 1\nhosts:\n  orb: { url: ssh://orb }\nprojects:\n  a: { path: ~/a }\n")
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "trainer", "orb"); err != nil {
		t.Fatal(err)
	}
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "trainer", "orb"); err != nil {
		t.Fatalf("again: %v", err)
	}
	b, _ := os.ReadFile(path)
	m, err := ParseMesh("mesh.yaml", b, testkit.Abs("/home/me"))
	if err != nil {
		t.Fatal(err)
	}
	if p := m.ProjectAt(Address{Name: "trainer", Host: "orb"}); p == nil || p.Key != "trainer" || strings.Count(string(b), "trainer") != 1 {
		t.Errorf("after:\n%s", b)
	}
	// A name this machine's own agent has is free on another machine.
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "a", "orb"); err != nil {
		t.Errorf("a name that's taken here: %v", err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "\n  a@orb: {}\n") || !strings.Contains(string(b), "\n  a: { path: ~/a }\n") {
		t.Errorf("after:\n%s", b)
	}
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "x", "nowhere"); err == nil {
		t.Error("an unknown host")
	}
	path = writeMesh(t, "version: 1\nhosts:\n  orb: { url: ssh://orb }\n")
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "trainer", "orb"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "projects:\n  trainer: { host: orb }") {
		t.Errorf("new section:\n%s", b)
	}
	// An empty section, as removing the last project leaves it.
	for _, empty := range []string{"projects: {}", "projects: {} # mine", "projects:"} {
		path = writeMesh(t, "version: 1\nhosts:\n  civo: { url: ssh://civo }\n\n"+empty+"\npeers: {}\n")
		if err := AddRemoteProject(path, testkit.Abs("/home/me"), "deploy", "civo"); err != nil {
			t.Fatalf("%q: %v", empty, err)
		}
		b, _ := os.ReadFile(path)
		m, err := ParseMesh("mesh.yaml", b, testkit.Abs("/home/me"))
		if err != nil || m.ProjectAt(Address{Name: "deploy", Host: "civo"}) == nil || strings.Count(string(b), "projects:") != 1 {
			t.Errorf("%q:\n%s%v", empty, b, err)
		}
		if strings.Contains(empty, "#") && !strings.Contains(string(b), "# mine") {
			t.Errorf("lost the comment:\n%s", b)
		}
	}
}

// An agent can't have a machine's name: civo@civo mixes the two up.
func TestAgentWithAMachinesName(t *testing.T) {
	path := writeMesh(t, "version: 1\nhosts:\n  civo: { url: ssh://civo }\nprojects: {}\n")
	if err := AddRemoteProject(path, testkit.Abs("/home/me"), "civo", "civo"); err == nil || !strings.Contains(err.Error(), "machine's name") {
		t.Errorf("remote: %v", err)
	}
	dir := t.TempDir()
	if err := AddProject(path, testkit.Abs("/home/me"), "civo", dir); err == nil || !strings.Contains(err.Error(), "machine's name") {
		t.Errorf("local: %v", err)
	}
	// One written by hand loads, with a warning.
	m, err := ParseMesh("mesh.yaml", []byte("version: 1\nhosts:\n  civo: { url: ssh://civo }\nprojects:\n  civo: { host: civo }\n"), testkit.Abs("/home/me"))
	if err != nil || len(m.Warnings) != 1 || !strings.Contains(m.Warnings[0], "machine's name") {
		t.Errorf("by hand: %v %v", m.Warnings, err)
	}
}

func TestAddHostToAnEmptyHosts(t *testing.T) {
	path := writeMesh(t, "version: 1\nhosts: {}\nprojects: {}\n")
	if err := SetHost(path, testkit.Abs("/home/me"), Host{Name: "wtt", URL: "ssh://wtt"}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	if m, err := ParseMesh("mesh.yaml", b, testkit.Abs("/home/me")); err != nil || m.Host("wtt") == nil {
		t.Errorf("after:\n%s%v", b, err)
	}
}

func TestUpdateProjectMounts(t *testing.T) {
	path := writeMesh(t, updateMesh)
	ms := []Mount{{Path: `~/my data`, At: "/data"}, {Path: "/srv/x", At: "/x", Writable: true}}
	if err := UpdateProject(path, home, "docs", ProjectUpdate{Mounts: &ms}); err != nil {
		t.Fatal(err)
	}
	got, err := ProjectEntry(path, home, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Mounts, ms) || slices.Contains(got.Other, "mounts") {
		t.Errorf("mounts = %+v (other %v)", got.Mounts, got.Other)
	}
	if err := UpdateProject(path, home, "docs", ProjectUpdate{Mounts: &[]Mount{}}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != updateMesh {
		t.Errorf("clearing mounts didn't give back the file:\n%s", data)
	}
}

func TestUpdateProjectSSH(t *testing.T) {
	path := writeMesh(t, updateMesh)
	s := SSH{Keys: []string{"SHA256:abcdefghijklmnopqrstu"}, Hosts: []string{"github.com", "gitlab.com"}}
	if err := UpdateProject(path, home, "docs", ProjectUpdate{SSH: &s}); err != nil {
		t.Fatal(err)
	}
	got, err := ProjectEntry(path, home, "docs")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.SSH, s) {
		t.Errorf("ssh = %+v", got.SSH)
	}
	if err := UpdateProject(path, home, "docs", ProjectUpdate{SSH: &SSH{}}); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != updateMesh {
		t.Errorf("turning SSH off didn't give back the file:\n%s", data)
	}
}
