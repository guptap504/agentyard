package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/control"
	"github.com/guptap504/agentyard/internal/driver/fake"
)

// The user sets up a chat, pairs, and writes to an agent; none of it is an
// agent's to do.
func TestChat(t *testing.T) {
	var mu sync.Mutex
	var ups []map[string]any
	var sent []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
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
	write := func(text string) {
		mu.Lock()
		defer mu.Unlock()
		n := len(ups) + 1
		who := map[string]any{"id": 7, "first_name": "P", "type": "private"}
		ups = append(ups, map[string]any{"update_id": n, "message": map[string]any{"message_id": n, "text": text, "from": who, "chat": who}})
	}
	d := portsDaemon(t, "projects:\n  web: {path: /tmp, isolation: none}\n", fake.NewVM())
	d.o.Getenv = func(k string) string { return map[string]string{"AGENTYARD_TELEGRAM": srv.URL}[k] }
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
	id := do(control.ConnectorsParams{Action: control.ConnectorsAdd, Called: "Bot", Source: `connector { api = 4, name = "telegram", hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" }, chat = "telegram" }
tool { name = "x", about = "x", run = function() return "" end }`}).ID
	if _, err := d.Connectors(t.Context(), control.ConnectorsParams{Action: control.ConnectorsPair, ID: id}); err == nil {
		t.Error("it pairs without a key")
	}
	do(control.ConnectorsParams{Action: control.ConnectorsKey, ID: id, Key: "1:x"})
	if _, err := d.Connectors(t.Context(), control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &connectors.Talk{Agents: []string{"nobody"}}}); err == nil {
		t.Error("an agent that isn't there")
	}
	do(control.ConnectorsParams{Action: control.ConnectorsTalk, ID: id, Talk: &connectors.Talk{Agents: []string{"web"}, Act: true, Tell: true}})
	url := do(control.ConnectorsParams{Action: control.ConnectorsPair, ID: id}).URL
	_, code, _ := strings.Cut(url, "?start=")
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
	for _, m := range []string{"connectors", "prompt", "answer_prompt"} {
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
