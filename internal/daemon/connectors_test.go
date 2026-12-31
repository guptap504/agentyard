package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
)

// An MCP server is added by its address, and its tools are there at once.
func TestConnectorServer(t *testing.T) {
	m := mcp.NewServer(&mcp.Implementation{Name: "notes", Version: "1"}, nil)
	m.AddTool(&mcp.Tool{Name: "add", Description: "Adds one", InputSchema: json.RawMessage(`{"type":"object"}`)},
		func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{}, nil
		})
	srv := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return m }, &mcp.StreamableHTTPOptions{Stateless: true}))
	t.Cleanup(srv.Close)
	at := srv.URL
	if live := os.Getenv("AGENTYARD_LIVE_MCP"); live != "" {
		at = live
	}
	d := portsDaemon(t, "projects: {}\n", fake.NewVM())
	do := func(p control.ConnectorsParams) control.ConnectorsAnswer {
		t.Helper()
		a, err := d.Connectors(t.Context(), p)
		if err != nil {
			t.Fatalf("%s: %v", p.Action, err)
		}
		return a
	}
	a := do(control.ConnectorsParams{Action: control.ConnectorsServer, URL: at})
	if a.Script == nil || a.Text == nil || a.Script.MCP != at {
		t.Fatalf("%+v", a)
	}
	a = do(control.ConnectorsParams{Action: control.ConnectorsAdd, Source: a.Text.Source, Called: "Notes"})
	do(control.ConnectorsParams{Action: control.ConnectorsLook, ID: a.ID})
	l := do(control.ConnectorsParams{Action: control.ConnectorsList}).Connectors
	if len(l) != 1 || len(l[0].Tools) == 0 || l[0].Trouble != "" {
		t.Errorf("%+v", l)
	}
}
