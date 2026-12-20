package daemon

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
)

// TestSwapProxyUpAfterARestart: an agent that kept running through a
// daemon restart holds a placeholder and the proxy's address from before.
// The new daemon serves that address at once, not at the next start.
func TestSwapProxyUpAfterARestart(t *testing.T) {
	tmp, err := os.MkdirTemp("", "smw-") // short: the control socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmp) })
	home := filepath.Join(tmp, "home")
	swap := filepath.Join(home, "runtime", "swap")
	os.MkdirAll(swap, 0o700)
	os.WriteFile(config.MeshFile(home), []byte("self: a\nprojects: {}\n"), 0o600)
	// What the last daemon's proxy left: its port and a binding.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	os.WriteFile(filepath.Join(swap, "port"), []byte(strconv.Itoa(port)+"\n"), 0o600)
	os.WriteFile(filepath.Join(swap, "bindings.json"), []byte(`[{"id":"claude-access-token","placeholder":"sk-ant-oat01-smphx","hosts":["api.anthropic.com"],"file":`+jsonString(filepath.Join(home, "secrets", "claude-access-token"))+`}]`), 0o600)

	ctx := t.Context()
	td := startTestDaemon(t, ctx, tmp, home, LinkOptions{})
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", addr, 200*time.Millisecond)
		if err == nil {
			c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("nothing serves the proxy's address %s after the restart\n%s", addr, td.log)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// jsonString is s as a JSON string (a Windows path's backslashes escaped).
func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
