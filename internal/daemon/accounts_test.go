package daemon

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent uses accounts wherever they live: the user's computer a dials b and
// c, which don't know each other.
func TestAccountsAnywhere(t *testing.T) {
	tmp := testkit.ShortDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	home := func(n string) string { return filepath.Join(tmp, n) }
	mesh := map[string]string{
		"a": "self: a\nhosts:\n  b: ssh://me@b\n  c: ssh://me@c\nprojects:\n  x: { path: %s }\n",
		"b": "self: b\nhosts:\n  a: {}\nprojects:\n  y: { path: %s }\n",
		"c": "self: c\nhosts:\n  a: {}\nprojects:\n  z: { path: %s }\n",
	}
	for at, p := range map[string]string{"a": "x", "b": "y", "c": "z"} {
		repo := filepath.Join(tmp, "repo", p)
		gitInit(t, repo)
		os.MkdirAll(home(at), 0o700)
		if err := os.WriteFile(filepath.Join(home(at), "mesh.yaml"), fmt.Appendf(nil, mesh[at], repo), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var cut atomic.Bool // c's link
	dial := func(ctx context.Context, h config.Host) (link.Conn, error) {
		if h.Name == "c" && cut.Load() {
			return nil, io.EOF
		}
		c, err := net.Dial("unix", link.SocketPath(home(h.Name)))
		if err != nil {
			return nil, err
		}
		return unixConn{c}, nil
	}
	b := startTestDaemon(t, ctx, tmp, home("b"), LinkOptions{}).d
	cctx, stopC := context.WithCancel(ctx)
	defer stopC()
	c := startTestDaemon(t, cctx, tmp, home("c"), LinkOptions{}).d
	a := startTestDaemon(t, ctx, tmp, home("a"), LinkOptions{Dial: dial}).d
	all := map[string]*Daemon{"a": a, "b": b, "c": c}
	waitUntil(t, "both links", 20*time.Second, func() bool {
		for _, h := range []string{"b", "c"} {
			if up, _ := a.links.Load().Up(h); !up {
				return false
			}
			if _, ok := a.saidAgents.Load(h); !ok || a.Broker.Mesh().ProjectAt(config.Address{Name: map[string]string{"b": "y", "c": "z"}[h], Host: h}) == nil {
				return false
			}
		}
		return true
	})

	var made atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			w.WriteHeader(401)
			return
		}
		if r.Method == http.MethodPost {
			b, _ := io.ReadAll(r.Body)
			made.Add(1)
			fmt.Fprintf(w, "made %s", b)
			return
		}
		fmt.Fprint(w, "the notes")
	}))
	t.Cleanup(srv.Close)
	source := fmt.Sprintf(`connector { name = "notes", title = "Notes", hosts = { %[2]q }, sign_in = key {} }
tool { name = "read", access = "read", about = "Read them", run = function() return http.get(%[1]q) end }
tool { name = "add", access = "write", about = "Add one", input = { { name = "text" } }, run = function(a) return http.post(%[1]q, { body = a.text }) end }`, srv.URL, strings.TrimPrefix(srv.URL, "http://"))
	do := func(p control.ConnectorsParams) control.ConnectorsAnswer {
		t.Helper()
		r, err := a.Connectors(ctx, p)
		if err != nil {
			t.Fatalf("%s: %v", p.Action, err)
		}
		return r
	}
	ids := map[string]string{}
	for host := range all { // the user is at a for all of it
		ids[host] = do(control.ConnectorsParams{Action: control.ConnectorsAdd, Host: host, Source: source, Called: "me@work"}).ID
		do(control.ConnectorsParams{Action: control.ConnectorsKey, Host: host, ID: ids[host], Key: "k-123456"})
	}
	let := func(host, agent string, may connectors.Access) {
		t.Helper()
		do(control.ConnectorsParams{Action: control.ConnectorsAccess, Host: host, ID: ids[host], Agent: agent, Access: may})
	}
	call := func(at, method string, params any) (string, error) {
		raw, _ := json.Marshal(params)
		r, err := all[at].Broker.Call(ctx, map[string]string{"a": "x", "b": "y", "c": "z"}[at], method, raw, nil)
		out, _ := json.Marshal(r)
		return string(out), err
	}
	list := func(at string) string {
		t.Helper()
		s, err := call(at, wire.MethodConnectorList, nil)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	use := func(at, which, tool, text string) (string, error) {
		in := json.RawMessage(`{}`)
		if text != "" {
			in, _ = json.Marshal(map[string]string{"text": text})
		}
		return call(at, wire.MethodConnectorUse, wire.ConnectorUse{Connector: which, Tool: tool, Input: in})
	}

	// Nothing is anybody's until the user says so.
	for at := range all {
		if s := list(at); strings.Contains(s, "me@work") || !strings.Contains(s, "gave you none") {
			t.Errorf("%s has %s", at, s)
		}
	}
	if _, err := use("b", "me@work@a", "read", ""); err == nil || !strings.Contains(err.Error(), "no connector") {
		t.Errorf("y used what it wasn't given: %v", err)
	}

	// b's agent: with one on the computer that dials it, and on c by way of
	// that.
	let("b", "y@b", connectors.Read)
	let("a", "y@b", connectors.Read)
	let("c", "y@b", connectors.Ask)
	if s := list("b"); !strings.Contains(s, `"connector":"me@work"`) || !strings.Contains(s, `"connector":"me@work@a","on":"a"`) || !strings.Contains(s, `"connector":"me@work@c","on":"c"`) {
		t.Errorf("y has %s", s)
	}
	for _, which := range []string{"me@work", "me@work@a", "me@work@c"} {
		if s, err := use("b", which, "read", ""); err != nil || !strings.Contains(s, "the notes") {
			t.Errorf("%s: %s %v", which, s, err)
		}
		if s, err := call("b", wire.MethodConnectorList, wire.ConnectorList{Connector: which, Tool: "read"}); err != nil || !strings.Contains(s, "Read them") {
			t.Errorf("%s: %s %v", which, s, err)
		}
		if s, err := call("b", wire.MethodConnectorList, wire.ConnectorList{Connector: which}); err != nil || strings.Count(s, `"connector"`) != 1 {
			t.Errorf("%s: %s %v", which, s, err)
		}
	}
	if _, err := use("b", "me@work@a", "add", "x"); err == nil || !strings.Contains(err.Error(), "only read") {
		t.Errorf("read only: %v", err)
	}
	if _, err := use("b", "me@work@nowhere", "read", ""); err == nil || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("a machine that isn't: %v", err)
	}

	// Asked: the question is b's, whose agent it is; what's done is c's.
	asked := func(d *Daemon) wire.Task {
		t.Helper()
		var q wire.Task
		waitUntil(t, "the question", 10*time.Second, func() bool {
			for _, x := range d.Broker.Tasks() {
				if x.Status == wire.TaskAwaitingApproval {
					q = x
					return true
				}
			}
			return false
		})
		return q
	}
	type got struct {
		s   string
		err error
	}
	later := func(at, which, text string) chan got {
		ch := make(chan got, 1)
		go func() { s, err := use(at, which, "add", text); ch <- got{s, err} }()
		return ch
	}
	ch := later("b", "me@work@c", "buy milk")
	q := asked(b)
	if d, err := b.Broker.TaskDetail(q.TaskID); err != nil || !strings.Contains(d.Message, "me@work (Notes) on c: Add one") || !strings.Contains(d.Message, "buy milk") || made.Load() != 0 {
		t.Errorf("the question: %+v %v, %d made", d, err, made.Load())
	}
	if err := b.Broker.Approve(q.TaskID); err != nil {
		t.Fatal(err)
	}
	if g := <-ch; g.err != nil || !strings.Contains(g.s, "made buy milk") || made.Load() != 1 {
		t.Errorf("after a yes: %+v, %d made", g, made.Load())
	}
	ch = later("b", "me@work@c", "two")
	if err := b.Broker.Deny(asked(b).TaskID); err != nil {
		t.Fatal(err)
	}
	if g := <-ch; g.err == nil || made.Load() != 1 {
		t.Errorf("after a no: %+v, %d made", g, made.Load())
	}
	// Taken away before the yes: nothing is done.
	ch = later("b", "me@work@c", "three")
	q = asked(b)
	let("c", "y@b", connectors.Read)
	if err := b.Broker.Approve(q.TaskID); err != nil {
		t.Fatal(err)
	}
	if g := <-ch; g.err == nil || made.Load() != 1 {
		t.Errorf("taken away meanwhile: %+v, %d made", g, made.Load())
	}

	// a's own agent, on b.
	let("b", "x", connectors.Write)
	if s, err := use("a", "me@work@b", "add", "four"); err != nil || !strings.Contains(s, "made four") {
		t.Errorf("x on b: %s %v", s, err)
	}

	// A machine speaks for its own agents alone, unless it's the user's
	// computer; and nobody for the asked one's.
	let("a", "x", connectors.Write)
	for _, f := range []struct {
		from     *Daemon
		to       string
		who, why string
	}{{b, "a", "x@a", "another's"}, {b, "a", "z@c", "another's"}, {a, "b", "y@b", "the asked one's"}} {
		if r, err := f.from.links.Load().Account(ctx, f.to, connectors.FarCall{Agent: f.who, What: connectors.FarList}); err == nil {
			t.Errorf("%s: %+v", f.why, r)
		}
	}

	// A move: with its sign-in and its agents, and it's gone where it was.
	id := do(control.ConnectorsParams{Action: control.ConnectorsMake, Name: "notes", Called: "Mover"}).ID
	do(control.ConnectorsParams{Action: control.ConnectorsKey, ID: id, Key: "k-moves"})
	for agent, may := range map[string]connectors.Access{"x": connectors.Write, "y@b": connectors.Read, "z@c": connectors.Ask} {
		do(control.ConnectorsParams{Action: control.ConnectorsAccess, ID: id, Agent: agent, Access: may})
	}
	find := func(host string) *connectors.Info {
		for _, x := range do(control.ConnectorsParams{Action: control.ConnectorsList, Host: host}).Connectors {
			if x.Called == "Mover" {
				return &x
			}
		}
		return nil
	}
	from := ""
	for _, to := range []string{"b", "c", ""} {
		id = do(control.ConnectorsParams{Action: control.ConnectorsMove, Host: from, ID: id, To: to}).ID
		x := find(to)
		if x == nil || x.ID != id || !x.Signed || len(x.Access) != 3 || x.Access["x"] != connectors.Write || x.Access["y@b"] != connectors.Read || x.Access["z@c"] != connectors.Ask || find(from) != nil {
			t.Fatalf("from %q to %q: %+v", from, to, x)
		}
		name := "Mover"
		if to != "b" {
			name += "@" + cmp.Or(to, "a")
		}
		if s, err := use("b", name, "read", ""); err != nil || !strings.Contains(s, "the notes") {
			t.Errorf("used on %q: %s %v", to, s, err)
		}
		from = to
	}
	do(control.ConnectorsParams{Action: control.ConnectorsMake, Host: "b", Name: "notes", Called: "mover"})
	for _, p := range []control.ConnectorsParams{
		{Action: control.ConnectorsMove, ID: id, To: "b"}, // its name is taken
		{Action: control.ConnectorsMove, ID: id, To: "a"},
		{Action: control.ConnectorsMove, ID: id, To: "nowhere"},
		{Action: control.ConnectorsMove, ID: "notes-0123456789ab", To: "b"},
		{Action: control.ConnectorsPack, ID: id}, // the sign-in isn't shown
	} {
		if r, err := a.Connectors(ctx, p); err == nil {
			t.Errorf("%s %s to %s: %+v", p.Action, p.ID, p.To, r)
		}
	}
	if x := find(""); x == nil || !x.Signed {
		t.Errorf("after moves that failed: %+v", x)
	}
	do(control.ConnectorsParams{Action: control.ConnectorsRemove, ID: id})

	// An agent that's gone leaves nothing to the next of its name.
	access := func(host string) map[string]connectors.Access {
		return do(control.ConnectorsParams{Action: control.ConnectorsList, Host: host}).Connectors[0].Access
	}
	if x := access("b"); x["x"] != connectors.Write || x["y@b"] != connectors.Read {
		t.Errorf("b's: %v", x)
	}
	if err := os.WriteFile(filepath.Join(home("a"), "mesh.yaml"), []byte("self: a\nhosts:\n  b: ssh://me@b\n  c: ssh://me@c\nprojects:\n  y: { host: b }\n  z: { host: c }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a.ReloadConfig()
	waitUntil(t, "x's access on b to go", 10*time.Second, func() bool { _, has := access("b")["x"]; return !has })
	if x := access("b"); x["y@b"] != connectors.Read {
		t.Errorf("b's: %v", x)
	}
	if err := os.WriteFile(filepath.Join(home("b"), "mesh.yaml"), []byte("self: b\nhosts:\n  a: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b.ReloadConfig()
	waitUntil(t, "y's access to go", 20*time.Second, func() bool {
		_, onA := access("a")["y@b"]
		_, onC := access("c")["y@b"]
		return !onA && !onC
	})

	// c is away.
	let("a", "z@c", connectors.Read)
	cut.Store(true)
	stopC()
	waitUntil(t, "c to be away", 20*time.Second, func() bool { up, _ := a.links.Load().Up("c"); return !up })
	if err := os.WriteFile(filepath.Join(home("b"), "mesh.yaml"), fmt.Appendf(nil, mesh["b"], filepath.Join(tmp, "repo", "y")), 0o600); err != nil {
		t.Fatal(err)
	}
	b.ReloadConfig()
	waitUntil(t, "y to be back", 10*time.Second, func() bool { return b.Broker.HasAgent("y") })
	if s := list("b"); !strings.Contains(s, "can't be asked now") || !strings.Contains(s, ": c") {
		t.Errorf("with c away: %s", s)
	}
	if _, err := use("b", "me@work@c", "read", ""); err == nil || !strings.Contains(err.Error(), "c isn't linked now") {
		t.Errorf("with c away: %v", err)
	}
}
