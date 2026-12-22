package daemon

import (
	"context"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/driver/fake"
)

// The log line at start, once, names the agents still on your default
// Rex server.
func TestElsewhereText(t *testing.T) {
	got := elsewhereText(map[string]string{"web": "", "api": ""})
	if !strings.HasPrefix(got, "api, web still run on your default Rex server") || !strings.Contains(got, "next start is on agentyard's own Rex server") {
		t.Errorf("%q", got)
	}
	if got := elsewhereText(map[string]string{"web": "unix:///x.sock"}); !strings.HasPrefix(got, "web still runs on another Rex server than agentyard's own") {
		t.Errorf("%q", got)
	}
}

// Open and shell always say which server the session is on: the daemon's
// own unless the agent is still followed elsewhere. RexInfo says the
// server, as test drivers stand for it.
func TestSessionServer(t *testing.T) {
	m, _ := config.ParseMesh("mesh.yaml", []byte("projects: {}\n"), "/home/me")
	b, err := broker.New(broker.Config{Dir: t.TempDir(), Mesh: m, VM: fake.NewVM(), Rex: fake.NewRex(), Templates: fake.NewTemplates(), Harness: &fake.Harness{}})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	d := &Daemon{Broker: b, rexAddr: "unix:///ay/rex/_server.sock"}
	def := "unix:///default.sock"
	d.defaultRex.Store(&def) // never asks a real rex
	if got := d.sessionServer(context.Background(), "web"); got != d.rexAddr {
		t.Errorf("sessionServer = %q", got)
	}
	if got := d.defaultServer(context.Background()); got != def {
		t.Errorf("defaultServer = %q", got)
	}
	if in := d.RexInfo(); in.Addr != d.rexAddr || !in.Up || in.Elsewhere != nil {
		t.Errorf("RexInfo = %+v", in)
	}
}
