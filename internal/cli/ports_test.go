package cli

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/wire"
)

// ports' TSV: agent, port, process, where, URL, forward; no header.
func TestWritePorts(t *testing.T) {
	var b strings.Builder
	rows := []portRow{
		{Agent: "web", Port: wire.Port{Port: 5173, Process: "vite", Sandbox: true, Reach: "forward"}},
		{Agent: "web", Port: wire.Port{Port: 3000, Process: "node", Sandbox: true, Published: 8080, Reach: "local", URL: "http://localhost:8080"}},
		{Agent: "api@box", Port: wire.Port{Port: 8000, Process: "py\tthon", URL: "http://localhost:8001", Forward: &wire.Forward{Local: 8001, Via: "ssh", Auto: true}}},
	}
	if err := writePorts(&b, rows, false); err != nil {
		t.Fatal(err)
	}
	want := "web\t5173\tvite\tsandbox\t-\tnot forwarded\n" +
		"web\t3000\tnode\tsandbox (published 8080)\thttp://localhost:8080\t-\n" +
		"api@box\t8000\tpy thon\thost\thttp://localhost:8001\tlocalhost:8001 (ssh, auto)\n"
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}
