package gvisor

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/relay"
	"github.com/guptap504/agentyard/internal/spec"
)

type noEgress struct{}

func (noEgress) ServeConn(c net.Conn, _ []string) { c.Close() }

// Only the daemon's driver (the one with the swap proxy) brings a running
// sandbox's relay up when it looks the sandbox up. A command's own driver
// (status's disk line, clean, build) started a second relay, which found
// the proxy port taken and, as it ended, removed the first relay's agent
// socket: the agent's hooks and MCP lost the daemon.
func TestOnlyTheDaemonsDriverStartsRelays(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("gVisor runs on Linux; the fake runsc is a shell script")
	}
	home := t.TempDir()
	calls := filepath.Join(home, "calls")
	runsc := filepath.Join(home, "runsc")
	script := "#!/bin/sh\necho \"$*\" >> " + calls + "\ncase \"$*\" in *' state '*) echo '{\"status\":\"running\"}' ;; esac\n"
	if err := os.WriteFile(runsc, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	const name = "a-agent"
	dir := spec.GVisorDir(home, name)
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, madeFile), nil, 0o644)
	os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"annotations":{}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "relay.json"), []byte(`{"container":"a-agent","socket":"/nowhere.sock","proxy_port":1}`), 0o644)
	env := &spec.GVisorEnv{Runsc: runsc, Root: filepath.Join(home, "state")}
	relays := func() int {
		b, _ := os.ReadFile(calls)
		return strings.Count(string(b), "guest relay")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := &CLI{Home: home, Env: env, Ctx: ctx}
	if m, err := cmd.Machine(ctx, name); err != nil || !m.Running {
		t.Fatalf("machine: %+v %v", m, err)
	}
	if _, err := cmd.List(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := relays(); n != 0 {
		t.Fatalf("a command's driver started %d relays", n)
	}

	daemon := &CLI{Home: home, Env: env, Ctx: ctx, Egress: func(context.Context) (relay.Egress, error) { return noEgress{}, nil }}
	if _, err := daemon.Machine(ctx, name); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for relays() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the daemon's driver didn't bring the relay up")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	daemon.sup().Stop(name)
}
