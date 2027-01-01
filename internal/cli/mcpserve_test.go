package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// agentyard mcp lists the management tools, marks the destructive ones,
// and runs them on the user's own mesh, with no daemon: status reads
// it, link and set_settings change mesh.yaml as the app would.
func TestHostMCP(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	ctx := context.Background()
	ct, srv := mcp.NewInMemoryTransports()
	if _, err := newHostMCP(newUIBackend(f.env), "test").Connect(ctx, srv, nil); err != nil {
		t.Fatal(err)
	}
	sess, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	tools, err := sess.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]*mcp.Tool{}
	for _, tl := range tools.Tools {
		byName[tl.Name] = tl
	}
	for _, n := range []string{"agentyard_status", "agentyard_start", "agentyard_stop", "agentyard_send_task", "agentyard_get_task", "agentyard_add_agent", "agentyard_remove_agent", "agentyard_set_settings", "agentyard_link", "agentyard_read_tab", "agentyard_open_tab", "agentyard_close_tab"} {
		if byName[n] == nil {
			t.Errorf("no %s", n)
		}
	}
	for n, tl := range byName {
		destructive := tl.Annotations.DestructiveHint != nil && *tl.Annotations.DestructiveHint
		if want := slices.Contains([]string{"agentyard_stop", "agentyard_restart", "agentyard_remove_agent", "agentyard_close_tab", "agentyard_remove_machine", "agentyard_cancel_tasks", "agentyard_unschedule"}, n); destructive != want {
			t.Errorf("%s destructive = %v", n, destructive)
		}
	}

	call := func(name string, args map[string]any) (string, bool) {
		t.Helper()
		res, err := sess.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return res.Content[0].(*mcp.TextContent).Text, res.IsError
	}
	text, isErr := call("agentyard_status", nil)
	var st struct {
		Agents []struct {
			Address string `json:"address"`
			Kind    string `json:"kind"`
		} `json:"agents"`
		Daemon bool `json:"daemon_running"`
	}
	if err := json.Unmarshal([]byte(text), &st); err != nil || isErr {
		t.Fatalf("status: %v %s", err, text)
	}
	var addrs []string
	for _, a := range st.Agents {
		addrs = append(addrs, a.Address)
	}
	if !slices.Contains(addrs, "backend") || !slices.Contains(addrs, "frontend") || st.Daemon {
		t.Errorf("status = %s", text)
	}

	if text, isErr := call("agentyard_link", map[string]any{"from": "backend", "to": "infra", "one_way": true}); isErr {
		t.Fatalf("link: %s", text)
	}
	m, err := f.env.loadMesh()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(m.PeersOf("backend"), "infra") {
		t.Errorf("backend's peers = %v", m.PeersOf("backend"))
	}
	if text, isErr := call("agentyard_set_settings", map[string]any{"agent": "infra", "settings": map[string]any{"description": "Terraform for everything"}}); isErr {
		t.Fatalf("set_settings: %s", text)
	}
	if text, _ := call("agentyard_get_settings", map[string]any{"agent": "infra"}); !strings.Contains(text, "Terraform for everything") {
		t.Errorf("settings = %s", text)
	}
	if text, isErr := call("agentyard_start", map[string]any{}); !isErr || !strings.Contains(text, "name the agent") {
		t.Errorf("start with no agent: %v %s", isErr, text)
	}
}

// A client whose first bytes are a byte order mark, as a program started by
// Windows PowerShell gets them, is answered like any other.
func TestMCPInputWithAByteOrderMark(t *testing.T) {
	for _, first := range []string{"\ufeff", ""} {
		f := newFixture(t)
		in, client := io.Pipe()
		answers, out := io.Pipe()
		f.env.Stdin, f.env.Stdout = in, out
		done := make(chan int, 1)
		go func() {
			code := runMCP(context.Background(), nil, f.env)
			out.Close()
			done <- code
		}()
		go io.WriteString(client, first+`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`+"\n")
		line, err := bufio.NewReader(answers).ReadString('\n')
		if err != nil || !strings.Contains(line, `"serverInfo"`) {
			t.Errorf("after %q: %q, %v", first, line, err)
		}
		client.Close()
		if code := <-done; code != exitOK {
			t.Errorf("after %q it ended with %d: %s", first, code, f.err.String())
		}
	}
}
