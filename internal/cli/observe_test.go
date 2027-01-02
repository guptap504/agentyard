package cli

import (
	"context"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/daemon"
)

// What an agent is told of another's log leaves out its ports' comings and
// goings, which would be all of it.
func TestInspectWithoutPortNews(t *testing.T) {
	f := newFixture(t)
	f.env.StartDaemon = nil
	db, err := audit.Open(daemon.AuditFile(f.env.dir()))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	add := func(kind string) {
		if err := db.Record(audit.Entry{At: now, Kind: kind, Agent: "backend", Detail: map[string]any{"port": 1}}); err != nil {
			t.Fatal(err)
		}
	}
	add("spawn_cancelled")
	for range 30 {
		add("port_opened")
		add("port_closed")
	}
	db.Close()
	b := newUIBackend(f.env)
	got, err := orchAdmin{b: b}.activity(context.Background(), []string{"backend"}, 10, "port_opened", "port_closed")
	if err != nil || len(got) != 1 {
		t.Errorf("%+v, %v", got, err)
	}
	b.db.Close() // Windows deletes no open file
}
