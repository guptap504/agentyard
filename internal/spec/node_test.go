package spec

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/detect"
	toollayer "github.com/guptap504/agentyard/internal/layer"
	"github.com/guptap504/agentyard/internal/testpath"
)

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const npxMCP = `{"mcpServers": {"pw": {"command": "npx", "args": ["-y", "@playwright/mcp"]}, "remote": {"type": "http", "url": "https://x.example/mcp"}}}`

// An MCP server that starts with npx gets the node layer, from the spec's
// list or the project's own MCP file (the one its harness reads), unless
// a node layer or mcp_packages brings Node already. The template doesn't
// change.
func TestNodeForNpxMCPServers(t *testing.T) {
	mesh := `
projects:
  plain: { path: $ROOT/plain }
  spec: { path: $ROOT/spec }
  repo: { path: $ROOT/repo }
  other: { path: $ROOT/other, harness: agy }
  agyrepo: { path: $ROOT/agyrepo, harness: agy }
  layer: { path: $ROOT/layer, layers: [node@24.24.0] }
  pkgs: { path: $ROOT/pkgs }
  host: { path: $ROOT/host, isolation: none }
  npm: { path: $ROOT/npm, egress: [registry.npmjs.org] }
  bare: { path: $ROOT/bare }
`
	m, root := setup(t, mesh, map[string]string{
		"plain":   "",
		"spec":    "agent:\n  mcp:\n    ctx: { command: [npx, -y, \"@upstash/context7-mcp\"] }\n    local: { command: [./bin/mcp] }\n",
		"repo":    "",
		"other":   "",
		"agyrepo": "",
		"layer":   "",
		"pkgs":    "toolchain: { mcp_packages: [\"@playwright/mcp\"] }\n",
		"host":    "",
		"npm":     "agent:\n  mcp:\n    x: { command: [/usr/bin/npm, exec, \"@x/y\"] }\n",
		"bare":    "agent:\n  mcp:\n    srv: { command: [node, server.js] }\n",
	})
	for _, p := range []string{"repo", "other", "layer", "pkgs", "host"} {
		writeFile(t, filepath.Join(root, p, ".mcp.json"), npxMCP)
	}
	writeFile(t, filepath.Join(root, "agyrepo", ".agents", "mcp_config.json"), npxMCP)

	auto := "node@" + detect.NodeLatest[detect.NodeDefault]
	plain := mustResolve(t, m, "plain")
	for _, tc := range []struct {
		name, want string
		src        Source
		warn       bool // npx without the registry in egress
	}{
		{"plain", "", "", false},
		{"spec", "the MCP server ctx starts with npx", FromRepo, true},
		{"repo", "the MCP server pw (.mcp.json) starts with npx", FromRepo, true},
		{"other", "", "", false}, // agy doesn't read .mcp.json
		{"agyrepo", "the MCP server pw (.agents/mcp_config.json) starts with npx", FromRepo, true},
		{"layer", "", "", true},
		{"pkgs", "", "", false},
		{"host", "", "", false},
		{"npm", "the MCP server x starts with npm exec", FromRepo, false},
		{"bare", "the MCP server srv starts with node", FromRepo, false},
	} {
		s := mustResolve(t, m, tc.name)
		if s.Toolchain.Node != tc.want {
			t.Errorf("%s: node = %q, want %q", tc.name, s.Toolchain.Node, tc.want)
		}
		if s.Sources["node"] != tc.src {
			t.Errorf("%s: node source = %q, want %q", tc.name, s.Sources["node"], tc.src)
		}
		if got := hasWarning(s, "npx fetches packages from registry.npmjs.org at start: add it to egress"); got != tc.warn {
			t.Errorf("%s: registry warning %v, want %v: %q", tc.name, got, tc.warn, s.Warnings)
		}
		ls, err := s.ToolLayers()
		if err != nil {
			t.Fatal(err)
		}
		var refs []string
		for _, l := range ls {
			r := l.Ref()
			if l.After {
				r += " (after)"
			}
			refs = append(refs, r)
		}
		var want []string
		switch {
		case tc.want != "":
			want = []string{auto + " (after)"}
		case tc.name == "layer":
			want = []string{"node@24.24.0"}
		}
		if s.HarnessLayered() {
			want = append([]string{s.Harness + "@" + s.Toolchain.HarnessVersion}, want...)
		}
		if strings.Join(refs, ",") != strings.Join(want, ",") {
			t.Errorf("%s: layers %q, want %q", tc.name, refs, want)
		}
		script, err := s.InitScript()
		if err != nil {
			t.Fatal(err)
		}
		if gets := strings.Contains(script, " nodejs npm"); gets != (tc.name == "pkgs") {
			t.Errorf("%s: init.sh installs nodejs npm: %v", tc.name, gets)
		}
	}
	// The template is the plain one's: the layer is mounted at create.
	if a, b := mustResolve(t, m, "spec").TemplateHash(), plain.TemplateHash(); a != b {
		t.Errorf("an agent with the node layer has template %s, plain %s", a, b)
	}

	// The agent follows the repo's file: no npx server left, no layer.
	writeFile(t, filepath.Join(root, "repo", ".mcp.json"), `{"mcpServers": {"py": {"command": "uvx", "args": ["mcp-server-fetch"]}}}`)
	if s := mustResolve(t, m, "repo"); s.Toolchain.Node != "" || s.Toolchain.NodeLayer != "" {
		t.Errorf("after the repo dropped npx: node %q, layer %q", s.Toolchain.Node, s.Toolchain.NodeLayer)
	}

	// A broken project file is a warning, and gives no Node.
	writeFile(t, filepath.Join(root, "repo", ".mcp.json"), `{"mcpServers": `)
	if s := mustResolve(t, m, "repo"); s.Toolchain.Node != "" || !hasWarning(s, "couldn't read the project's .mcp.json") {
		t.Errorf("broken .mcp.json: node %q, warnings %q", s.Toolchain.Node, s.Warnings)
	}
}

// The added node layer goes on the PATH after the image's folders, so a
// dev container image's own node wins, in login shells too; a listed
// layer still comes first. Its fill is a listed node layer's (the same
// folder, from nodejs.org).
func TestNodeLayerGoesLast(t *testing.T) {
	m, root := setup(t, "projects:\n  a: { path: $ROOT/a, layers: [go@1.27.5] }\n", map[string]string{"a": ""})
	writeFile(t, filepath.Join(root, "a", ".mcp.json"), npxMCP)
	s := mustResolve(t, m, "a")
	p, err := PlanSpawn(s, Env{Dir: testpath.Abs("/sm")})
	if err != nil {
		t.Fatal(err)
	}
	var goL, nodeL LayerPlan
	for _, l := range p.Template.Layers {
		switch l.Layer.Name {
		case "go":
			goL = l
		case "node":
			nodeL = l
		}
	}
	if nodeL.Key == "" || !nodeL.Layer.After {
		t.Fatalf("no added node layer: %+v", p.Template.Layers)
	}
	create := testpath.Unix(ShellJoin(p.Instance.Recreate[1].Argv))
	for _, want := range []string{
		"-v /sm/layers:/opt/layers:ro",
		":/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin:" + nodeL.Layer.Guest() + "/bin ",
		"-e AGENTYARD_PATH_AFTER=" + nodeL.Layer.Guest() + "/bin",
	} {
		if !strings.Contains(create, testpath.Unix(want)) {
			t.Errorf("create missing %q:\n%s", want, create)
		}
	}
	if !strings.Contains(create, "-e AGENTYARD_PATH=") || strings.Contains(create, "AGENTYARD_PATH="+nodeL.Layer.Guest()) || !strings.Contains(create, goL.Layer.Guest()+"/bin") {
		t.Errorf("listed layers aren't first:\n%s", create)
	}
	if strings.Contains(create, "NPM_CONFIG_PREFIX") {
		t.Errorf("the added layer's env is set:\n%s", create)
	}
	if fill := ShellJoin(nodeL.Cmds[0].Argv); !strings.Contains(fill, "--allow-host nodejs.org") {
		t.Errorf("node's fill VM can't reach nodejs.org: %s", fill)
	}
	listed, err := toollayer.Resolve([]string{"node@" + detect.NodeLatest[detect.NodeDefault]}, toollayer.GuestArch())
	if err != nil || listed[0].Key() != nodeL.Key {
		t.Errorf("added layer %s isn't the listed layer's folder %v (%v)", nodeL.Key, listed, err)
	}
	if !strings.Contains(toollayer.ProfileHook, `PATH="$PATH:$AGENTYARD_PATH_AFTER"`) {
		t.Error("the profile hook drops the added layer from login shells")
	}
}

func hasWarning(s *Spec, sub string) bool {
	for _, w := range s.Warnings {
		if strings.Contains(w, sub) {
			return true
		}
	}
	return false
}

func TestNeedsNode(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want bool
	}{
		{[]string{"npx", "-y", "x"}, true},
		{[]string{"/usr/local/bin/npx"}, true},
		{[]string{"npm", "exec", "x"}, true},
		{[]string{"node", "server.js"}, true},
		{[]string{"npx.cmd"}, true},
		{[]string{"uvx", "x"}, false},
		{[]string{"python3", "-m", "x"}, false},
		{[]string{"nodemon"}, false},
		{nil, false},
	} {
		if got := NeedsNode(tc.argv); got != tc.want {
			t.Errorf("NeedsNode(%q) = %v, want %v", tc.argv, got, tc.want)
		}
	}
}
