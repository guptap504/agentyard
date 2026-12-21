package guest

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"log"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A client of the stateless MCP revision (2026-07-28) asks server/discover
// first and falls back to initialize when it's refused with -32601
// (method not found): the server must refuse it cleanly, then initialize.
func TestMCPRefusesServerDiscover(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := NewMCPServer(&bridge{log: log.New(io.Discard, "", 0), hello: time.Second}, "test")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, &mcp.IOTransport{Reader: inR, Writer: outW})
	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	send := func(line string) map[string]any {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatal(err)
		}
		if !sc.Scan() {
			t.Fatalf("no answer to %s", line)
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := send(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{}}`)
	if e, _ := m["error"].(map[string]any); e == nil || e["code"] != float64(-32601) {
		t.Fatalf("server/discover: %v", m)
	}
	m = send(`{"jsonrpc":"2.0","id":2,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{"sampling":{},"elicitation":{"form":{},"url":{}}},"clientInfo":{"name":"c","version":"1"}}}`)
	if _, ok := m["result"].(map[string]any); !ok {
		t.Fatalf("initialize after it: %v", m)
	}
}
