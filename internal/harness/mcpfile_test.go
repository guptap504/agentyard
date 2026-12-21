package harness_test

import (
	"reflect"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
	_ "github.com/guptap504/agentyard/internal/harness/all"
)

func TestParseMCPServers(t *testing.T) {
	got, err := harness.ParseMCPServers([]byte(`{
  "mcpServers": {
    "pw": {"command": "npx", "args": ["-y", "@playwright/mcp"], "env": {"A": "1"}},
    "bare": {"command": "node"},
    "web": {"type": "http", "url": "https://a.example/mcp"},
    "agy": {"serverUrl": "https://b.example/mcp"}
  },
  "other": 1
}`), "serverUrl", "url")
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.MCPServer{
		{Name: "agy", URL: "https://b.example/mcp"},
		{Name: "bare", Command: []string{"node"}},
		{Name: "pw", Command: []string{"npx", "-y", "@playwright/mcp"}, Env: map[string]string{"A": "1"}},
		{Name: "web", URL: "https://a.example/mcp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v\nwant %+v", got, want)
	}
	if got, err := harness.ParseMCPServers([]byte(`{}`)); err != nil || len(got) != 0 {
		t.Errorf("no mcpServers: %v, %v", got, err)
	}
	if _, err := harness.ParseMCPServers([]byte(`{"mcpServers": [`)); err == nil {
		t.Error("broken JSON parsed")
	}
}

// Every adapter's project MCP files are relative, slash-separated paths
// with a parser.
func TestProjectMCPFiles(t *testing.T) {
	for _, a := range harness.All() {
		for _, f := range a.Context().ProjectMCP {
			if f.Rel == "" || f.Rel[0] == '/' || f.Parse == nil {
				t.Errorf("%s: project MCP file %+v", a.Info().Name, f)
			}
		}
	}
}
