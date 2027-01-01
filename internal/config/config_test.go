package config

import (
	"github.com/guptap504/agentyard/internal/harness"
	"github.com/guptap504/agentyard/internal/testkit"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"
)

var home = testkit.Abs("/home/me")

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseMeshPlanExample(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", mustRead(t, "testdata/mesh.yaml"), home)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Names(); !reflect.DeepEqual(got, []string{"backend", "frontend", "infra", "lead", "trainer"}) {
		t.Errorf("names = %v", got)
	}
	fe := m.Project("frontend")
	if fe.Path != testkit.Abs("/home/me/code/frontend") || fe.Host != "" {
		t.Errorf("frontend = %+v", fe)
	}
	if !reflect.DeepEqual(fe.Overrides.Reads, some([]string{"backend"})) {
		t.Errorf("frontend reads = %+v", fe.Overrides.Reads)
	}
	tr := m.ProjectAt(Address{Name: "trainer", Host: "devbox"})
	if tr.Host != "devbox" || tr.Path != "~/code/ml" || tr.Address().String() != "trainer@devbox" {
		t.Errorf("trainer = %+v (remote paths stay as written)", tr)
	}
	if m.Project("infra").Overrides.ApprovalRequired != some(true) {
		t.Error("infra approval_required not set")
	}
	if m.Defaults.IdleTimeout != some(time.Duration(0)) || m.Defaults.Inbound != some("auto") {
		t.Errorf("defaults = %+v", m.Defaults)
	}
	if !m.Defaults.Auth.Set || len(m.Defaults.Auth.V) != 0 {
		t.Errorf("auth {} should be set and empty (reuse), got %+v", m.Defaults.Auth)
	}
	if m.Guardrails != DefaultGuardrails {
		t.Errorf("guardrails = %+v", m.Guardrails)
	}
	if got := m.PeersOf("lead"); !reflect.DeepEqual(got, []string{"frontend", "backend", "infra", "trainer@devbox"}) {
		t.Errorf("lead peers = %v", got)
	}
	if got := m.PeersOf("trainer@devbox"); !reflect.DeepEqual(got, []string{"backend"}) {
		t.Errorf("trainer peers = %v", got)
	}
	if m.Host("devbox").URL != "ssh://me@devbox" {
		t.Error("host devbox")
	}
}

func TestParseRepoSpecPlanExample(t *testing.T) {
	rs, err := ParseRepoSpec(".agentyard.yaml", mustRead(t, "testdata/spec.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	l := rs.Layer
	if l.Model != some("opus") || l.Permissions.V.Mode != PermSkip || l.Land != some("current") {
		t.Errorf("agent = %+v", l)
	}
	if !strings.HasPrefix(l.Instructions.V, "When another project asks") {
		t.Errorf("instructions = %q", l.Instructions.V)
	}
	if got := l.MCP.V["postgres"].Command; len(got) != 4 || got[2] != "@modelcontextprotocol/server-postgres" {
		t.Errorf("mcp postgres = %v", got)
	}
	if l.MCP.V["linear"].URL != "https://mcp.linear.app/mcp" {
		t.Errorf("mcp linear = %+v", l.MCP.V["linear"])
	}
	if l.CPUs != some(4) || l.Memory != some(4096) || l.HarnessVersion != some("2.1.351") || !reflect.DeepEqual(l.Init.V, []string{"apk add go postgresql-client"}) {
		t.Errorf("toolchain = %+v", l)
	}
	if !reflect.DeepEqual(l.Windows.V, []Window{{Name: "nvim", Command: []string{"nvim", "."}}, {Name: "shell", Command: []string{}}}) {
		t.Errorf("windows = %+v", l.Windows.V)
	}
	if l.Reads.Set || len(rs.Warnings) != 0 {
		t.Errorf("empty access.reads should be dropped silently: %+v %v", l.Reads, rs.Warnings)
	}
	if !l.Ports.Set || len(l.Ports.V) != 0 {
		t.Errorf("ports = %+v", l.Ports)
	}
}

func TestRepoSpecReadsIgnoredWithWarning(t *testing.T) {
	rs, err := ParseRepoSpec("s.yaml", []byte("access:\n  reads: [secrets]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if rs.Layer.Reads.Set {
		t.Error("a repo must not be able to set reads")
	}
	if len(rs.Warnings) != 1 || !strings.Contains(rs.Warnings[0], "access.reads is ignored") {
		t.Errorf("warnings = %v", rs.Warnings)
	}
}

func TestMeshErrors(t *testing.T) {
	cases := []struct {
		name, yaml string
		want       []string // substrings of the error, in any order
	}{
		{"syntax error has file:line", "projects:\n  a: { path: ~/a\n", []string{"mesh.yaml:1: did not find expected ',' or '}'"}},
		{"tab indentation", "projects:\n\ta: {}\n", []string{"mesh.yaml:2: found character that cannot start any token"}},
		{"unknown top key with typo hint", "version: 1\nprojets: {}\n", []string{`mesh.yaml:2:1: mesh: unknown key "projets" (did you mean "projects"?)`}},
		{"spec key at top level", "model: opus\n", []string{`mesh.yaml:1:1: mesh: unknown key "model": model goes under defaults: or a project's entry`}},
		{"unknown project key", "projects:\n  a: { path: ~/a, colour: red }\n", []string{`mesh.yaml:2:19: projects.a: unknown key "colour"`}},
		{"missing path", "projects:\n  a: { model: opus }\n", []string{"mesh.yaml:2:3: projects.a: missing path"}},
		{"relative path", "projects:\n  a: { path: code/a }\n", []string{`mesh.yaml:2:14: projects.a.path: "code/a": must be absolute or start with ~/`}},
		{"tilde user", "projects:\n  a: { path: ~bob/a }\n", []string{"only ~ and ~/… are expanded, not ~user"}},
		{"bad name", "projects:\n  Front_End: { path: /a }\n", []string{`mesh.yaml:2:3: projects.Front_End: "Front_End" is not a valid name`}},
		{"duplicate key", "projects:\n  a: { path: /a }\n  a: { path: /b }\n", []string{`mesh.yaml:3:3: projects: duplicate key "a" (first at line 2)`}},
		{"bad enum", "projects:\n  a: { path: /a, inbound: maybe }\n", []string{`mesh.yaml:2:27: projects.a.inbound: "maybe" is not one of auto, ask, queue`}},
		{"land enum", "projects:\n  a: { path: /a, land: main }\n", []string{`projects.a.land: "main" is not one of current, branch`}},
		{"ephemeral unknown key", "defaults:\n  ephemeral: { max_paralel: 2 }\n", []string{`defaults.ephemeral: unknown key "max_paralel" (did you mean "max_parallel"?)`}},
		{"ephemeral max_parallel", "defaults:\n  ephemeral: { max_parallel: 0 }\n", []string{"defaults.ephemeral.max_parallel"}},
		{"ephemeral base", "defaults:\n  ephemeral: { base: \"a..b\" }\n", []string{"defaults.ephemeral.base: \"a..b\" is not head or a git ref name"}},
		{"max_workers", "defaults:\n  max_workers: 0\n", []string{"defaults.max_workers"}},
		{"bad idle timeout", "defaults:\n  idle_timeout: soon\n", []string{`defaults.idle_timeout: "soon" is not off or a positive duration like 30m`}},
		{"bool expected", "projects:\n  a: { path: /a, approval_required: yes }\n", []string{`projects.a.approval_required: expected true or false, got "yes"`}},
		{"int expected", "projects:\n  a: { path: /a, cpus: four }\n", []string{`projects.a.cpus: expected a whole number, got "four"`}},
		{"int minimum", "projects:\n  a: { path: /a, memory: 64 }\n", []string{"projects.a.memory: must be at least 256, got 64"}},
		{"unknown host", "projects:\n  a: { path: /a, host: devbox }\n", []string{`mesh.yaml:2:24: projects.a.host: unknown host "devbox" (define it under hosts:)`}},
		{"host url", "hosts:\n  devbox: me@devbox\n", []string{`hosts.devbox: "me@devbox" is not an ssh:// URL`}},
		{"host local reserved", "hosts:\n  local: ssh://x\n", []string{`hosts.local: "local" is reserved`}},
		{"version", "version: 2\n", []string{"mesh.yaml:1:10: version: 2 is not supported (expected 1)"}},
		{"peer unknown", "projects:\n  a: { path: /a }\npeers:\n  a: [b]\n", []string{`mesh.yaml:4:7: peers.a[0]: unknown agent "b"`}},
		{"peer self", "projects:\n  a: { path: /a }\npeers:\n  a: [a]\n", []string{"peers.a[0]: an agent can't be its own peer"}},
		{"remote peer needs @host", "hosts: { d: ssh://d }\nprojects:\n  a: { path: /a }\n  t: { path: /t, host: d }\npeers:\n  a: [t]\n", []string{`peers.a[0]: "t": t is on host d: write t@d`}},
		{"local peer with @host", "hosts: { d: ssh://d }\nprojects:\n  a: { path: /a }\n  b: { path: /b }\npeers:\n  a: [b@d]\n", []string{`peers.a[0]: "b@d" is a local project: write b`}},
		{"orchestrator in peers", "projects:\n  a: { path: /a }\norchestrator:\n  lead: { coordinates: [a] }\npeers:\n  lead: [a]\n", []string{"peers.lead: an orchestrator's peers are its coordinates list"}},
		{"reads unknown", "projects:\n  a: { path: /a, reads: [zz] }\n", []string{`mesh.yaml:2:26: projects.a.reads[0]: unknown agent "zz"`}},
		{"reads self", "projects:\n  a: { path: /a, reads: [a] }\n", []string{"projects.a.reads[0]: a project can't read itself"}},
		{"reads remote", "hosts: { d: ssh://d }\nprojects:\n  a: { path: /a, reads: [t@d] }\n  t: { path: /t, host: d }\n", []string{"projects.a.reads[0]: read-only mounts work only between projects on the same host"}},
		{"reads in defaults", "defaults:\n  reads: [a]\n", []string{`defaults: unknown key "reads": reads is per project`}},
		{"orchestrator bad coordinate", "projects:\n  a: { path: /a }\norchestrator:\n  lead: { coordinates: [a, nope] }\n", []string{`orchestrator.lead.coordinates[1]: unknown agent "nope"`}},
		{"orchestrator reads", "projects:\n  a: { path: /a }\norchestrator:\n  lead: { coordinates: [a], reads: [a] }\n", []string{`orchestrator.lead: unknown key "reads": an orchestrator reads the projects in its coordinates list`}},
		{"name clash", "projects:\n  a: { path: /a }\norchestrator:\n  a: { coordinates: [a] }\n", []string{`orchestrator.a: the name "a" is already used by another agent`}},
		{"auth inline key refused", "defaults:\n  auth: { claude: { api_key: sk-ant-api03-abcdefghijklmnop } }\n", []string{`defaults.auth.claude.api_key: "sk-a…" is not a secret reference`}},
		{"auth unknown scheme", "defaults:\n  auth: { claude: { api_key: vault:x } }\n", []string{`unknown secret scheme "vault"`}},
		{"auth unknown harness", "defaults:\n  auth: { claud: { api_key: env:X } }\n", []string{`defaults.auth: unknown key "claud" (did you mean "claude"?)`}},
		{"auth empty harness entry", "defaults:\n  auth: { claude: {} }\n", []string{"defaults.auth.claude: expected {api_key: keychain:<service>} or {mode: reuse|login|forward}"}},
		{"permissions bad", "defaults:\n  permissions: yolo\n", []string{`defaults.permissions: "yolo" is not one of skip, auto, default`}},
		{"permissions empty allow", "defaults:\n  permissions: { allow: [] }\n", []string{"defaults.permissions.allow: needs at least one rule"}},
		{"egress url", "defaults:\n  egress: [https://github.com]\n", []string{`defaults.egress[0]: "https://github.com" is not a host name`}},
		{"egress_remove in defaults", "defaults:\n  egress_remove: [a.com]\n", []string{`defaults: unknown key "egress_remove": egress_remove is per project`}},
		{"egress_remove url", "projects:\n  a: { path: /a, egress_remove: [\"http://x\"] }\n", []string{`projects.a.egress_remove[0]: "http://x" is not a host name`}},
		{"ports bad", "projects:\n  a: { path: /a, ports: [\"80:99999\"] }\n", []string{`projects.a.ports[0]: "80:99999" is not a port`}},
		{"mcp needs one", "defaults:\n  mcp: { x: {} }\n", []string{"defaults.mcp.x: needs command or url"}},
		{"mcp both", "defaults:\n  mcp: { x: { command: [a], url: \"https://x\" } }\n", []string{"defaults.mcp.x: has both command and url"}},
		{"mcp reserved", "defaults:\n  mcp: { agentyard: { command: [a] } }\n", []string{"the name agentyard is reserved"}},
		{"window agent reserved", "defaults:\n  windows: { agent: [x] }\n", []string{"the window name agent is reserved"}},
		{"rex mode", "defaults:\n  rex: guest\n", []string{`defaults.rex: "guest" is not one of host, vm`}},
		{"tabs mode", "projects:\n  a: { path: /a, tabs: mac }\n", []string{`projects.a.tabs: "mac" is not one of vm, host`}},
		{"guardrails unknown", "defaults:\n  guardrails: { max_hop: 3 }\n", []string{`defaults.guardrails: unknown key "max_hop" (did you mean "max_hops"?)`}},
		{"several errors at once", "projects:\n  a: { path: rel }\n  b: { path: /b, lifecycle: forever }\n", []string{"projects.a.path", "projects.b.lifecycle"}},
		{"wrong shape", "projects: [a, b]\n", []string{"mesh.yaml:1:11: projects: expected a mapping, got a list"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseMesh("mesh.yaml", []byte(tc.yaml), home)
			if err == nil {
				t.Fatalf("no error for:\n%s", tc.yaml)
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error\n  %v\ndoesn't contain\n  %s", err, w)
				}
			}
		})
	}
}

func TestRepoSpecErrors(t *testing.T) {
	cases := []struct {
		name, yaml, want string
	}{
		{"peers refused", "peers:\n  backend: [infra]\n", `.agentyard.yaml:1:1: spec: unknown key "peers": peers come only from your own mesh.yaml, so a cloned repo can't grant itself access`},
		{"auth refused", "auth: { claude: { api_key: env:K } }\n", `spec: unknown key "auth": auth comes only from your own mesh.yaml`},
		{"policy key in agent", "agent:\n  inbound: auto\n", `.agentyard.yaml:2:3: agent: unknown key "inbound": inbound is personal policy`},
		{"key in wrong section", "agent:\n  image: x\n", `agent: unknown key "image": image belongs under toolchain:, not agent:`},
		{"windows in a section", "access:\n  windows: {}\n", `access: unknown key "windows": windows is a top-level key`},
		{"typo", "agent:\n  modle: opus\n", `agent: unknown key "modle" (did you mean "model"?)`},
		{"unknown section", "agnet: {}\n", `spec: unknown key "agnet" (did you mean "agent"?)`},
		{"bad harness", "agent: { harness: gpt }\n", `agent.harness: "gpt" is not a harness agentyard has an adapter for (` + strings.Join(harness.Names(), ", ") + ")"},
		{"session enum", "agent: { session: forever }\n", `agent.session: "forever" is not one of resume, fresh`},
		{"init not a list", "toolchain: { init: apk add go }\n", `toolchain.init: expected a list, got a scalar`},
		{"cpus moved to resources", "toolchain: { cpus: 2 }\n", `toolchain: unknown key "cpus": cpus belongs under resources:, not toolchain:`},
		{"egress_remove refused", "access: { egress_remove: [github.com] }\n", `access: unknown key "egress_remove": egress_remove is personal policy: set it in your own mesh.yaml's entry`},
		{"mcp unknown key", "agent:\n  mcp:\n    pg: { cmd: [x] }\n", `.agentyard.yaml:3:11: agent.mcp.pg: unknown key "cmd"`},
		{"mcp bad url", "agent:\n  mcp:\n    x: { url: ftp://x }\n", `agent.mcp.x.url: "ftp://x" is not an http(s) URL`},
		{"window shape", "windows:\n  nvim: nvim\n", `windows.nvim: expected a command list like [nvim, .], {} for a shell, or { host: true, cmd: [...] }`},
		{"window unknown key", "windows:\n  mac: { hots: true }\n", `windows.mac: unknown key "hots" (did you mean "host"?)`},
		{"window host not a bool", "windows:\n  mac: { host: yes please }\n", `windows.mac.host`},
		{"rex is personal", "rex: vm\n", `spec: unknown key "rex"`},
		{"tabs is personal", "agent: { tabs: host }\n", `tabs is personal policy`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRepoSpec(".agentyard.yaml", []byte(tc.yaml))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got  %v\nwant %s", err, tc.want)
			}
		})
	}
}

func TestEmptyFiles(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", nil, home)
	if err != nil || len(m.Projects) != 0 || m.Version != 1 {
		t.Errorf("empty mesh: %+v %v", m, err)
	}
	rs, err := ParseRepoSpec("s", []byte("# just a comment\n"))
	if err != nil || rs.Layer.Model.Set {
		t.Errorf("empty spec: %+v %v", rs, err)
	}
	m, err = LoadMesh(t.TempDir()+"/missing.yaml", home)
	if err != nil || len(m.Projects) != 0 {
		t.Errorf("missing mesh file should be an empty mesh: %v", err)
	}
}

func TestAnchorsAndAliases(t *testing.T) {
	y := "defaults:\n  egress: &hosts [a.com, b.com]\nprojects:\n  x: { path: /x, egress: *hosts }\n"
	m, err := ParseMesh("mesh.yaml", []byte(y), home)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Project("x").Overrides.Egress.V; !reflect.DeepEqual(got, []string{"a.com", "b.com"}) {
		t.Errorf("alias egress = %v", got)
	}
}

func TestAuthRefs(t *testing.T) {
	y := "defaults:\n  auth: {}\nprojects:\n  a: { path: /a, auth: { claude: { api_key: keychain:anthropic } } }\n  b: { path: /b, auth: { agy: { api_key: \"env:GEMINI_KEY\" } } }\n"
	m, err := ParseMesh("mesh.yaml", []byte(y), home)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Project("a").Overrides.Auth.V["claude"].APIKey; got != (SecretRef{Scheme: "keychain", Name: "anthropic"}) {
		t.Errorf("a auth = %+v", got)
	}
	if got := m.Project("b").Overrides.Auth.V["agy"].APIKey.String(); got != "env:GEMINI_KEY" {
		t.Errorf("b auth = %v", got)
	}
}

func TestPathsAndAddresses(t *testing.T) {
	for _, tc := range []struct{ in, want, err string }{
		{"~", testkit.Abs("/home/me"), ""},
		{"~/code/x/", testkit.Abs("/home/me/code/x"), ""},
		{testkit.Abs("/abs/../x"), testkit.Abs("/x"), ""},
		{"rel", "", "must be absolute"},
		{"~bob", "", "not ~user"},
	} {
		got, err := ExpandPath(tc.in, home)
		if got != tc.want || (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("ExpandPath(%q) = %q, %v", tc.in, got, err)
		}
	}
	if runtime.GOOS == "windows" {
		for p, want := range map[string]string{`C:/Users/Me/code/x`: "~/code/x", `c:\users\me`: "~", `C:/Users/Meow/x`: `C:/Users/Meow/x`} {
			if got := AbbrevPath(p, `C:\Users\Me`); got != want {
				t.Errorf("%s is %s, not %s", p, got, want)
			}
		}
	}
	if AbbrevPath(testkit.Abs("/home/me/code/x"), home) != "~/code/x" || AbbrevPath(testkit.Abs("/home/meow"), home) != testkit.Abs("/home/meow") || AbbrevPath(home, home) != "~" {
		t.Error("AbbrevPath")
	}
	for _, tc := range []struct{ in, name, host, err string }{
		{"backend", "backend", "", ""},
		{"trainer@devbox", "trainer", "devbox", ""},
		{"x@local", "x", "", ""},
		{"@devbox", "", "", "not a valid name"},
		{"a@B", "", "", "host"},
	} {
		a, err := ParseAddress(tc.in)
		if a.Name != tc.name || a.Host != tc.host || (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
			t.Errorf("ParseAddress(%q) = %+v, %v", tc.in, a, err)
		}
	}
	for in, want := range map[string]string{"My Project": "my-project", "api_v2": "api-v2", "--x--": "x", "ÄÖ": ""} {
		if got := SanitizeName(in); got != want {
			t.Errorf("SanitizeName(%q) = %q, want %q", in, got, want)
		}
	}
	if Dir(func(string) string { return "" }, home) != testkit.Abs("/home/me/.agentyard") || Dir(func(string) string { return testkit.Abs("/t") }, home) != testkit.Abs("/t") {
		t.Error("Dir / AGENTYARD_HOME")
	}
}

func TestWindowsHostAndRexKeys(t *testing.T) {
	rs, err := ParseRepoSpec(".agentyard.yaml", []byte("windows:\n  nvim: [nvim, .]\n  shell: {}\n  mac: { host: true }\n  logs: { host: true, cmd: [tail, -f, log.txt] }\n  top: { cmd: [htop] }\n  bare:\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Window{
		{Name: "bare", Command: []string{}},
		{Name: "logs", Command: []string{"tail", "-f", "log.txt"}, Host: true},
		{Name: "mac", Command: []string{}, Host: true},
		{Name: "nvim", Command: []string{"nvim", "."}},
		{Name: "shell", Command: []string{}},
		{Name: "top", Command: []string{"htop"}},
	}
	got := append([]Window(nil), rs.Layer.Windows.V...)
	sort.Slice(got, func(i, j int) bool { return got[i].Name < got[j].Name })
	if !reflect.DeepEqual(got, want) {
		t.Errorf("windows =\n %+v\nwant\n %+v", got, want)
	}

	m, err := ParseMesh("mesh.yaml", []byte("defaults:\n  rex: vm\nprojects:\n  a: { path: /a, tabs: host, rex: host }\n  b: { path: /b }\n"), home)
	if err != nil {
		t.Fatal(err)
	}
	if m.Defaults.Rex != some(RexVM) || m.Defaults.Tabs.Set {
		t.Errorf("defaults rex/tabs = %+v %+v", m.Defaults.Rex, m.Defaults.Tabs)
	}
	a := m.Project("a")
	if a.Overrides.Tabs != some(TabsHost) || a.Overrides.Rex != some(RexHost) {
		t.Errorf("a = %+v %+v", a.Overrides.Rex, a.Overrides.Tabs)
	}
	if b := m.Project("b"); b.Overrides.Rex.Set || b.Overrides.Tabs.Set {
		t.Errorf("b sets rex/tabs: %+v", b.Overrides)
	}
}

func TestMounts(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte("projects:\n  a:\n    path: /a\n    mounts:\n      - { path: ~/data, at: /data/ }\n      - { path: /srv/x, at: /home/agent/x, writable: true }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	want := []Mount{{Path: "~/data", At: "/data"}, {Path: "/srv/x", At: "/home/agent/x", Writable: true}}
	if got := m.Project("a").Overrides.Mounts; !got.Set || !reflect.DeepEqual(got.V, want) {
		t.Errorf("mounts = %+v", got)
	}
	for _, tc := range []struct{ yaml, want string }{
		{"[{ path: ~/d, at: data }]", "must be an absolute path"},
		{"[{ path: ~/d, at: /workspace }]", "/workspace is the sandbox's own"},
		{"[{ path: ~/d, at: /workspace/x }]", "inside /workspace"},
		{"[{ path: ~/d, at: /usr }]", "/usr is the sandbox's own"},
		{"[{ path: ~/d, at: /opt/agentyard/x }]", "inside /opt/agentyard"},
		{"[{ path: ~/d, at: /home/agent/../x }]", "can't contain"},
		{"[{ path: ~/d, at: /pe }, { path: ~/e, at: /pe }]", "two folders are mounted at /pe"},
		{"[{ path: ~/d }]", "needs both path"},
		{"[{ path: ~/d, at: /d, mode: rw }]", `unknown key "mode"`},
		{"~/d:/d", "expected a list"},
	} {
		_, err := ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: /a, mounts: "+tc.yaml+" }\n"), "/home/me")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.yaml, err, tc.want)
		}
	}
	// Only a mesh.yaml entry: not defaults, never a repo.
	if _, err := ParseMesh("mesh.yaml", []byte("defaults:\n  mounts: [{ path: ~/d, at: /d }]\n"), "/home/me"); err == nil {
		t.Error("defaults may not mount folders into every agent")
	}
	if rs, err := ParseRepoSpec("s.yaml", []byte("access:\n  mounts: [{ path: ~/.ssh, at: /keys }]\n")); err == nil && rs.Layer.Mounts.Set {
		t.Error("a repo must not be able to mount host folders")
	}
}

func TestSSH(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte("projects:\n  a:\n    path: /a\n    ssh:\n      keys: [SHA256:+DiY3wvvV6TuJJhbpZisF/zLDA0zPMSvHdkr4UvCOqU]\n      hosts: [github.com]\n  b: { path: /b, ssh: null }\n"), "/home/me")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Project("a").Overrides.SSH; !got.Set || !got.V.On() || got.V.Hosts[0] != "github.com" {
		t.Errorf("ssh = %+v", got)
	}
	if got := m.Project("b").Overrides.SSH; !got.Set || got.V.On() {
		t.Errorf("ssh: null = %+v", got)
	}
	for _, tc := range []struct{ yaml, want string }{
		{"{ keys: [id_ed25519], hosts: [github.com] }", "is not a key fingerprint"},
		{"{ keys: [SHA256:abcdefghijklmnopqrstu] }", "which servers it may log in to"},
		{"{ keys: [SHA256:abcdefghijklmnopqrstu], hosts: [git@github.com] }", "is not a host name"},
		{"{ key: [SHA256:abcdefghijklmnopqrstu] }", `unknown key "key"`},
	} {
		_, err := ParseMesh("mesh.yaml", []byte("projects:\n  a: { path: /a, ssh: "+tc.yaml+" }\n"), "/home/me")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", tc.yaml, err, tc.want)
		}
	}
	if _, err := ParseMesh("mesh.yaml", []byte("defaults:\n  ssh: { keys: [SHA256:abcdefghijklmnopqrstu], hosts: [github.com] }\n"), "/home/me"); err == nil {
		t.Error("defaults may not give every agent SSH keys")
	}
	if rs, err := ParseRepoSpec("s.yaml", []byte("access:\n  ssh: { keys: [SHA256:abcdefghijklmnopqrstu], hosts: [github.com] }\n")); err == nil && rs.Layer.SSH.Set {
		t.Error("a repo must not be able to use the user's SSH keys")
	}
}

// defaults.forward_ports is auto unless it says ask, and the app writes it.
func TestForwardPorts(t *testing.T) {
	m, err := ParseMesh("mesh.yaml", []byte("version: 1\n"), "/home/me")
	if err != nil || !m.AutoForward() {
		t.Fatalf("default: %v %v", m.AutoForward(), err)
	}
	if _, err := ParseMesh("mesh.yaml", []byte("version: 1\ndefaults: { forward_ports: always }\n"), "/home/me"); err == nil {
		t.Fatal("forward_ports: always was taken")
	}
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("version: 1\n# mine\ndefaults:\n  max_workers: 2\n"), 0o600)
	if err := SetForwardPorts(path, "/home/me", ForwardAsk); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	m, err = ParseMesh("mesh.yaml", b, "/home/me")
	if err != nil || m.AutoForward() || m.MaxWorkers != 2 || !strings.Contains(string(b), "# mine") {
		t.Fatalf("after ask:\n%s\n%v", b, err)
	}
	if err := SetForwardPorts(path, "/home/me", "sometimes"); err == nil {
		t.Fatal("a bad mode was written")
	}
}

// defaults.isolation is written and taken out again, and the rest stays.
func TestSetDefaultIsolation(t *testing.T) {
	for _, text := range []string{"version: 1\n", "version: 1\n# mine\ndefaults:\n  max_workers: 2 # two\n  isolation: vm\n"} {
		path := filepath.Join(t.TempDir(), "mesh.yaml")
		os.WriteFile(path, []byte(text), 0o600)
		for _, want := range []string{"", IsolationNone, IsolationGVisor, ""} {
			if err := SetDefaultIsolation(path, "/home/me", want); err != nil {
				t.Fatal(err)
			}
			b, _ := os.ReadFile(path)
			m, err := ParseMesh("mesh.yaml", b, "/home/me")
			if err != nil || m.Defaults.Isolation.V != want || strings.Contains(text, "two") && !strings.Contains(string(b), "max_workers: 2 # two") {
				t.Fatalf("after %q:\n%s\n%v", want, b, err)
			}
		}
		if err := SetDefaultIsolation(path, "/home/me", "jail"); err == nil {
			t.Fatal("a bad isolation was written")
		}
	}
}
