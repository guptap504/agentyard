package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/config"
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/testkit"
)

// setup writes project folders (with optional .agentyard.yaml) under a temp
// root and parses meshYAML, in which $ROOT stands for that root.
func setup(t *testing.T, meshYAML string, specs map[string]string) (*config.Mesh, string) {
	t.Helper()
	root := t.TempDir()
	for name, spec := range specs {
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if spec != "" {
			if err := os.WriteFile(filepath.Join(dir, config.SpecFileName), []byte(spec), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	m, err := config.ParseMesh("mesh.yaml", []byte(strings.ReplaceAll(meshYAML, "$ROOT", root)), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	return m, root
}

func mustResolve(t *testing.T, m *config.Mesh, name string) *Spec {
	t.Helper()
	s, err := Resolve(m, name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPrecedence(t *testing.T) {
	mesh := `
defaults:
  model: haiku
  inbound: ask
  egress: [github.com]
  cpus: 2
projects:
  a: { path: $ROOT/a, model: sonnet }
  b: { path: $ROOT/b }
  c: { path: $ROOT/c }
`
	specs := map[string]string{
		"a": "agent: { model: opus, description: from repo }\naccess: { egress: [proxy.golang.org] }\n",
		"b": "agent: { model: opus }\n",
		"c": "",
	}
	m, _ := setup(t, mesh, specs)
	for _, tc := range []struct {
		name, key string
		get       func(*Spec) any
		want      any
		src       Source
	}{
		{"a", "model", func(s *Spec) any { return s.Model }, "sonnet", FromMesh},
		{"b", "model", func(s *Spec) any { return s.Model }, "opus", FromRepo},
		{"c", "model", func(s *Spec) any { return s.Model }, "haiku", FromDefaults},
		{"a", "description", func(s *Spec) any { return s.Description }, "from repo", FromRepo},
		{"a", "egress", func(s *Spec) any { return s.Egress }, []string{"github.com", "proxy.golang.org"}, FromRepo}, // lists union
		{"b", "egress", func(s *Spec) any { return s.Egress }, []string{"github.com"}, FromDefaults},
		{"a", "inbound", func(s *Spec) any { return s.Inbound }, "ask", FromDefaults},
		{"a", "lifecycle", func(s *Spec) any { return s.Lifecycle }, "on-demand", FromBuiltin},
		{"a", "harness", func(s *Spec) any { return s.Harness }, "claude", FromBuiltin},
		{"a", "permissions", func(s *Spec) any { return s.Permissions.Mode }, "skip", FromBuiltin},
		{"a", "session", func(s *Spec) any { return s.Session }, "resume", FromBuiltin},
		{"a", "land", func(s *Spec) any { return s.Land }, "current", FromBuiltin},
		{"a", "cpus", func(s *Spec) any { return s.Resources.CPUs }, 2, FromDefaults},
		{"a", "harness_version", func(s *Spec) any { return s.Toolchain.HarnessVersion }, "2.1.358", FromBuiltin},
		{"a", "idle_timeout", func(s *Spec) any { return s.IdleTimeout.String() }, "off", FromBuiltin},
	} {
		s := mustResolve(t, m, tc.name)
		if got := tc.get(s); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s.%s = %v, want %v", tc.name, tc.key, got, tc.want)
		}
		if s.Sources[tc.key] != tc.src {
			t.Errorf("%s.%s source = %q, want %q", tc.name, tc.key, s.Sources[tc.key], tc.src)
		}
	}
	if s := mustResolve(t, m, "a"); !strings.HasSuffix(filepath.ToSlash(s.SpecFile), "a/.agentyard.yaml") {
		t.Errorf("spec file = %q", s.SpecFile)
	}
	if s := mustResolve(t, m, "c"); s.SpecFile != "" {
		t.Errorf("c has no spec file, got %q", s.SpecFile)
	}
}

func TestPeersReadsAuthComeFromMesh(t *testing.T) {
	mesh := `
defaults:
  auth: { claude: { api_key: keychain:anthropic } }
projects:
  a: { path: $ROOT/a, reads: [b] }
  b: { path: $ROOT/b, auth: {} }
peers:
  a: [b]
`
	m, root := setup(t, mesh, map[string]string{
		"a": "access: { reads: [b] }\n",
		"b": "access: { reads: [a] }\n", // ignored, with a warning
	})
	a, b := mustResolve(t, m, "a"), mustResolve(t, m, "b")
	if !reflect.DeepEqual(a.Peers, []string{"b"}) || len(b.Peers) != 0 {
		t.Errorf("peers a=%v b=%v", a.Peers, b.Peers)
	}
	if !reflect.DeepEqual(a.Reads, []string{"b"}) || a.ReadPaths["b"] != filepath.Join(root, "b") {
		t.Errorf("a reads %v %v", a.Reads, a.ReadPaths)
	}
	if len(b.Reads) != 0 || len(b.Warnings) != 1 || !strings.Contains(b.Warnings[0], "access.reads is ignored") {
		t.Errorf("b reads=%v warnings=%v", b.Reads, b.Warnings)
	}
	if a.Auth.Mode != AuthAPIKey || a.Auth.APIKey.String() != "keychain:anthropic" {
		t.Errorf("a auth = %+v", a.Auth)
	}
	if b.Auth.Mode != AuthReuse {
		t.Errorf("b: auth {} in its entry means reuse, got %+v", b.Auth)
	}
}

func TestResolveOrchestratorAndRemote(t *testing.T) {
	mesh := `
hosts: { devbox: "ssh://me@devbox" }
defaults: { model: haiku }
projects:
  a: { path: $ROOT/a }
  t: { path: ~/ml, host: devbox, description: trainer }
orchestrator:
  lead: { coordinates: [a, t@devbox], model: opus }
`
	m, _ := setup(t, mesh, map[string]string{"a": ""})
	lead := mustResolve(t, m, "lead")
	if lead.Kind != KindOrchestrator || lead.RexSession() != "mesh" || lead.Model != "opus" || lead.Land != "" {
		t.Errorf("lead = %+v", lead)
	}
	if !reflect.DeepEqual(lead.Peers, []string{"a", "t@devbox"}) || len(lead.ReadPaths) != 0 { // it asks its projects' agents
		t.Errorf("lead peers %v paths %v", lead.Peers, lead.ReadPaths)
	}
	tr := mustResolve(t, m, "t@devbox")
	if tr.Local() || tr.Address() != "t@devbox" || tr.Path != "~/ml" || tr.Description != "trainer" {
		t.Errorf("t = %+v", tr)
	}
	if _, err := Resolve(m, "t"); err == nil {
		t.Error("bare t should not resolve the remote project")
	}
	if _, err := Resolve(m, "nope"); err == nil || !strings.Contains(err.Error(), `no agent "nope"`) {
		t.Errorf("unknown: %v", err)
	}
	all, err := ResolveAll(m)
	if err != nil || len(all) != 3 || all[2].Name != "lead" {
		t.Errorf("ResolveAll = %v, %v", all, err)
	}
}

func TestResolveScratch(t *testing.T) {
	mesh := `
projects:
  a: { path: $ROOT/a }
scratch:
  notes: { model: opus }
peers:
  notes: [a]
`
	m, _ := setup(t, mesh, map[string]string{"a": ""})
	s := mustResolve(t, m, "notes")
	if s.Kind != KindScratch || !s.Folderless() || s.RexSession() != "mesh" || s.RexWindow() != "notes" || s.Workdir() != FolderlessWorkdir || s.Path != "" || s.Model != "opus" || !slices.Equal(s.Peers, []string{"a"}) {
		t.Errorf("notes = %+v", s)
	}
	m, _ = setup(t, strings.Replace(mesh, "model: opus", "isolation: none", 1), map[string]string{"a": ""})
	if s, err := Resolve(m, "notes"); err == nil {
		if _, err = PlanSpawn(s, Env{}); err == nil {
			t.Error("a scratch agent runs with no isolation")
		}
	}
}

func TestWarnings(t *testing.T) {
	mesh := "projects:\n  a: { path: $ROOT/a }\n  gone: { path: $ROOT/gone }\n  x: { path: $ROOT/x, harness_version: latest }\n  y: { path: $ROOT/y, harness: agy }\n"
	m, _ := setup(t, mesh, map[string]string{
		"a": "agent:\n  mcp:\n    linear: { url: \"https://mcp.linear.app/mcp\" }\n",
		"x": "", "y": "",
	})
	if w := mustResolve(t, m, "a").Warnings; len(w) != 1 || !strings.Contains(w[0], "MCP server linear needs mcp.linear.app") {
		t.Errorf("a warnings = %v", w)
	}
	if w := mustResolve(t, m, "gone").Warnings; len(w) != 1 || !strings.Contains(w[0], "is missing") {
		t.Errorf("gone warnings = %v", w)
	}
	if x := mustResolve(t, m, "x"); x.Toolchain.HarnessVersion != "2.1.358" || len(x.Warnings) != 0 {
		t.Errorf("x = %s %v", x.Toolchain.HarnessVersion, x.Warnings)
	}
	if y := mustResolve(t, m, "y"); y.Toolchain.HarnessVersion != version("agy") || len(y.Warnings) != 0 || !y.Auth.Default {
		t.Errorf("y (agy) = %s %v %+v", y.Toolchain.HarnessVersion, y.Warnings, y.Auth)
	}
}

func TestRepoSpecErrorFails(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": "agent: { modle: x }\n"})
	_, err := Resolve(m, "a")
	if err == nil || !strings.Contains(err.Error(), `.agentyard.yaml:1:10: agent: unknown key "modle"`) {
		t.Errorf("err = %v", err)
	}
}

func TestTemplateHash(t *testing.T) {
	base := "agent: { model: opus }\ntoolchain: { init: [apk add go] }\n"
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": base})
	h0 := mustResolve(t, m, "a").TemplateHash()
	if len(h0) != 12 {
		t.Fatalf("hash %q", h0)
	}
	cases := []struct {
		name, spec, mesh string
		changes          bool
	}{
		{"same spec", base, "", false},
		{"model", "agent: { model: haiku }\ntoolchain: { init: [apk add go] }\n", "", false},
		{"permissions, MCP, instructions", "agent: { model: opus, permissions: skip, instructions: hi, mcp: { x: { command: [x] } } }\ntoolchain: { init: [apk add go] }\n", "", false},
		{"egress, ports, windows", base + "access: { egress: [a.com], ports: [3000] }\nwindows: { nvim: [nvim] }\n", "", false},
		{"mesh policy", base, ", inbound: queue, lifecycle: resident", false},
		{"init", "toolchain: { init: [apk add go, apk add jq] }\n", "", true},
		{"init order", "toolchain: { init: [apk add jq, apk add go] }\n", "", true},
		{"image", base + "", ", image: debian:trixie", true},
		// The harness is a tool layer, not part of the template.
		{"harness version", "toolchain: { init: [apk add go], harness_version: 2.2.0 }\n", "", false},
		{"harness unpinned", "toolchain: { init: [apk add go], harness_version: stable }\n", "", false},
		{"tool layers", "toolchain: { init: [apk add go], layers: [go@1.27.5] }\n", "", false},
		{"resources", base + "resources: { cpus: 8, memory: 8192 }\n", "", false},
		{"egress_remove", base, ", egress_remove: [github.com]", false},
		{"mcp packages", "toolchain: { init: [apk add go], mcp_packages: [x] }\n", "", true},
		{"tabs: host", base, ", tabs: host", false},
		{"rex: vm layers Rex in", base, ", rex: vm", true},
	}
	for _, tc := range cases {
		m, _ := setup(t, "projects:\n  a: { path: $ROOT/a"+tc.mesh+" }\n", map[string]string{"a": tc.spec})
		h := mustResolve(t, m, "a").TemplateHash()
		if (h != h0) != tc.changes {
			t.Errorf("%s: hash %s vs %s, want changed=%v", tc.name, h, h0, tc.changes)
		}
	}
}

func TestPlanSpawn(t *testing.T) {
	mesh := `
defaults: { egress: [proxy.golang.org, api.anthropic.com] }
projects:
  backend:  { path: $ROOT/backend, ports: ["8080:80"] }
  frontend: { path: $ROOT/frontend, reads: [backend], session: fresh, auth: { claude: { api_key: keychain:anthropic } } }
`
	m, root := setup(t, mesh, map[string]string{
		"backend":  "agent: { model: opus, permissions: skip, instructions: Reply with the diff. }\nresources: { cpus: 4, memory: 4096 }\n",
		"frontend": "agent: { permissions: { allow: [\"Bash(go test:*)\"] } }\n",
	})
	env := Env{Dir: testkit.Abs("/sm"), TZ: "Asia/Kolkata", HasConversation: true}
	be, err := PlanSpawn(mustResolve(t, m, "backend"), env)
	if err != nil {
		t.Fatal(err)
	}
	hash := mustResolve(t, m, "backend").TemplateHash()
	if be.Template.Path != filepath.Join(testkit.Abs("/sm/templates"), hash+".smolmachine") || be.Template.Hash != hash || be.Template.BuildDir != filepath.Join(testkit.Abs("/sm/templates/build"), hash) {
		t.Errorf("template = %+v", be.Template)
	}
	if len(be.Template.Files) != 2 || strings.Contains(be.Template.Files[1].Content, "agentyard-build/agentyard") {
		t.Errorf("the guest binary is mounted, not baked: %+v", be.Template.Files)
	}
	create := testkit.Unix(be.Instance.Recreate[1].String())
	lb := be.Instance.Labels
	if lb[LabelAgent] != "backend" || lb[LabelTemplate] != hash || len(lb[LabelCreate]) != 12 || len(lb) != 3 {
		t.Errorf("labels = %v", lb)
	}
	for _, want := range []string{
		"smolvm machine create --name backend-agent --from /sm/templates/" + hash + ".smolmachine -u agent -w /workspace --cpus 4 --mem 4096",
		"-v " + root + "/backend:/workspace -v /sm/state/backend:/state -v /sm/guest:/opt/agentyard:ro",
		"--allow-host api.anthropic.com --allow-host proxy.golang.org -p 8080:80",
		"--mount-socket /sm/agents/backend.sock:/run/agentyard.sock",
		"--secret-file AGENTYARD_CLAUDE_TOKEN=/sm/secrets/claude-access-token --credential claude=AGENTYARD_CLAUDE_TOKEN@api.anthropic.com",
		"--label agentyard.agent=backend --label agentyard.template=" + hash + " --label agentyard.create=" + lb[LabelCreate],
		"-e 'GIT_AUTHOR_NAME=backend (agentyard)'",
		"-e ENABLE_CLAUDEAI_MCP_SERVERS=false",
	} {
		if !strings.Contains(create, testkit.Unix(want)) {
			t.Errorf("create is missing %q:\n%s", want, create)
		}
	}
	if strings.Count(create, "api.anthropic.com --allow-host") != 1 {
		t.Errorf("egress not deduplicated: %s", create)
	}
	if got := be.Rex.NewSession.String(); got != "rex new backend --window agent --json -- agentyard guest window -- smolvm machine exec -it -u agent -e TERM=xterm-256color -e COLORTERM=truecolor -e TERM_PROGRAM=rex -e SNACKS_KITTY=1 -e LANG=C.UTF-8 -e TZ=Asia/Kolkata -e GIT_CONFIG_COUNT=3 -e GIT_CONFIG_KEY_0=safe.directory -e 'GIT_CONFIG_VALUE_0=*' -e GIT_CONFIG_KEY_1=core.checkStat -e GIT_CONFIG_VALUE_1=minimal -e GIT_CONFIG_KEY_2=core.trustctime -e GIT_CONFIG_VALUE_2=false --name backend-agent -- "+
		"/opt/agentyard/agentyard guest launch --login-env --report /state/login-env.json --keep CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC,CLAUDE_CODE_DISABLE_OFFICIAL_MARKETPLACE_AUTOINSTALL,CLAUDE_CONFIG_DIR,DISABLE_AUTOUPDATER,ENABLE_CLAUDEAI_MCP_SERVERS,GIT_AUTHOR_EMAIL,GIT_AUTHOR_NAME,GIT_COMMITTER_EMAIL,GIT_COMMITTER_NAME,GIT_CONFIG_COUNT,GIT_CONFIG_KEY_0,GIT_CONFIG_KEY_1,GIT_CONFIG_KEY_2,GIT_CONFIG_VALUE_0,GIT_CONFIG_VALUE_1,GIT_CONFIG_VALUE_2,USER --replace /state/harness.pid "+
		"-- claude --model opus --permission-mode bypassPermissions --continue '<envelope>'" {
		t.Errorf("rex = %s", got)
	}
	if !strings.HasPrefix(be.Rex.NewWindow.String(), "rex window new -s backend agent --json -- agentyard guest window -- smolvm machine exec") {
		t.Errorf("rex window = %s", be.Rex.NewWindow)
	}
	var settings struct {
		Hooks           map[string]any `json:"hooks"`
		DisableAutoMode string         `json:"disableAutoMode"`
		Permissions     map[string]any `json:"permissions"`
	}
	if err := json.Unmarshal([]byte(be.Render[0].Content), &settings); err != nil {
		t.Fatal(err)
	}
	if len(settings.Hooks) != 21 || settings.DisableAutoMode != "disable" || settings.Permissions["defaultMode"] != "bypassPermissions" {
		t.Errorf("settings = %+v", settings)
	}
	if !strings.Contains(be.Render[0].Content, `"/opt/agentyard/agentyard guest hook Stop"`) || !strings.Contains(be.Render[1].Content, `"command": "/opt/agentyard/agentyard"`) {
		t.Errorf("hooks and MCP must run the mounted guest binary:\n%s\n%s", be.Render[0].Content, be.Render[1].Content)
	}
	if be.Rex.Note != "" {
		t.Errorf("note with a conversation = %q", be.Rex.Note)
	}

	// The create label tracks every create-time setting.
	m2, _ := setup(t, strings.Replace(mesh, `ports: ["8080:80"]`, `ports: ["8080:80"], memory: 8192`, 1), map[string]string{"backend": ""})
	be2, err := PlanSpawn(mustResolve(t, m2, "backend"), env)
	if err != nil {
		t.Fatal(err)
	}
	if be2.Instance.Labels[LabelTemplate] == "" || be2.Instance.Labels[LabelCreate] == lb[LabelCreate] {
		t.Errorf("memory change must change agentyard.create: %v vs %v", be2.Instance.Labels, lb)
	}

	// session: resume with no conversation yet: no --continue.
	first, err := PlanSpawn(mustResolve(t, m, "backend"), Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(first.Rex.NewSession.String(), "--continue") || !strings.Contains(first.Rex.Note, "no --continue yet") {
		t.Errorf("first start = %s (%s)", first.Rex.NewSession, first.Rex.Note)
	}
	if !slices.ContainsFunc(be.Render, func(f RenderedFile) bool { return strings.HasSuffix(f.Path, "CLAUDE.md") }) {
		t.Error("instructions not rendered")
	}

	fe, err := PlanSpawn(mustResolve(t, m, "frontend"), env)
	if err != nil {
		t.Fatal(err)
	}
	create = testkit.Unix(fe.Instance.Recreate[1].String())
	for _, want := range []string{
		"-v " + root + "/backend:/peers/backend:ro",
		"--secret-file ANTHROPIC_API_KEY=/sm/secrets/frontend.anthropic-api-key --credential anthropic=ANTHROPIC_API_KEY@api.anthropic.com",
	} {
		if !strings.Contains(create, testkit.Unix(want)) {
			t.Errorf("frontend create is missing %q:\n%s", want, create)
		}
	}
	if strings.Contains(fe.Rex.NewSession.String(), "--continue") || !strings.Contains(fe.Rex.NewSession.String(), "--permission-mode default '<envelope>'") {
		t.Errorf("frontend rex = %s", fe.Rex.NewSession)
	}
	if fe.Credentials[0].Source != "keychain:anthropic (from mesh.yaml auth)" {
		t.Errorf("cred = %+v", fe.Credentials[0])
	}
	if !strings.Contains(fe.Render[1].Content, "customApiKeyResponses") || len(fe.Render) != 2 {
		t.Errorf("api_key mode renders no .credentials.json and pre-approves the key: %+v", fe.Render)
	}
	if !strings.Contains(fe.Render[0].Content, `"Bash(go test:*)"`) {
		t.Errorf("allow rules not rendered: %s", fe.Render[0].Content)
	}
}

func TestPlanSpawnOrchestratorAndErrors(t *testing.T) {
	mesh := `
hosts: { devbox: "ssh://me@devbox" }
projects:
  a: { path: $ROOT/a }
  t: { path: ~/ml, host: devbox }
orchestrator:
  lead: { coordinates: [a, t@devbox] }
`
	m, root := setup(t, mesh, map[string]string{"a": ""})
	p, err := PlanSpawn(mustResolve(t, m, "lead"), Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	create := testkit.Unix(p.Instance.Recreate[1].String())
	if !strings.Contains(create, "-w /home/agent -v /sm/state/lead:/state -v /sm/guest:/opt/agentyard:ro -v /sm/layers") || strings.Contains(create, testkit.Unix(root+"/a")) || strings.Contains(create, ":/workspace") {
		t.Errorf("lead create = %s", create)
	}
	if p.Rex.Session != "mesh" || p.Rex.Window != "lead" {
		t.Errorf("lead rex = %+v", p.Rex)
	}
	if !strings.Contains(p.Render[1].Content, `"/home/agent"`) {
		t.Errorf("lead trusts /home/agent: %s", p.Render[1].Content)
	}
	if _, err := PlanSpawn(mustResolve(t, m, "t@devbox"), Env{}); !errors.Is(err, ErrRemote) {
		t.Errorf("remote: %v", err)
	}
	if _, err := PlanSpawn(&Spec{Name: "x", Harness: "nope"}, Env{}); !errors.Is(err, ErrNoAdapter) {
		t.Errorf("no adapter: %v", err)
	}
}

func TestPlanHasNoSecretValues(t *testing.T) {
	t.Setenv("FAKE_KEY", "sk-ant-THIS-MUST-NOT-APPEAR")
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a, auth: { claude: { api_key: env:FAKE_KEY } } }\n", map[string]string{"a": ""})
	p, err := PlanSpawn(mustResolve(t, m, "a"), Env{Dir: testkit.Abs("/sm")})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "THIS-MUST-NOT-APPEAR") || !strings.Contains(string(b), "env:FAKE_KEY") {
		t.Error("the plan must show the reference, never the value")
	}
}

func TestShellJoin(t *testing.T) {
	got := ShellJoin([]string{"a", "b c", "it's", "", "x=y:z,w/v@h", "<e>"})
	if want := `a 'b c' 'it'\''s' '' x=y:z,w/v@h '<e>'`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestSmolfileAndInit(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": "toolchain: { image: debian:trixie-slim, init: [apt-get install -y golang], mcp_packages: [\"@x/y\"] }\nresources: { cpus: 2 }\n"})
	s := mustResolve(t, m, "a")
	sf := s.Smolfile("/sm/templates/build/h")
	for _, want := range []string{`image = "debian:trixie-slim"`, `volumes = ["/sm/templates/build/h:/agentyard-build:ro"]`, "template " + s.TemplateHash()} {
		if !strings.Contains(sf, want) {
			t.Errorf("Smolfile missing %q:\n%s", want, sf)
		}
	}
	if strings.Contains(sf, "cpus") || strings.Contains(sf, "memory") {
		t.Error("cpus and memory are create-time, not in the template")
	}
	init, err := s.InitScript()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"apt-get install -y golang\n", "npm install -g @x/y", "/etc/profile.d/agentyard-layers.sh", "harness=layer"} {
		if !strings.Contains(init, want) {
			t.Errorf("init.sh missing %q:\n%s", want, init)
		}
	}
	if strings.Contains(init, "claude.ai/install.sh") || strings.Contains(sf, "DISABLE_AUTOUPDATER") {
		t.Errorf("Claude is a layer, not installed into the template:\n%s\n%s", sf, init)
	}
	if strings.Contains(init, "agentyard-build/agentyard") {
		t.Errorf("init.sh installs the guest binary; it's mounted instead:\n%s", init)
	}
}

func TestListUnion(t *testing.T) {
	mesh := `
defaults:
  egress: [github.com, proxy.golang.org]
  init: [apk add git]
  mcp: { docs: { url: "https://docs.example/mcp" }, x: { command: [x-default] } }
  ports: ["3000"]
projects:
  a: { path: $ROOT/a, egress: [extra.dev, github.com], egress_remove: [proxy.golang.org], mcp: { x: { command: [x-mesh] } }, ports: ["3000:3001"] }
  b: { path: $ROOT/b }
`
	m, _ := setup(t, mesh, map[string]string{
		"a": "toolchain: { init: [apk add go, apk add git] }\nagent:\n  mcp: { pg: { command: [pg] } }\naccess: { egress: [sum.golang.org, github.com], ports: [8080] }\n",
		"b": "",
	})
	a := mustResolve(t, m, "a")
	want := map[string]any{
		"egress":         []string{"github.com", "sum.golang.org", "extra.dev"},
		"egress sources": []Source{FromDefaults, FromRepo, FromMesh},
		"init":           []string{"apk add git", "apk add go"},
		"init sources":   []Source{FromDefaults, FromRepo},
		"ports":          []config.Port{{Host: 3000, Guest: 3001}, {Host: 8080, Guest: 8080}},
		"ports sources":  []Source{FromMesh, FromRepo},
		"mcp sources":    []Source{FromDefaults, FromRepo, FromMesh},
		"egress_remove":  []string{"proxy.golang.org"},
	}
	got := map[string]any{
		"egress":         a.Egress,
		"egress sources": a.EntrySources["egress"],
		"init":           a.Toolchain.Init,
		"init sources":   a.EntrySources["init"],
		"ports":          a.Ports,
		"ports sources":  a.EntrySources["ports"],
		"mcp sources":    a.EntrySources["mcp"],
		"egress_remove":  a.EgressRemove,
	}
	for k, w := range want {
		if !reflect.DeepEqual(got[k], w) {
			t.Errorf("%s = %v, want %v", k, got[k], w)
		}
	}
	var names []string
	for _, srv := range a.MCP {
		names = append(names, srv.Name)
	}
	if !reflect.DeepEqual(names, []string{"docs", "pg", "x"}) || a.MCP[2].Command[0] != "x-mesh" {
		t.Errorf("mcp = %+v", a.MCP)
	}
	if a.Sources["egress"] != FromMesh || a.Sources["init"] != FromRepo {
		t.Errorf("sources = %v", a.Sources)
	}
	b := mustResolve(t, m, "b")
	if !reflect.DeepEqual(b.Egress, []string{"github.com", "proxy.golang.org"}) || len(b.EntrySources["egress"]) != 2 || len(b.EgressRemove) != 0 {
		t.Errorf("b egress = %v %v", b.Egress, b.EntrySources)
	}
	if len(b.EntrySources["ports"]) != 1 || b.EntrySources["mcp"][1] != FromDefaults {
		t.Errorf("b sources = %v", b.EntrySources)
	}
}

func TestHasConversation(t *testing.T) {
	state := t.TempDir()
	if HasConversation(state, "/workspace") {
		t.Error("empty state dir")
	}
	dir := filepath.Join(state, "claude", "projects", "-workspace")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if HasConversation(state, "/workspace") {
		t.Error("a project dir with no transcript")
	}
	if err := os.WriteFile(filepath.Join(dir, "c0ffee.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !HasConversation(state, "/workspace") || HasConversation(state, "/projects") {
		t.Error("transcript under -workspace only")
	}
	s := &Spec{Name: "lead", Kind: KindOrchestrator}
	if filepath.ToSlash(s.StateDir("/sm")) != "/sm/state/lead" || s.Workdir() != "/home/agent" {
		t.Errorf("StateDir %s Workdir %s", s.StateDir("/sm"), s.Workdir())
	}
}

// A reads or coordinates folder that's missing isn't mounted (smolvm
// would refuse the VM), and the spec says so.
func TestMissingReadFolderIsNotMounted(t *testing.T) {
	mesh := `
projects:
  a: { path: $ROOT/a, reads: [b, gone] }
  b: { path: $ROOT/b }
  gone: { path: $ROOT/gone }
orchestrator:
  lead: { coordinates: [a, gone] }
`
	m, root := setup(t, mesh, map[string]string{"a": "", "b": ""})
	a := mustResolve(t, m, "a")
	if _, ok := a.ReadPaths["gone"]; ok || a.ReadPaths["b"] != filepath.Join(root, "b") {
		t.Errorf("read paths = %v", a.ReadPaths)
	}
	if !slices.ContainsFunc(a.Warnings, func(w string) bool {
		return strings.Contains(w, "gone's folder") && strings.Contains(w, "is missing, so it isn't mounted read-only")
	}) {
		t.Errorf("warnings = %v", a.Warnings)
	}
	p, err := PlanSpawn(a, Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if c := testkit.Unix(p.Instance.Recreate[1].String()); !strings.Contains(c, testkit.Unix(root+"/b:/peers/b:ro")) || strings.Contains(c, "/peers/gone") {
		t.Errorf("a create = %s", c)
	}
	lead := mustResolve(t, m, "lead")
	p, err = PlanSpawn(lead, Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if c := testkit.Unix(p.Instance.Recreate[1].String()); strings.Contains(c, "/projects") || strings.Contains(c, testkit.Unix(root+"/a")) {
		t.Errorf("lead create = %s: an orchestrator's projects aren't shared", c)
	}
}

func TestPlanToolLayers(t *testing.T) {
	m, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": "toolchain: { layers: [node@26.15.1, pnpm@9] }\n"})
	s := mustResolve(t, m, "a")
	p, err := PlanSpawn(s, Env{Dir: testkit.Abs("/sm")})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Template.Layers); n != 3 {
		t.Fatalf("%d layers, want claude, node, pnpm", n)
	}
	c, n, pn := p.Template.Layers[0], p.Template.Layers[1], p.Template.Layers[2]
	create := testkit.Unix(ShellJoin(p.Instance.Recreate[1].Argv))
	dirs := guestBin + ":" + n.Guest() + "/bin:" + pn.Guest() + "/bin"
	for _, want := range []string{
		"-v /sm/layers:/opt/layers:ro",
		"-e PATH=" + dirs + ":/usr/local/sbin:",
		"-e AGENTYARD_PATH=" + dirs + " ",
		"-e NPM_CONFIG_PREFIX=/home/agent/.npm-global",
	} {
		if !strings.Contains(create, testkit.Unix(want)) {
			t.Errorf("create missing %q:\n%s", want, create)
		}
	}
	// pnpm is filled with node on its PATH.
	fill := testkit.Unix(strings.Join(pn.Cmds[2].Argv, " "))
	if !strings.Contains(fill, "export PATH="+n.Guest()+"/bin:$PATH") {
		t.Errorf("pnpm's fill doesn't run with node:\n%s", fill)
	}
	if !strings.Contains(fill, "-v /sm/layers/.fill-"+pn.Key+":/out") && !strings.Contains(testkit.Unix(strings.Join(pn.Cmds[0].Argv, " ")), "/sm/layers/.fill-"+pn.Key+":/out") {
		t.Errorf("fill VM doesn't mount the staging folder: %v", pn.Cmds[0].Argv)
	}

	m2, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": "toolchain: { layers: [ruby@3.4.1] }\n"})
	s2 := mustResolve(t, m2, "a")
	if !strings.Contains(strings.Join(s2.Warnings, "\n"), "no ruby layer") {
		t.Errorf("warnings = %v", s2.Warnings)
	}
	if _, err := PlanSpawn(s2, Env{Dir: testkit.Abs("/sm")}); err == nil {
		t.Error("a plan with an unknown layer")
	}
	// "stable" and "latest" are the version agents use too: a layer.
	m3, _ := setup(t, "projects:\n  a: { path: $ROOT/a }\n", map[string]string{"a": "toolchain: { harness_version: stable }\n"})
	p3, err := PlanSpawn(mustResolve(t, m3, "a"), Env{Dir: testkit.Abs("/sm")})
	if err != nil {
		t.Fatal(err)
	}
	if len(p3.Template.Layers) != 1 || p3.Template.Layers[0].Key != c.Key {
		t.Errorf("stable's layers: %+v", p3.Template.Layers)
	}
}

// Layer keys name the guest's architecture: pin it, so expected output is
// the same on every host.
func init() { toollayer.GuestArch = func() string { return "arm64" } }

// smolvm boots a VM with at most MaxVMMounts shared folders. An
// orchestrator shares none of its projects, so it may coordinate any
// number; a project reading too many others is refused before smolvm is
// asked, saying how many it may read.
func TestTooManyFoldersForAVM(t *testing.T) {
	mesh := func(n int, top string) (string, map[string]string, []string) {
		var b strings.Builder
		files := map[string]string{top: ""}
		var names []string
		b.WriteString("projects:\n")
		for i := 1; i <= n; i++ {
			name := fmt.Sprintf("p%d", i)
			names = append(names, name)
			files[name] = ""
			fmt.Fprintf(&b, "  %s: { path: $ROOT/%s }\n", name, name)
		}
		return b.String(), files, names
	}
	text, files, names := mesh(12, "web")
	m, _ := setup(t, text+fmt.Sprintf("orchestrator:\n  lead: { coordinates: [%s] }\n", strings.Join(names, ", ")), files)
	p, err := PlanSpawn(mustResolve(t, m, "lead"), Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatalf("an orchestrator of 12 projects: %v", err)
	}
	if n := strings.Count(p.Instance.Recreate[1].String(), " -v "); n != 3 {
		t.Errorf("lead shares %d folders, want its own 3", n)
	}
	reading := func(n int) error {
		text, files, names := mesh(n, "web")
		m, _ := setup(t, text+fmt.Sprintf("  web: { path: $ROOT/web, reads: [%s] }\n", strings.Join(names, ", ")), files)
		_, err := PlanSpawn(mustResolve(t, m, "web"), Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
		return err
	}
	if err := reading(7); err != nil {
		t.Fatalf("reading 7: %v", err)
	}
	err = reading(8)
	if !errors.Is(err, ErrTooManyFolders) {
		t.Fatalf("reading 8: err = %v, want ErrTooManyFolders", err)
	}
	for _, want := range []string{"web needs 12", "at most 11", "reads 8 other projects", "share at most 7 in all"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
}

func TestMountsArePlanned(t *testing.T) {
	mesh := `
projects:
  a:
    path: $ROOT/a
    mounts:
      - { path: $ROOT/data, at: /data }
      - { path: $ROOT/out, at: /home/agent/out, writable: true }
      - { path: $ROOT/gone, at: /gone }
`
	m, root := setup(t, mesh, map[string]string{"a": "", "data": "", "out": ""})
	a := mustResolve(t, m, "a")
	if len(a.Mounts) != 2 || a.Mounts[0].Path != filepath.Join(root, "data") {
		t.Errorf("mounts = %+v", a.Mounts)
	}
	if !slices.ContainsFunc(a.Warnings, func(w string) bool { return strings.Contains(w, "isn't mounted at /gone") }) {
		t.Errorf("warnings = %v", a.Warnings)
	}
	p, err := PlanSpawn(a, Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	c := testkit.Unix(p.Instance.Recreate[1].String())
	if !strings.Contains(c, testkit.Unix(root+"/data:/data:ro")) || !strings.Contains(c, testkit.Unix(root+"/out:/home/agent/out"+AgentOwns)) || strings.Contains(c, "/gone") {
		t.Errorf("create = %s", c)
	}
	// Another folder is another VM: the create label changes, so the next
	// start recreates it.
	m2, _ := setup(t, strings.Replace(mesh, "at: /data }", "at: /mnt/data }", 1), map[string]string{"a": "", "data": "", "out": ""})
	p2, err := PlanSpawn(mustResolve(t, m2, "a"), Env{Dir: testkit.Abs("/sm"), TZ: "UTC"})
	if err != nil {
		t.Fatal(err)
	}
	if p2.Instance.Labels[LabelCreate] == p.Instance.Labels[LabelCreate] {
		t.Error("moving a folder kept the VM")
	}
}

// config.ReservedMountPaths names every path agentyard mounts in a sandbox.
func TestReservedMountPaths(t *testing.T) {
	own := config.ReservedMountPaths[:8]
	for _, p := range []string{"/workspace", "/state", "/peers", "/out", GuestMount, ContainerTrust, toollayer.Mount, RexDebMount, FolderlessWorkdir} {
		if !slices.Contains(own, p) && !slices.Contains(config.ReservedMountPaths, p) {
			t.Errorf("%s isn't reserved", p)
		}
		if why := config.MountAtProblem(p + "/x"); p != FolderlessWorkdir && why == "" {
			t.Errorf("%s/x is allowed", p)
		}
	}
}

func TestSSHIsPlanned(t *testing.T) {
	mesh := `
projects:
  a: { path: $ROOT/a, ssh: { keys: [SHA256:abcdefghijklmnopqrstu], hosts: [github.com] } }
  b: { path: $ROOT/b, isolation: none, ssh: { keys: [SHA256:abcdefghijklmnopqrstu], hosts: [github.com] } }
  c: { path: $ROOT/c }
`
	m, _ := setup(t, mesh, map[string]string{"a": "", "b": "", "c": ""})
	a := mustResolve(t, m, "a")
	if !slices.Contains(a.Egress, "github.com") {
		t.Errorf("egress = %v: an SSH host must be reachable", a.Egress)
	}
	env := Env{Dir: testkit.Abs("/sm"), TZ: "UTC"}
	p, err := PlanSpawn(a, env)
	if err != nil {
		t.Fatal(err)
	}
	c := testkit.Unix(p.Instance.Recreate[1].String())
	for _, want := range []string{testkit.Unix(a.SSHSocketPath(env.Dir)) + ":" + SSHGuestSocket, "SSH_AUTH_SOCK=" + SSHGuestSocket, "GIT_SSH_COMMAND=", "--allow-host github.com"} {
		if !strings.Contains(c, want) {
			t.Errorf("create lacks %q: %s", want, c)
		}
	}
	if !a.UsesSSH(IsolationVM) || mustResolve(t, m, "b").UsesSSH(IsolationNone) || mustResolve(t, m, "c").UsesSSH(IsolationVM) {
		t.Error("UsesSSH")
	}
	pc, err := PlanSpawn(mustResolve(t, m, "c"), env)
	if err != nil {
		t.Fatal(err)
	}
	if c := pc.Instance.Recreate[1].String(); strings.Contains(c, "ssh") {
		t.Errorf("c has SSH: %s", c)
	}
	if cfg := SSHConfig(true); !strings.Contains(cfg, "ProxyCommand "+guestBinary+" guest connect %h %p") || !strings.Contains(cfg, "StrictHostKeyChecking yes") || strings.Contains(SSHConfig(false), "ProxyCommand") {
		t.Errorf("config:\n%s", cfg)
	}
}

// One name on this machine and two others: each address is its own agent,
// with its own settings, links and folders, and a name that isn't found
// says which were meant.
func TestResolveNamesakes(t *testing.T) {
	mesh := `
hosts: { orb: "ssh://me@orb", wtt: "ssh://me@wtt", far: "ssh://me@far" }
projects:
  web: { path: $ROOT/web, model: opus, reads: [docs] }
  web@orb: { model: haiku }
  web@wtt: {}
  docs: { path: $ROOT/docs }
  docs@orb: {}
  api: { host: orb }
  lead@orb: {}
orchestrator:
  lead: { coordinates: [web, web@orb] }
peers:
  web: [web@orb]
  web@orb: [web, web@wtt]
`
	m, root := setup(t, mesh, map[string]string{"web": "", "docs": ""})
	here, orb, wtt := mustResolve(t, m, "web"), mustResolve(t, m, "web@orb"), mustResolve(t, m, "web@wtt")
	if !here.Local() || here.Path != filepath.Join(root, "web") || here.Model != "opus" || !slices.Equal(here.Peers, []string{"web@orb"}) {
		t.Errorf("web = %+v", here)
	}
	if orb.Local() || orb.Address() != "web@orb" || orb.Path != "" || orb.Model != "haiku" || !slices.Equal(orb.Peers, []string{"web", "web@wtt"}) {
		t.Errorf("web@orb = %+v", orb)
	}
	if wtt.Address() != "web@wtt" || wtt.Model == "haiku" || wtt.Model == "opus" || len(wtt.Peers) != 0 {
		t.Errorf("web@wtt = %+v", wtt)
	}
	// reads name this machine's projects: docs here, never orb's.
	if got := here.ReadPaths["docs"]; got != filepath.Join(root, "docs") {
		t.Errorf("web reads docs at %q (%v)", got, here.ReadPaths)
	}
	// An orchestrator and another machine's project of its name.
	if s := mustResolve(t, m, "lead"); s.Kind != KindOrchestrator || !slices.Equal(s.Peers, []string{"web", "web@orb"}) {
		t.Errorf("lead = %+v", s)
	}
	if s := mustResolve(t, m, "lead@orb"); s.Kind != KindProject || s.Host != "orb" {
		t.Errorf("lead@orb = %+v", s)
	}
	for addr, want := range map[string]string{
		"web@far":  `no agent "web@far": web is here and on orb and wtt, so write web, web@orb or web@wtt`,
		"docs@wtt": `no agent "docs@wtt": docs is here and on orb, so write docs or docs@orb`,
		"api":      `no agent "api": api is on host orb, so write api@orb`,
		"api@wtt":  `no agent "api@wtt": api is on host orb, so write api@orb`,
		"docs@far": `no agent "docs@far": docs is here and on orb, so write docs or docs@orb`,
		"lead@wtt": `no agent "lead@wtt": lead is on host orb, so write lead@orb`,
		"nope@orb": `no agent "nope@orb"`,
	} {
		if _, err := Resolve(m, addr); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%s: %v", addr, err)
		}
	}
	all, err := ResolveAll(m)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range all {
		got = append(got, s.Address())
	}
	slices.Sort(got)
	if want := []string{"api@orb", "docs", "docs@orb", "lead", "lead@orb", "web", "web@orb", "web@wtt"}; !slices.Equal(got, want) {
		t.Errorf("every agent: %v", got)
	}
}

// A machine's default of no isolation is for its projects: an agent without a
// folder keeps its sandbox, unless its own settings say what can't be.
func TestDefaultIsolation(t *testing.T) {
	m, err := config.ParseMesh("mesh.yaml", []byte("defaults: { isolation: none }\nprojects:\n  api: { path: ~/api }\n  web: { path: ~/web, isolation: vm }\norchestrator:\n  lead: { coordinates: [api] }\nscratch:\n  try: {}\n  bad: { isolation: none }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"api": IsolationNone, "web": IsolationVM, "lead": "", "try": "", "bad": IsolationNone} {
		if s, err := Resolve(m, name); err != nil || s.Isolation != want {
			t.Errorf("%s: %+v %v, want %q", name, s, err, want)
		}
	}
}
