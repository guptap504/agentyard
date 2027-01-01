package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// fakeBot is a stand-in for Telegram: its address, what the user writes there,
// and what was sent.
func fakeBot(t *testing.T) (url string, write func(text string), said func() string) {
	var mu sync.Mutex
	var ups []map[string]any
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		w.Header().Set("Content-Type", "application/json")
		var out any = true
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
		case "getMe":
			out = map[string]any{"id": 9, "username": "yard_bot"}
		case "getUpdates":
			out = []any{}
			for _, u := range ups {
				if float64(u["update_id"].(int)) >= in["offset"].(float64) {
					out = []any{u}
					break
				}
			}
			mu.Unlock()
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
		case "sendMessage":
			sent = append(sent, fmt.Sprint(in["text"]))
			out = map[string]any{"message_id": 1000 + len(sent)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out})
	}))
	t.Cleanup(srv.Close)
	write = func(text string) {
		mu.Lock()
		defer mu.Unlock()
		n := len(ups) + 1
		who := map[string]any{"id": 7, "first_name": "P", "type": "private"}
		ups = append(ups, map[string]any{"update_id": n, "message": map[string]any{"message_id": n, "text": text, "from": who, "chat": who}})
	}
	return srv.URL, write, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(sent, "\n")
	}
}

// botPlugin is the plugin for that.
func botPlugin(t *testing.T, url string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "chat", "testdata", "telegram.lua"))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(strings.ReplaceAll(string(b), "https://api.telegram.org", url), "api.telegram.org", strings.TrimPrefix(url, "http://"))
}

// The user sets up a chat, pairs, and writes to an agent; none of it is an
// agent's to do.
func TestChat(t *testing.T) {
	url, write, _ := fakeBot(t)
	d := portsDaemon(t, "projects:\n  web: {path: /tmp, isolation: none}\n", fake.NewVM())
	stop := d.startChats(t.Context())
	t.Cleanup(stop)
	do := func(p control.ConnectorsParams) control.ConnectorsAnswer {
		t.Helper()
		a, err := d.Connectors(t.Context(), p)
		if err != nil {
			t.Fatalf("%s: %v", p.Action, err)
		}
		return a
	}
	id := do(control.ConnectorsParams{Action: control.ConnectorsAdd, Called: "Bot", Source: botPlugin(t, url)}).ID
	if _, err := d.Connectors(t.Context(), control.ConnectorsParams{Action: control.ConnectorsPair, ID: id}); err == nil {
		t.Error("it pairs without a key")
	}
	do(control.ConnectorsParams{Action: control.ConnectorsKey, ID: id, Key: "1:x"})
	if _, err := d.Connectors(t.Context(), control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &connectors.Talk{Agents: []string{"nobody"}}}); err == nil {
		t.Error("an agent that isn't there")
	}
	do(control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &connectors.Talk{Agents: []string{"web"}, Act: true, Tell: true}})
	_, code, _ := strings.Cut(do(control.ConnectorsParams{Action: control.ConnectorsPair, ID: id}).URL, "?start=")
	write("/start " + code)
	talk := func() *connectors.TalkInfo {
		return do(control.ConnectorsParams{Action: control.ConnectorsList}).Connectors[0].Talk
	}
	waitUntil(t, "pairing", 5*time.Second, func() bool { x := talk(); return x.User != nil && x.On })
	write("@web hello there")
	waitUntil(t, "the task", 5*time.Second, func() bool {
		all := d.Broker.Tasks()
		return len(all) == 1 && all[0].To == "web" && all[0].From == "the user" && all[0].Message == "hello there"
	})
	// Agents have no call for any of it.
	for _, m := range []string{"connectors", "prompt", "answer_prompt", "held", "decide", "interrupt", "chat_stand"} {
		if _, err := d.Broker.Call(t.Context(), "web", m, json.RawMessage(`{}`), nil); err == nil {
			t.Errorf("an agent may call %s", m)
		}
	}
	do(control.ConnectorsParams{Action: control.ConnectorsRemove, ID: id})
	write("@web more")
	time.Sleep(150 * time.Millisecond)
	if n := len(d.Broker.Tasks()); n != 1 {
		t.Errorf("%d tasks: it listens after it's removed", n)
	}
}

// A machine listens for the computer that dials it once that's gone, and
// gives the chat back over the link.
func TestChatStandsIn(t *testing.T) {
	t.Parallel()
	url, write, said := fakeBot(t)
	tmp := testkit.ShortDir(t)
	homeA, homeB := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	for home, mesh := range map[string]string{
		homeA: "self: a\nhosts:\n  b: { url: ssh://me@b, as: mac }\n  c: {}\nprojects:\n  x: { path: %s, isolation: none }\n  y: { host: b }\npeers:\n  x: [y@b]\n",
		homeB: "self: b\nhosts:\n  mac: {}\nprojects:\n  y: { path: %s, isolation: none, approval_required: true }\n  x: { host: mac }\npeers:\n  x@mac: [y]\n",
	} {
		gitInit(t, filepath.Join(tmp, "repo", filepath.Base(home)))
		_ = os.MkdirAll(home, 0o700)
		if err := os.WriteFile(filepath.Join(home, "mesh.yaml"), fmt.Appendf(nil, mesh, filepath.Join(tmp, "repo", filepath.Base(home))), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	with := func(*Options) {}
	dial := func(context.Context, config.Host) (link.Conn, error) {
		c, err := net.Dial("unix", link.SocketPath(homeB))
		if err != nil {
			return nil, err
		}
		return unixConn{c}, nil
	}
	const gone = 2 * time.Second
	b := startTestDaemonWith(t, ctx, tmp, homeB, LinkOptions{ChatGone: gone}, with, fake.NewRex())
	actx, away := context.WithCancel(ctx)
	a := startTestDaemonWith(t, actx, tmp, homeA, LinkOptions{Dial: dial, ChatGone: gone}, with, fake.NewRex())
	var d *Daemon
	do := func(p control.ConnectorsParams) control.ConnectorsAnswer {
		t.Helper()
		r, err := d.Connectors(ctx, p)
		if err != nil {
			t.Fatalf("%s: %v", p.Action, err)
		}
		return r
	}
	d = a.d
	id := do(control.ConnectorsParams{Action: control.ConnectorsAdd, Called: "Bot", Source: botPlugin(t, url)}).ID
	do(control.ConnectorsParams{Action: control.ConnectorsKey, ID: id, Key: "1:x"})
	talk := connectors.Talk{Agents: []string{"x", "y@b"}, Act: true, Tell: true, Standby: "b"}
	for _, h := range []string{"c", "nowhere"} {
		no := talk
		no.Standby = h
		if _, err := d.Connectors(ctx, control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &no}); err == nil {
			t.Errorf("%s stands by, which this computer doesn't dial", h)
		}
	}
	do(control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &talk})
	_, code, _ := strings.Cut(do(control.ConnectorsParams{Action: control.ConnectorsPair, ID: id}).URL, "?start=")
	write("/start " + code)
	stands := func() bool {
		return do(control.ConnectorsParams{Action: control.ConnectorsList}).Connectors[0].Talk.Stands
	}
	waitUntil(t, "b stands by", 20*time.Second, stands)
	got := func(d *Daemon, to, text string) func() bool {
		return func() bool {
			return slices.ContainsFunc(d.Broker.Tasks(), func(x wire.Task) bool { return x.To == to && x.Message == text && x.From == "the user" })
		}
	}
	write("@y@b one")
	waitUntil(t, "a task over the link", 20*time.Second, got(b.d, "y", "one"))
	if _, err := a.d.Changes(ctx, "y@b"); err != nil {
		t.Errorf("changes there: %v", err)
	}
	if h := a.d.Held(ctx, []string{"b"}); h["b"] == nil || len(h["b"]) != 0 {
		t.Errorf("held there: %v", h)
	}
	for what, err := range map[string]error{"decide": a.d.Decide(ctx, "t-99@b", "approve"), "interrupt": a.d.Steer(ctx, "y@b", "interrupt")} {
		if err == nil || strings.Contains(err.Error(), "older") {
			t.Errorf("%s: %v", what, err)
		}
	}
	// One of x's that waits for the user there is asked about once, whole,
	// by the names this computer has; the answer gets there.
	long := strings.Repeat("the whole of it ", 20) + "to the end"
	raw, _ := json.Marshal(map[string]any{"peer": "y@b", "message": long, "wait": false})
	if _, err := a.d.Broker.Call(ctx, "x", wire.MethodSendTask, raw, nil); err != nil {
		t.Fatal(err)
	}
	var there wire.Task
	waitUntil(t, "a task held there", 20*time.Second, func() bool {
		h := a.d.Held(ctx, []string{"b"})["b"]
		if len(h) == 1 {
			there = h[0]
		}
		return len(h) == 1
	})
	if !strings.HasSuffix(there.TaskID, "@b") || there.From != "x" || there.To != "y@b" {
		t.Errorf("held there: %+v", there)
	}
	if full, err := a.d.TaskDetail(there.TaskID); err != nil || full.Message != long {
		t.Errorf("in full: %q %v", full.Message, err)
	}
	waitUntil(t, "it's asked", 60*time.Second, func() bool { return strings.Contains(said(), "approve this?") })
	time.Sleep(3 * time.Second)
	if n := strings.Count(said(), "approve this?"); n != 1 || !strings.Contains(said(), "to the end") {
		t.Errorf("asked %d times: %s", n, said())
	}
	if err := a.d.Decide(ctx, there.TaskID, "deny"); err != nil {
		t.Error(err)
	}
	if h := a.d.Held(ctx, []string{"b"})["b"]; len(h) != 0 {
		t.Errorf("still held: %v", h)
	}

	away()
	<-a.ended
	waitUntil(t, "b listens", 20*time.Second, func() bool { return strings.Contains(b.log.String(), "so this machine listens") })
	write("@y@b two")
	waitUntil(t, "a task while a is away", 20*time.Second, got(b.d, "y", "two"))
	write("@x three")
	waitUntil(t, "one that's kept", 20*time.Second, func() bool { return strings.Contains(said(), "Kept for x") })

	a = startTestDaemonWith(t, ctx, tmp, homeA, LinkOptions{Dial: dial, ChatGone: gone}, with, fake.NewRex())
	d = a.d
	waitUntil(t, "x gets it", 30*time.Second, got(a.d, "x", "three"))
	waitUntil(t, "b stands by again", 20*time.Second, stands)
	do(control.ConnectorsParams{Action: control.ConnectorsRemove, ID: id})
	waitUntil(t, "b forgets the key", 20*time.Second, func() bool {
		l, _ := filepath.Glob(filepath.Join(homeB, "secrets", "stand-*"))
		return len(l) == 0
	})
	for _, log := range []string{a.log.String(), b.log.String()} {
		if strings.Contains(log, "1:x") {
			t.Error("the key is in a log")
		}
	}
}
