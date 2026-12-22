package broker

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/state"
)

const ownAddr = "unix:///home/me/.agentyard/rex/_server.sock"

// upgrade is the daemon starting with a server of its own: h.rex stands
// for your default server, where the older daemon (the harness as it
// started, with no Servers) ran the agents, and h.own for agentyard's own.
func (h *harness) upgrade() {
	h.t.Helper()
	h.own = fake.NewRex().StartIDsAt(5000)
	h.own.OnLaunch, h.own.OnWrite = h.onLaunch, h.onWrite
	def := h.rex
	h.cfg.Rex = h.own
	h.cfg.Servers = &Servers{Own: ownAddr, Dial: func(addr string) driver.Rex {
		if addr != "" {
			h.t.Errorf("dialled %q, want your default server", addr)
		}
		return def
	}}
	h.restartBroker()
}

func (h *harness) record(addr string) agentRecord {
	h.t.Helper()
	rows, err := h.cfg.Store.Load(keyAgent + addr)
	if err != nil {
		h.t.Fatal(err)
	}
	var r agentRecord
	_ = json.Unmarshal(rows[keyAgent+addr], &r)
	return r
}

func launchesOf(r *fake.Rex, agent string) int {
	n := 0
	for _, l := range r.Launches() {
		if slices.Contains(l.Argv, "claude") && (flagValue(l.Argv, "--name") == agent+"-agent" || strings.Contains(strings.Join(l.Argv, " "), agent+"-agent")) {
			n++
		}
	}
	return n
}

// The upgrade: an agent still running on your default server is followed
// there (adopted, never killed or started again), takes its tasks there,
// and survives another daemon restart; once its harness ends, its next
// start is on agentyard's own server, and the record says so.
func TestElsewhereUpgrade(t *testing.T) {
	h := newHarness(t, withStore())
	be := h.up("backend")
	h.advance(time.Second)
	if r := h.record("backend"); r.Server != "" {
		t.Fatalf("an older daemon recorded server %q", r.Server)
	}
	block := be.block

	h.upgrade()
	if got := h.b.Elsewhere(); !maps.Equal(got, map[string]string{"backend": ""}) {
		t.Fatalf("elsewhere = %v", got)
	}
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("backend after the upgrade = %s", st)
	}
	if n := launchesOf(h.own, "backend"); n != 0 {
		t.Fatalf("a second harness started on the own server (%d)", n)
	}
	if c := h.rex.Closes(); len(c) != 0 {
		t.Fatalf("the default server's blocks were closed: %v", c)
	}
	if s, ok := h.b.ServerOf("backend"); !ok || s != "" {
		t.Errorf("ServerOf = %q %v", s, ok)
	}

	// Its tasks go to it there.
	h.up("frontend") // a start: on the own server
	if n := launchesOf(h.own, "frontend"); n != 1 {
		t.Fatalf("frontend launches on the own server: %d", n)
	}
	if r := h.record("frontend"); r.Server != ownAddr {
		t.Errorf("frontend's record: server %q", r.Server)
	}
	sendNoWait(h, "frontend", "backend", taskMsg)
	h.advance(5 * time.Second)
	if p := h.pastes("backend"); len(p) == 0 || !strings.Contains(p[len(p)-1], taskMsg) {
		t.Fatalf("backend got %q", p)
	}
	if be.block != block {
		t.Fatalf("backend moved to block %s", be.block)
	}
	h.stop("backend", 0)
	h.advance(5 * time.Second)

	// Another daemon restart: still followed there.
	h.restartBroker()
	if got := h.b.Elsewhere(); !maps.Equal(got, map[string]string{"backend": ""}) {
		t.Fatalf("after a second restart: elsewhere = %v", got)
	}
	if n := launchesOf(h.own, "backend"); n != 0 {
		t.Fatalf("started on the own server after a restart (%d)", n)
	}

	// Its harness ends: the next start is on the own server, and its dead
	// window on the default one is closed.
	h.rex.Exit(block)
	h.advance(time.Second)
	if err := h.b.Up("backend"); err != nil {
		t.Fatal(err)
	}
	h.advance(5 * time.Second)
	if n := launchesOf(h.own, "backend"); n != 1 {
		t.Fatalf("backend launches on the own server: %d", n)
	}
	if !slices.Contains(h.rex.Closes(), block) {
		t.Errorf("its dead window wasn't closed: %v", h.rex.Closes())
	}
	if got := h.b.Elsewhere(); len(got) != 0 {
		t.Errorf("elsewhere after the move = %v", got)
	}
	if _, ok := h.b.ServerOf("backend"); ok {
		t.Error("ServerOf still says another server")
	}
	h.advance(time.Second)
	if r := h.record("backend"); r.Server != ownAddr {
		t.Errorf("backend's record: server %q", r.Server)
	}
	if n := launchesOf(h.rex, "backend"); n != 1 {
		t.Errorf("backend launched %d times on the default server", n)
	}
}

// Your default server restarts under an agent still on it: the harness
// ended, so it's relaunched to continue, on agentyard's own server, and
// the plain shell it left is closed.
func TestElsewhereServerRestarted(t *testing.T) {
	h := newHarness(t, withStore())
	be := h.up("backend")
	block := be.block
	h.upgrade()
	h.rex.RestartServer()
	h.advance(5 * time.Second)
	if n := launchesOf(h.own, "backend"); n != 1 {
		t.Fatalf("relaunches on the own server: %d", n)
	}
	l := h.own.Launches()
	if !slices.Contains(l[len(l)-1].Argv, "--continue") {
		t.Errorf("relaunch without --continue: %q", l[len(l)-1].Argv)
	}
	if !slices.Contains(h.rex.Closes(), block) {
		t.Errorf("the plain shell wasn't closed: %v", h.rex.Closes())
	}
	if st := h.state("backend"); st != state.Idle {
		t.Errorf("backend = %s", st)
	}
}

// You close its session in Rex.app on your default server: a stop, as on
// agentyard's own.
func TestElsewhereSessionClosed(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.upgrade()
	h.rex.KillSession("backend")
	h.advance(5 * time.Second)
	if st := h.state("backend"); st != state.Stopped {
		t.Errorf("backend = %s", st)
	}
	if n := launchesOf(h.own, "backend"); n != 0 {
		t.Errorf("started again (%d)", n)
	}
}

// Your default server is gone when the daemon starts: the harness went
// with it, so the agent is stopped, and starts on the own server.
func TestElsewhereGoneAtStart(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.rex.Gone()
	h.upgrade()
	if st := h.state("backend"); st != state.Stopped {
		t.Fatalf("backend = %s", st)
	}
	if got := h.b.Elsewhere(); len(got) != 0 {
		t.Errorf("elsewhere = %v", got)
	}
	h.up("backend")
	if n := launchesOf(h.own, "backend"); n != 1 {
		t.Errorf("launches on the own server: %d", n)
	}
}

// Your default server stops answering while its process still runs: the
// harness may still run there, so nothing starts a second one. Once the
// process is gone, it's relaunched on the own server.
func TestElsewhereHungThenGone(t *testing.T) {
	h := newHarness(t, withStore())
	h.up("backend")
	h.upgrade()
	h.rex.Hang()
	h.advance(5 * time.Second)
	time.Sleep(50 * time.Millisecond) // otherServerGone's real-time recheck
	h.advance(5 * time.Second)
	if n := launchesOf(h.own, "backend"); n != 0 {
		t.Fatalf("a second harness started while the server hung (%d)", n)
	}
	h.rex.Back(false)
	h.rex.Gone()
	h.advance(time.Second)
	time.Sleep(50 * time.Millisecond)
	h.advance(5 * time.Second)
	if n := launchesOf(h.own, "backend"); n != 1 {
		t.Errorf("relaunches on the own server after it died: %d", n)
	}
}
