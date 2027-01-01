package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// Two linked daemons whose machines each have an agent called web: a name
// is unique on its machine. web on A and web@b are two agents to A (and
// web, web@a to B): each is started, stopped, sent tasks and removed by
// its own address, and none of it reaches the other.
func TestLinkedNamesakes(t *testing.T) {
	t.Parallel()
	tmp := testkit.ShortDir(t)
	homeA, homeB := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for _, p := range []string{"a-web", "b-web", "a-docs"} {
		gitInit(t, filepath.Join(tmp, "repo", p))
	}
	os.MkdirAll(homeA, 0o700)
	os.MkdirAll(homeB, 0o700)
	os.WriteFile(filepath.Join(homeA, "test-token"), []byte("fake-access-token-of-a"), 0o600)
	meshA, meshB := config.MeshFile(homeA), config.MeshFile(homeB)
	os.WriteFile(meshA, []byte(fmt.Sprintf(`self: a
hosts:
  b: ssh://me@b
projects:
  web: { path: %s, description: "A's site." }
  web@b: {}
  docs: { path: %s }
peers:
  web: [web@b]
  web@b: [web]
  docs: [web]
`, filepath.Join(tmp, "repo", "a-web"), filepath.Join(tmp, "repo", "a-docs"))), 0o600)
	os.WriteFile(meshB, []byte(fmt.Sprintf(`self: b
hosts:
  a: {}
projects:
  web: { path: %s, description: "B's site." }
  web@a: {}
peers:
  web@a: [web]
  web: [web@a]
`, filepath.Join(tmp, "repo", "b-web"))), 0o600)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
		c, err := net.Dial("unix", link.SocketPath(homeB))
		if err != nil {
			return nil, err
		}
		return unixConn{c}, nil
	}
	b := startTestDaemon(t, ctx, tmp, homeB, LinkOptions{})
	a := startTestDaemon(t, ctx, tmp, homeA, LinkOptions{Dial: dial})
	linked := func(d *Daemon, host string) bool {
		for _, l := range d.Links() {
			if l.Host == host && l.Up {
				return true
			}
		}
		return false
	}
	waitUntil(t, "the link", 10*time.Second, func() bool { return linked(a.d, "b") && linked(b.d, "a") })
	state := func(d *Daemon, addr string) string {
		l, _ := d.Broker.Live(ctx)
		return string(l[addr].State)
	}

	// Started one at a time: A's own first, and B's stays stopped.
	if err := a.d.Broker.Up("web"); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "web on A, and B's card of it", 10*time.Second, func() bool {
		return state(a.d, "web") == "idle" && state(b.d, "web@a") == "idle"
	})
	if got := state(b.d, "web"); got != "stopped" {
		t.Errorf("B's own web once A's started: %s", got)
	}
	waitUntil(t, "A's card of B's web", 10*time.Second, func() bool { return state(a.d, "web@b") == "stopped" })
	// B's, from A, by its address.
	if res, err := a.d.Up(ctx, []string{"web@b"}); err != nil || res["web@b"] != "starting" {
		t.Fatalf("up web@b = %v, %v", res, err)
	}
	waitUntil(t, "web on B, and A's card of it", 10*time.Second, func() bool {
		return state(b.d, "web") == "idle" && state(a.d, "web@b") == "idle"
	})
	la, _ := a.d.Broker.Live(ctx)
	if r := la["web@b"].Remote; r == nil || r.Description != "B's site." || la["web"].Remote != nil {
		t.Errorf("on A: web@b %+v, web %+v", la["web@b"], la["web"])
	}

	// A task from A's web to B's, and one back.
	send := func(d *Daemon, from, to, msg string) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"peer": to, "message": msg})
		res, err := d.Broker.Call(ctx, from, wire.MethodSendTask, raw, nil)
		if err != nil {
			t.Fatalf("%s → %s: %v", from, to, err)
		}
		out, _ := json.Marshal(res)
		var m map[string]any
		json.Unmarshal(out, &m)
		return m
	}
	if m := send(a.d, "web", "web@b", "Report B's version."); m["status"] != wire.TaskCompleted || !strings.HasPrefix(m["summary"].(string), "web did it") {
		t.Fatalf("web → web@b: %v", m)
	}
	var onB wire.Task
	for _, tk := range b.d.Broker.Tasks() {
		onB = tk
	}
	if onB.From != "web@a" || onB.To != "web" || onB.Status != wire.TaskCompleted || len(b.d.Broker.Tasks()) != 1 {
		t.Errorf("on B: %+v of %d", onB, len(b.d.Broker.Tasks()))
	}
	for _, tk := range a.d.Broker.Tasks() {
		if tk.From != "web" || tk.To != "web@b" {
			t.Errorf("on A: %+v", tk)
		}
	}
	if m := send(b.d, "web", "web@a", "Report A's version."); m["status"] != wire.TaskCompleted {
		t.Fatalf("web@b → web: %v", m)
	}
	// Who ran each is told apart by the prompts their own agents got.
	if pa, pb := a.agents.promptsOf("web"), b.agents.promptsOf("web"); len(pa) != 1 || !strings.Contains(pa[0], "Report A's version.") || len(pb) != 1 || !strings.Contains(pb[0], "Report B's version.") {
		t.Errorf("A's web was asked %q, B's %q", pa, pb)
	}
	// docs on A may message A's web, not B's: the peers line names one.
	raw, _ := json.Marshal(map[string]any{"peer": "web@b", "message": "x"})
	if _, err := a.d.Broker.Call(ctx, "docs", wire.MethodSendTask, raw, nil); err == nil {
		t.Error("docs → web@b, which only docs → web allows")
	}

	waitUntil(t, "both idle again, their tasks done", 10*time.Second, func() bool { return state(a.d, "web") == "idle" && state(b.d, "web") == "idle" })

	// Stopping one leaves the other running, either way round.
	if err := a.d.Stop(ctx, "web@b"); err != nil {
		t.Fatalf("stop web@b: %v", err)
	}
	waitUntil(t, "web stopped on B", 10*time.Second, func() bool { return state(b.d, "web") == "stopped" && state(a.d, "web@b") == "stopped" })
	if got := state(a.d, "web"); got != "idle" {
		t.Errorf("A's web once B's stopped: %s", got)
	}
	if res, err := a.d.Up(ctx, []string{"web@b"}); err != nil || res["web@b"] != "starting" {
		t.Fatalf("up web@b again = %v, %v", res, err)
	}
	waitUntil(t, "web on B again", 10*time.Second, func() bool { return state(a.d, "web@b") == "idle" })
	if err := a.d.Stop(ctx, "web"); err != nil {
		t.Fatalf("stop web: %v", err)
	}
	waitUntil(t, "web stopped on A", 10*time.Second, func() bool { return state(a.d, "web") == "stopped" && state(b.d, "web@a") == "stopped" })
	if got := state(b.d, "web"); got != "idle" {
		t.Errorf("B's web once A's stopped: %s", got)
	}

	// Opening each: A's own on A's Rex server, B's on B's.
	if or, err := a.d.Open(ctx, "web@b"); err != nil || or.RemoteHost != "b" || or.Session != "web" {
		t.Errorf("open web@b = %+v, %v", or, err)
	}

	// A's own is removed: B's stays, listed and running, and B is told
	// nothing of A's any more.
	if _, err := config.RemoveProject(meshA, tmp, "web"); err != nil {
		t.Fatal(err)
	}
	a.d.ReloadConfig()
	waitUntil(t, "A's web gone, B's still there", 10*time.Second, func() bool {
		l, _ := a.d.Broker.Live(ctx)
		_, own := l["web"]
		return !own && l["web@b"].State == "idle"
	})
	if m, err := config.LoadMesh(meshA, tmp); err != nil || m.Project("web") != nil || m.ProjectAt(config.Address{Name: "web", Host: "b"}) == nil {
		t.Errorf("A's mesh.yaml after its web went: %v", err)
	}
	// And the other way: B's taken off A's list, with A's own back.
	if err := config.AddProject(meshA, tmp, "web", filepath.Join(tmp, "repo", "a-web")); err != nil {
		t.Fatal(err)
	}
	if _, err := config.RemoveProject(meshA, tmp, "web@b"); err != nil {
		t.Fatal(err)
	}
	a.d.ReloadConfig()
	waitUntil(t, "B's web off A's list, A's own back", 10*time.Second, func() bool {
		l, _ := a.d.Broker.Live(ctx)
		_, own := l["web"]
		_, far := l["web@b"]
		return own && !far
	})
	if got := state(b.d, "web"); got != "idle" {
		t.Errorf("B's web once A stopped listing it: %s", got)
	}
	if _, err := a.d.Up(ctx, []string{"web@b"}); err == nil {
		t.Error("up web@b, which A doesn't list any more")
	}
}
