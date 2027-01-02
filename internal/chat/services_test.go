package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
)

// Discord and Slack, by stand-ins: both send over a websocket.

type post struct {
	id, thread, text string
	buttons          []string
	raw              map[string]any
}

// place is what the stand-ins have in common. Callers of what's in lower case
// hold mu.
type place struct {
	*testing.T
	url string
	mu  sync.Mutex

	on       []*websocket.Conn
	conns    int
	deaf     bool // what's written isn't sent to those who listen
	badKey   bool
	refuse   map[string]int // how often a path or method fails
	posts    []*post        // the bot's
	n        int
	gone     map[string]bool // threads
	noted    []string        // other calls of interest
	commands []map[string]any
	roles    []map[string]any
	channels []map[string]any
	written  []map[string]any // the user's
	via      http.RoundTripper
}

func (p *place) send(v any) {
	b, _ := json.Marshal(v)
	for _, c := range p.on {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = c.Write(ctx, websocket.MessageText, b)
		cancel()
	}
}

func (p *place) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, c := range p.on {
		_ = c.CloseNow()
	}
	p.on = nil
}

func (p *place) failing(what string) bool {
	if p.refuse[what] > 0 {
		p.refuse[what]--
		return true
	}
	return false
}

func (p *place) do(fn func()) { p.mu.Lock(); defer p.mu.Unlock(); fn() }

func (p *place) all() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, x := range p.posts {
		out = append(out, fmt.Sprintf("%s [%s] %s %v", x.id, x.thread, x.text, x.buttons))
	}
	return strings.Join(out, "\n") + "\n" + strings.Join(p.noted, "\n")
}

func (p *place) find(text string) *post {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, x := range slices.Backward(p.posts) {
		if strings.Contains(x.text, text) {
			y := *x
			return &y
		}
	}
	return nil
}

func js(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// ---- Discord

const (
	dcKey    = "discord-token-1"
	dcServer = "1000"
	dcMain   = "1001"
)

type discord struct {
	place
	made func(role map[string]any) // before it's answered that it's there

	beat  int // how often it wants a heartbeat, in ms; 0: seldom, as the real one
	beats int // the most that came on one connection
}

func (d *discord) id() string {
	d.n++
	return strconv.FormatInt((time.Now().UnixMilli()-1420070400000)<<22+int64(d.n), 10)
}

func newDiscord(t *testing.T) *discord {
	d := &discord{T: t, refuse: map[string]int{}, gone: map[string]bool{}}
	d.roles = []map[string]any{}
	d.channels = []map[string]any{{"id": dcMain, "type": 0, "name": "general"}, {"id": "1002", "type": 0, "name": "others"}}
	n := testkit.NewNet(t)
	d.via, d.url = n.Transport(), n.Serve(t, d)
	t.Cleanup(d.drop)
	return d
}

func (d *discord) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws/" {
		d.gateway(w, r)
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/api/v10")
	if r.Header.Get("Authorization") != "Bot "+dcKey || d.badKey {
		js(w, 401, map[string]any{"message": "401: Unauthorized"})
		return
	}
	if d.failing("500 " + path) {
		js(w, 500, map[string]any{})
		return
	}
	if d.failing(path) {
		js(w, 429, map[string]any{"message": "You are being rate limited.", "retry_after": 0.01})
		return
	}
	var in map[string]any
	var list []map[string]any
	raw, _ := io.ReadAll(r.Body)
	if json.Unmarshal(raw, &in) != nil {
		_ = json.Unmarshal(raw, &list)
	}
	part := strings.Split(strings.TrimPrefix(path, "/"), "/")
	at := func(i int) string {
		if i < len(part) {
			return part[i]
		}
		return ""
	}
	show := func(text any, m map[string]any, p *post) {
		p.text, p.raw, p.buttons = fmt.Sprint(text), m, nil
		if n := units(p.text); n > 2000 {
			d.Errorf("a message of %d", n)
		}
		rows, _ := m["components"].([]any)
		if len(rows) > 5 {
			d.Errorf("%d rows", len(rows))
		}
		for _, row := range rows {
			all := row.(map[string]any)["components"].([]any)
			if len(all) > 5 || len(all) == 0 {
				d.Errorf("%d in a row", len(all))
			}
			for _, b := range all {
				p.buttons = append(p.buttons, fmt.Sprint(b.(map[string]any)["custom_id"]))
			}
		}
	}
	switch {
	case path == "/users/@me":
		js(w, 200, map[string]any{"id": "9", "username": "yard"})
	case path == "/applications/@me":
		js(w, 200, map[string]any{"id": "90", "flags": 1 << 19})
	case path == "/gateway/bot":
		js(w, 200, map[string]any{"url": "ws" + strings.TrimPrefix(d.url, "http") + "/ws"})
	case at(0) == "guilds" && at(2) == "roles" && r.Method == "GET":
		js(w, 200, d.roles)
	case at(0) == "guilds" && at(2) == "roles" && r.Method == "POST":
		in["id"] = d.id()
		d.roles = append(d.roles, in)
		if d.made != nil {
			d.mu.Unlock()
			d.made(in)
			d.mu.Lock()
		}
		js(w, 200, in)
	case at(0) == "guilds" && at(2) == "roles" && r.Method == "DELETE":
		d.roles = slices.DeleteFunc(d.roles, func(x map[string]any) bool { return x["id"] == at(3) })
		w.WriteHeader(204)
	case at(0) == "guilds" && at(2) == "channels" && r.Method == "GET":
		js(w, 200, d.channels)
	case at(0) == "guilds" && at(2) == "channels":
		in["id"] = d.id()
		d.channels = append(d.channels, in)
		js(w, 200, in)
	case at(0) == "guilds" && at(2) == "threads":
		js(w, 200, map[string]any{"threads": []any{}})
	case at(0) == "applications" && at(4) == "commands":
		d.commands = list
		js(w, 200, list)
	case at(0) == "channels" && at(2) == "typing":
		d.noted = append(d.noted, "typing "+at(1))
		w.WriteHeader(204)
	case at(0) == "channels" && d.gone[at(1)]:
		js(w, 404, map[string]any{"code": 10003, "message": "Unknown Channel"})
	case at(0) == "channels" && at(2) == "messages" && at(3) == "" && r.Method == "GET":
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		out := []any{}
		for _, m := range slices.Backward(d.written) {
			if id, _ := strconv.ParseInt(m["id"].(string), 10, 64); m["channel_id"] == at(1) && id > after {
				out = append(out, m)
			}
		}
		js(w, 200, out)
	case at(0) == "channels" && at(2) == "messages" && r.Method == "GET":
		for _, p := range d.posts {
			if p.id == at(1)+"/"+at(3) {
				js(w, 200, map[string]any{"id": at(3), "timestamp": p.raw["made"], "edited_timestamp": p.raw["edited"]})
				return
			}
		}
		js(w, 404, map[string]any{"code": 10008, "message": "Unknown Message"})
	case at(0) == "channels" && at(2) == "messages" && r.Method == "POST":
		id := d.id()
		p := &post{id: at(1) + "/" + id}
		if at(1) != dcMain {
			p.thread = at(1)
		}
		in["made"] = time.Now().Format(time.RFC3339Nano)
		show(in["content"], in, p)
		d.posts = append(d.posts, p)
		for _, c := range d.channels {
			if c["id"] == at(1) {
				c["last_message_id"] = id
			}
		}
		js(w, 200, map[string]any{"id": id})
	case at(0) == "channels" && at(2) == "messages" && r.Method == "PATCH":
		for _, p := range d.posts {
			if p.id == at(1)+"/"+at(3) {
				in["made"], in["edited"] = p.raw["made"], time.Now().Format(time.RFC3339Nano)
				show(in["content"], in, p)
			}
		}
		js(w, 200, map[string]any{"id": at(3)})
	case at(0) == "interactions":
		d.noted = append(d.noted, "answer "+at(1)+" "+string(raw))
		js(w, 200, map[string]any{"resource": map[string]any{"message": map[string]any{"id": d.id()}}})
	case at(0) == "webhooks":
		d.noted = append(d.noted, "later "+fmt.Sprint(in["content"]))
		js(w, 200, map[string]any{})
	default:
		d.Errorf("%s %s", r.Method, path)
		js(w, 404, map[string]any{})
	}
}

func (d *discord) gateway(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	ctx := r.Context()
	beat, beats := 0, 0
	d.do(func() { d.conns++; beat = d.beat })
	_ = c.Write(ctx, websocket.MessageText, fmt.Appendf(nil, `{"op":10,"d":{"heartbeat_interval":%d}}`, cmp.Or(beat, 5000)))
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var e struct {
			Op int
			D  json.RawMessage
		}
		_ = json.Unmarshal(b, &e)
		switch e.Op {
		case 1:
			beats++
			d.do(func() { d.beats = max(d.beats, beats) })
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"op":11}`))
		case 2:
			if !strings.Contains(string(e.D), dcKey) || !strings.Contains(string(e.D), `"intents":33281`) {
				_ = c.Close(4004, "no")
				return
			}
			d.mu.Lock()
			d.on = append(d.on, c)
			d.mu.Unlock()
			_ = c.Write(ctx, websocket.MessageText, []byte(`{"op":0,"s":1,"t":"READY","d":{}}`))
		}
	}
}

func (d *discord) write(who int, thread, text string, more ...any) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	if thread == "" {
		thread = dcMain
	}
	id := d.id()
	m := map[string]any{"id": id, "channel_id": thread, "type": 0, "content": text, "author": map[string]any{"id": strconv.Itoa(who), "username": "robin", "global_name": "Robin"}}
	for i := 0; i < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	d.written = append(d.written, m)
	for _, c := range d.channels {
		if c["id"] == thread {
			c["last_message_id"] = id
		}
	}
	if !d.deaf {
		live := map[string]any{"guild_id": dcServer}
		maps.Copy(live, m)
		d.send(map[string]any{"op": 0, "s": 2, "t": "MESSAGE_CREATE", "d": live})
	}
	return thread + "/" + id
}

func (d *discord) act(who, kind int, channel string, more map[string]any) {
	d.mu.Lock()
	defer d.mu.Unlock()
	more["id"], more["token"], more["type"], more["guild_id"], more["channel_id"] = d.id(), "tok/en", kind, dcServer, channel
	more["member"] = map[string]any{"user": map[string]any{"id": strconv.Itoa(who), "username": "robin"}}
	d.send(map[string]any{"op": 0, "s": 3, "t": "INTERACTION_CREATE", "d": more})
}

func (d *discord) press(who int, p *post, do string) {
	ch, id, _ := strings.Cut(p.id, "/")
	d.act(who, 3, ch, map[string]any{"message": map[string]any{"id": id}, "data": map[string]any{"custom_id": do}})
}

// ---- Slack

const (
	skKey  = "xoxb-1"
	skApp  = "xapp-1"
	skChat = "D1"
)

type slack struct{ place }

func (s *slack) ts() string {
	s.n++
	return fmt.Sprintf("%d.%06d", time.Now().Unix(), s.n)
}

func newSlack(t *testing.T) *slack {
	s := &slack{place{T: t, refuse: map[string]int{}, gone: map[string]bool{}}}
	n := testkit.NewNet(t)
	s.via, s.url = n.Transport(), n.Serve(t, s)
	t.Cleanup(s.drop)
	return s
}

func (s *slack) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/ws" {
		s.socket(w, r)
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	method := strings.TrimPrefix(r.URL.Path, "/api/")
	want := skKey
	if method == "apps.connections.open" {
		want = skApp
	}
	if r.Header.Get("Authorization") != "Bearer "+want || s.badKey {
		js(w, 200, map[string]any{"ok": false, "error": "invalid_auth"})
		return
	}
	if s.failing("500 " + method) {
		w.WriteHeader(500)
		return
	}
	if s.failing(method) {
		w.Header().Set("Retry-After", "0")
		js(w, 429, map[string]any{"ok": false, "error": "ratelimited"})
		return
	}
	in := map[string]any{}
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		_ = json.NewDecoder(r.Body).Decode(&in)
	} else {
		_ = r.ParseForm()
		for k := range r.Form {
			in[k] = r.Form.Get(k)
		}
	}
	str := func(k string) string { v, _ := in[k].(string); return v }
	show := func(p *post) {
		p.text, p.raw, p.buttons = str("text"), in, nil
		if n := units(p.text); n > 4000 {
			s.Errorf("a message of %d", n)
		}
		blocks, _ := in["blocks"].([]any)
		for _, b := range blocks {
			b := b.(map[string]any)
			if t, ok := b["text"].(map[string]any); ok && units(fmt.Sprint(t["text"])) > 3000 {
				s.Errorf("a block that's too long")
			}
			all, _ := b["elements"].([]any)
			for _, x := range all {
				p.buttons = append(p.buttons, fmt.Sprint(x.(map[string]any)["value"]))
			}
		}
	}
	no := func(why string) { js(w, 200, map[string]any{"ok": false, "error": why}) }
	switch method {
	case "auth.test":
		js(w, 200, map[string]any{"ok": true, "team_id": "T1", "user_id": "UBOT", "bot_id": "B1", "user": "yard", "url": "https://x.slack.com/"})
	case "apps.connections.open":
		js(w, 200, map[string]any{"ok": true, "url": "ws" + strings.TrimPrefix(s.url, "http") + "/ws?ticket=1"})
	case "users.info":
		js(w, 200, map[string]any{"ok": true, "user": map[string]any{"name": "robin", "real_name": "Robin"}})
	case "chat.postMessage":
		if s.gone[str("thread_ts")] {
			no("thread_not_found")
			return
		}
		p := &post{id: s.ts(), thread: str("thread_ts")}
		show(p)
		s.posts = append(s.posts, p)
		js(w, 200, map[string]any{"ok": true, "ts": p.id})
	case "chat.update":
		for _, p := range s.posts {
			if p.id == str("ts") {
				show(p)
				p.raw["edited"] = s.ts()
				js(w, 200, map[string]any{"ok": true})
				return
			}
		}
		no("message_not_found")
	case "chat.postEphemeral", "reactions.add":
		s.noted = append(s.noted, method+" "+str("text")+str("timestamp"))
		js(w, 200, map[string]any{"ok": true})
	case "conversations.history", "conversations.replies":
		out := []any{}
		for _, p := range s.posts {
			if p.id == str("latest") {
				m := map[string]any{"ts": p.id, "bot_id": "B1", "user": "UBOT"}
				if e, ok := p.raw["edited"]; ok {
					m["edited"] = map[string]any{"ts": e}
				}
				out = append(out, m)
			}
		}
		for _, m := range s.written {
			th, _ := m["thread_ts"].(string)
			if m["ts"].(string) > str("oldest") && th == str("ts") {
				out = append(out, m)
			}
		}
		js(w, 200, map[string]any{"ok": true, "messages": out})
	default:
		s.Errorf("%s", method)
		no("unknown_method")
	}
}

func (s *slack) socket(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	s.do(func() { s.conns++; s.on = append(s.on, c) })
	_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"type":"hello"}`))
	for {
		_, b, err := c.Read(r.Context())
		if err != nil {
			return
		}
		s.do(func() { s.noted = append(s.noted, "ack "+string(b)) })
	}
}

func (s *slack) write(who int, thread, text string, more ...any) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]any{"type": "message", "channel_type": "im", "channel": skChat, "user": "U" + strconv.Itoa(who), "text": text, "ts": s.ts()}
	if who != mine {
		m["channel"] = "D" + strconv.Itoa(who)
	}
	if thread != "" {
		m["thread_ts"] = thread
	}
	for i := 0; i < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	if who == mine {
		s.written = append(s.written, m)
	}
	if !s.deaf {
		s.send(map[string]any{"type": "events_api", "envelope_id": "e" + m["ts"].(string), "payload": map[string]any{"event": m}})
	}
	return m["ts"].(string)
}

func (s *slack) press(who int, p *post, do string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := map[string]any{"ts": p.id}
	if p.thread != "" {
		m["thread_ts"] = p.thread
	}
	ch := skChat
	if who != mine {
		ch = "D2"
	}
	s.send(map[string]any{"type": "interactive", "envelope_id": "b", "payload": map[string]any{"type": "block_actions", "trigger_id": "t", "user": map[string]any{"id": "U" + strconv.Itoa(who)}, "channel": map[string]any{"id": ch}, "message": m, "actions": []any{map[string]any{"value": do}}}})
}

// ---- what both do

type service interface {
	write(who int, thread, text string, more ...any) string
	press(who int, p *post, do string)
	find(text string) *post
	all() string
	drop()
	do(func())
}

type wired struct {
	*testing.T
	on    service
	p     *place
	slash string
	y     *yard
	set   *connectors.Set
	id    string
	svc   *Service
	start func()
	end   func()
}

// both runs a test over each service.
func both(t *testing.T, fn func(*wired)) {
	for _, name := range []string{"discord", "slack"} {
		t.Run(name, func(t *testing.T) { t.Parallel(); clocked(t, func(t *testing.T) { fn(newWired(t, name)) }) })
	}
}

func newWired(t *testing.T, name string) *wired {
	t.Helper()
	w := &wired{T: t}
	var src, k, second string
	if name == "discord" {
		d := newDiscord(t)
		w.on, w.p, w.slash, k = d, &d.place, "/", dcKey
		src = script(t, name, d.url, "discord.com", "*.discord.gg")
	} else {
		s := newSlack(t)
		w.on, w.p, w.slash, k, second = s, &s.place, "!", skKey, skApp
		src = script(t, name, s.url, "slack.com", "*.slack.com")
	}
	w.set = connectors.Open(t.TempDir())
	_, id, err := w.set.Add(src, "Work bot")
	if err == nil {
		err = w.set.SetKey(id, k, second)
	}
	if err == nil {
		err = w.set.SetTalk(id, connectors.Talk{Agents: []string{"web", "api"}, Act: true, Tell: true, Screen: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	w.id = id
	w.y = &yard{live: map[string]registry.Live{"web": {State: state.Idle}, "web/report": {State: state.Idle}, "api": {State: state.Working}, "secret": {State: state.Idle}}}
	home := t.TempDir()
	w.start = func() {
		ctx, cancel := context.WithCancel(context.Background())
		svc := Start(ctx, Config{Set: w.set, Agents: w.y, Computer: "Mac", Home: home, Wait: 1, Every: 10 * time.Millisecond, Via: w.p.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		w.svc, w.end = svc, func() { cancel(); svc.Wait() }
	}
	w.start()
	t.Cleanup(func() { w.end() })
	return w
}

func (w *wired) talk() connectors.TalkInfo {
	w.Helper()
	l, err := w.set.List()
	if err != nil {
		w.Fatal(err)
	}
	w.svc.Tell(l)
	return *l[0].Talk
}

func (w *wired) until(what string, ok func() bool) {
	w.Helper()
	for end := time.Now().Add(6 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	w.y.mu.Lock()
	defer w.y.mu.Unlock()
	w.Fatalf("never: %s\n%s\nsent %q did %q typed %+v; %+v", what, w.on.all(), w.y.sent, w.y.did, w.y.typed, w.talk())
}

func (w *wired) says(text string) *post {
	w.Helper()
	var p *post
	w.until("it says "+text, func() bool { p = w.on.find(text); return p != nil })
	return p
}

func (w *wired) sent(want string) {
	w.Helper()
	w.until("sent "+want, func() bool {
		w.y.mu.Lock()
		defer w.y.mu.Unlock()
		return len(w.y.sent) > 0 && w.y.sent[len(w.y.sent)-1] == want
	})
}

func (w *wired) count() int { w.y.mu.Lock(); defer w.y.mu.Unlock(); return len(w.y.sent) }

func (w *wired) pair() {
	w.Helper()
	in, err := w.svc.Pair(w.Context(), w.id)
	if err != nil {
		w.Fatal(err)
	}
	w.listens(0)
	w.on.write(mine, "", in.Code)
	w.says("It listens to you alone")
}

// listens waits for the connection after the first n to be ready: what's
// written before is nowhere to be read until the user is known.
func (w *wired) listens(n int) {
	w.Helper()
	w.until("it listens", func() bool {
		w.p.mu.Lock()
		more := w.p.conns > n
		w.p.mu.Unlock()
		r := w.svc.room(w.id)
		if !more || r == nil {
			return false
		}
		f := r.line.feed
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.stop != nil && f.ended == nil && f.at != ""
	})
}

func (w *wired) set1(change func(*connectors.Talk)) {
	w.Helper()
	t := w.talk().Talk
	change(&t)
	if err := w.set.SetTalk(w.id, t); err != nil {
		w.Fatal(err)
	}
	w.svc.Changed()
}

func TestWiredPairing(t *testing.T) {
	both(t, func(w *wired) {
		in, err := w.svc.Pair(w.Context(), w.id)
		if err != nil || !strings.HasPrefix(in.Code, "start ") || len(in.Code) < 16 || !strings.HasPrefix(in.Link, "https://") || in.How == "" {
			w.Fatalf("%+v %v", in, err)
		}
		if i := w.talk(); i.Code != in.Code || i.Until.IsZero() {
			w.until("the code is in the list", func() bool { return w.talk().Code == in.Code })
		}
		w.listens(0)
		for _, x := range []string{"start", "start ABCDEFGHJKLM", "@web steal", w.slash + "status"} {
			w.on.write(someone, "", x)
		}
		w.on.write(mine, "", strings.ToLower(in.Code)) // as a phone may write it
		w.says("It listens to you alone")
		w.on.write(someone, "", in.Code)
		w.on.write(someone, "", "@web steal")
		w.on.write(mine, "", "@web hi")
		w.sent("web: hi")
		if u := w.talk().User; w.count() != 1 || u == nil || !strings.Contains(u.ID, "77") || !strings.Contains(u.Name, "Robin") {
			w.Errorf("%q %+v", w.y.sent, u)
		}
		// A few wrong codes, and it's over.
		w.p.mu.Lock()
		n := w.p.conns
		w.p.mu.Unlock()
		if err := w.svc.Unpair(w.id); err != nil {
			w.Fatal(err)
		}
		if in, err = w.svc.Pair(w.Context(), w.id); err != nil {
			w.Fatal(err)
		}
		w.listens(n)
		for i := range 10 {
			w.on.write(someone, "", fmt.Sprint("start GUESS", i))
		}
		w.until("it gives up", func() bool { return w.talk().Code == "" })
		w.on.write(someone, "", in.Code)
		time.Sleep(50 * time.Millisecond)
		if w.talk().User != nil {
			w.Error("somebody guessed on")
		}
	})
}

// A connection is kept by a heartbeat as often as Discord wants one.
func TestDiscordBeats(t *testing.T) { clocked(t, testDiscordBeats) }

func testDiscordBeats(t *testing.T) {
	w := newWired(t, "discord")
	d := w.on.(*discord)
	d.do(func() { d.beat = 300 })
	if _, err := w.svc.Pair(w.Context(), w.id); err != nil { // it connects
		t.Fatal(err)
	}
	w.until("three on one connection", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return d.beats >= 3 })
}

// Each way to say who it's for.
func TestWiredWriting(t *testing.T) {
	both(t, func(w *wired) {
		w.pair()
		w.on.write(mine, "", w.slash+"web fix the <bug>")
		if w.slash == "!" {
			w.sent("web: fix the <bug>")
		} else {
			w.sent("web: fix the <bug>")
		}
		// An answer, styled as the service has it.
		w.y.do(func() {
			w.y.tasks[0].Status, w.y.tasks[0].Summary = wire.TaskCompleted, "**Done** & `ok`\n\n```\nif a < b\n```"
		})
		p := w.says("Done")
		want := "**Done** & `ok`"
		if w.slash == "!" {
			want = "*Done* &amp; `ok`"
		}
		if !strings.Contains(p.text, want) {
			w.Errorf("%q", p.text)
		}
		// Its name alone, then what it's to do.
		w.on.write(mine, "", w.slash+"web_report")
		w.says("Your next message here goes to web/report.")
		w.on.write(mine, "", "@api not that one")
		w.sent("api: not that one")
		w.on.write(mine, "", w.slash+"web_report")
		w.until("asked again", func() bool { return strings.Count(w.on.all(), "goes to web/report.") == 2 })
		w.on.write(mine, "", "the figures")
		w.sent("web/report: the figures")
		// No name: a button for each.
		w.on.write(mine, "", "who does this?")
		p = w.says("Who is that for?")
		if len(p.buttons) != 3 {
			w.Fatalf("%q", p.buttons)
		}
		w.on.press(someone, p, "to:0")
		w.on.press(mine, p, "to:0")
		w.sent("api: who does this?")
		if x := w.says("That's for api."); x.id != p.id || len(x.buttons) != 0 {
			w.Errorf("%+v", x)
		}
		w.on.press(mine, p, "to:1") // once
		// Long ones, in parts.
		w.y.do(func() {
			x := &w.y.tasks[len(w.y.tasks)-1]
			x.Status, x.Summary = wire.TaskCompleted, strings.Repeat("a line of it\n", 4000)+"the end"
		})
		w.says("The rest is in agentyard")
		w.on.write(mine, "", w.slash+"status")
		w.says("web/report: idle")
		w.on.write(mine, "", "@nobody x")
		w.says("There's no agent nobody")
		if n := w.count(); n != 4 {
			w.Errorf("%d: %q", n, w.y.sent)
		}
	})
}

// What was written while the connection was down, or while it was off, comes
// through once.
func TestWiredCatchesUp(t *testing.T) {
	both(t, func(w *wired) {
		w.pair()
		w.on.write(mine, "", "@web one")
		w.sent("web: one")
		w.p.do(func() { w.p.deaf = true })
		w.on.write(mine, "", "@web two")
		w.on.write(someone, "", "@web no")
		w.p.do(func() { // and the first look at what was missed fails
			w.p.deaf = false
			w.p.refuse["500 conversations.history"], w.p.refuse["500 /guilds/"+dcServer+"/channels"] = 1, 1
		})
		w.on.drop()
		w.sent("web: two")
		w.on.write(mine, "", "@web three")
		w.sent("web: three")
		w.end()
		w.p.do(func() { w.p.on = nil })
		w.on.write(mine, "", "@web four")
		w.on.write(mine, "", "@web five")
		w.start()
		w.sent("web: five")
		w.on.drop()
		w.on.write(mine, "", "@web six")
		w.sent("web: six")
		time.Sleep(100 * time.Millisecond)
		if got := strings.Join(w.y.sent, ","); got != "web: one,web: two,web: three,web: four,web: five,web: six" {
			w.Errorf("%s", got)
		}
		if i := w.talk(); i.Trouble != "" || !i.On {
			w.Errorf("%+v", i)
		}
	})
}

// A prompt, answered with a button, in the agent's topic.
func TestWiredTopics(t *testing.T) {
	both(t, func(w *wired) {
		w.pair()
		w.set1(func(t *connectors.Talk) { t.Topics = true })
		at := map[string]string{}
		for _, a := range []string{"web", "api", "web/report"} {
			at[a] = w.says("What you write here goes to " + a + ".").thread
			if at[a] == "" {
				w.Fatalf("%s has none\n%s", a, w.on.all())
			}
		}
		w.on.write(mine, at["web/report"], "in its topic")
		w.sent("web/report: in its topic")
		w.y.do(func() {
			w.y.screen = []string{"Run this? ```x```", "❯ 1. Yes", "  2. No"}
			w.y.live["web"] = registry.Live{State: state.Blocked}
		})
		p := w.says("web needs you")
		if p.thread != at["web"] || !slices.Contains(p.buttons, "key:1") || !strings.Contains(p.text, "Yes") {
			w.Errorf("%+v", p)
		}
		w.on.press(mine, p, "key:1")
		w.says("web goes on.")
		if len(w.y.typed) != 1 || w.y.typed[0].Text != "1" {
			w.Errorf("%+v", w.y.typed)
		}
		// One that's gone is made again.
		w.p.do(func() { w.p.gone[at["web/report"]] = true })
		w.y.do(func() {
			x := &w.y.tasks[len(w.y.tasks)-1]
			x.Status, x.Summary = wire.TaskCompleted, "after all"
		})
		w.says("after all")
		w.until("a new topic", func() bool { return strings.Count(w.on.all(), "goes to web/report.") == 2 })
	})
}

func TestWiredTrouble(t *testing.T) {
	both(t, func(w *wired) {
		w.pair()
		// Too much at once.
		w.p.do(func() { w.p.refuse["chat.postMessage"], w.p.refuse["/channels/"+dcMain+"/messages"] = 1, 1 })
		w.on.write(mine, "", w.slash+"status")
		w.says("api: working")
		// A key that's taken back.
		w.p.do(func() { w.p.badKey = true })
		w.on.drop()
		w.until("it says so", func() bool { i := w.talk(); return !i.On && strings.Contains(i.Trouble, "any more. Sign out") })
		w.p.do(func() { w.p.badKey = false })
		w.end()
		w.start()
		w.until("it's back", func() bool { return w.talk().On })
		// Anything else that arrives is no reason to stop.
		w.p.do(func() {
			for _, x := range []any{map[string]any{"type": "x"}, map[string]any{"op": 0, "t": "TYPING_START", "d": map[string]any{}}, map[string]any{"op": 0, "t": "MESSAGE_CREATE", "d": map[string]any{"id": "5", "type": 0, "channel_id": dcMain, "guild_id": dcServer, "author": map[string]any{"id": "77", "bot": true}, "content": "@web no"}}} {
				w.p.send(x)
			}
		})
		w.on.write(mine, "", "@web still there")
		w.sent("web: still there")
	})
}

// Where both can listen at once, the computer's mark in the chat keeps the
// other one from it.
func TestWiredStandsIn(t *testing.T) {
	both(t, func(w *wired) {
		w.end()
		const gone = time.Second
		box := &yard{live: map[string]registry.Live{"far": {State: state.Idle}}}
		ctx, cancel := context.WithCancel(context.Background())
		b := Start(ctx, Config{Set: connectors.Open(w.TempDir()), Home: w.TempDir(), Agents: box, Wait: 1, Every: 10 * time.Millisecond, Gone: gone, Via: w.p.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		w.Cleanup(func() { cancel(); b.Wait() })
		var mu sync.Mutex
		cut := false
		home := w.TempDir()
		w.start = func() {
			ctx, cancel := context.WithCancel(context.Background())
			svc := Start(ctx, Config{Set: w.set, Agents: w.y, Computer: "Mac", Home: home, Wait: 1, Every: 10 * time.Millisecond, Gone: gone, Via: w.p.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Hand: func(_ context.Context, _ string, s Stand) (Stood, error) {
					mu.Lock()
					defer mu.Unlock()
					if cut {
						return Stood{}, errors.New("the link is down")
					}
					raw, _ := json.Marshal(s)
					var x Stand
					_ = json.Unmarshal(raw, &x)
					return b.Stand("mac", x)
				}})
			w.svc, w.end = svc, func() { cancel(); svc.Wait() }
		}
		w.start()
		w.y.do(func() { w.y.live["far@box"] = registry.Live{State: state.Idle} })
		w.pair()
		w.set1(func(t *connectors.Talk) { t.Agents, t.Standby = []string{"web", "far@box"}, "box" })
		mark := w.says("While Mac is away, box answers here.")
		time.Sleep(gone / 2)
		standing := func() (on bool, why string) {
			b.sync.Lock()
			defer b.sync.Unlock()
			for _, x := range b.stands {
				if x.room != nil {
					x.room.mu.Lock()
					defer x.room.mu.Unlock()
					return x.room.on, x.room.trouble
				}
			}
			return false, ""
		}
		// The two can't reach each other, and both the service.
		mu.Lock()
		cut = true
		mu.Unlock()
		w.until("the computer says it's there", func() bool { return w.on.find("answers here itself") != nil })
		if p := w.on.find("answers here itself"); p.id != mark.id {
			w.Errorf("%+v", p)
		}
		w.until("the other one lets it", func() bool { on, why := standing(); return !on && strings.Contains(why, "Mac listens itself") })
		w.on.write(mine, "", "@web hello")
		w.sent("web: hello")
		time.Sleep(gone)
		box.mu.Lock()
		if len(box.sent) > 0 || len(w.y.sent) != 1 {
			w.Errorf("%q %q", box.sent, w.y.sent)
		}
		box.mu.Unlock()
	})
}

// The computer goes away, and the other one has all that was written since.
func TestWiredStandsInAlone(t *testing.T) {
	both(t, func(w *wired) {
		w.pair()
		w.end()
		r := newRoom(w.svc, func() connectors.Chat { c, _ := w.set.Chats(); return c[0] }(), pairing{})
		if r.line.err != nil {
			w.Fatal(r.line.err)
		}
		c := r.chat()
		box := &yard{live: map[string]registry.Live{"far": {State: state.Idle}}}
		ctx, cancel := context.WithCancel(context.Background())
		const gone = 300 * time.Millisecond
		b := Start(ctx, Config{Set: connectors.Open(w.TempDir()), Home: w.TempDir(), Agents: box, Wait: 1, Every: 10 * time.Millisecond, Gone: gone, Via: w.p.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		w.Cleanup(func() { cancel(); b.Wait() })
		c.Talk.Agents = append(c.Talk.Agents, "far@box")
		at, err := json.Marshal(kept{Bot: map[string]string{"/": "9", "!": "T1-UBOT"}[w.slash], User: c.Talk.User.ID + " " + c.Talk.User.Bot, Next: r.next(w)})
		if err != nil {
			w.Fatal(err)
		}
		if _, err := b.Stand("mac", Stand{ID: c.ID, Name: c.Name, Key: c.Key, Second: c.Second, Source: c.Source, Computer: "Mac", Host: "box", Talk: c.Talk, Away: []string{"web"}, State: at}); err != nil {
			w.Fatal(err)
		}
		w.on.write(mine, "", "@far@box go")
		w.until("box has it", func() bool { box.mu.Lock(); defer box.mu.Unlock(); return slices.Equal(box.sent, []string{"far: go"}) })
	})
}

func (r *room) next(w *wired) spot {
	_, at, err := r.line.Next(w.Context(), "", time.Second)
	if err != nil {
		w.Fatal(err)
	}
	r.line.Rest()
	w.p.do(func() { w.p.on = nil })
	return spot(at)
}

// Discord has real names to tag, commands with suggestions, and others on the
// server.
func TestDiscordOwn(t *testing.T) { clocked(t, testDiscordOwn) }

func testDiscordOwn(t *testing.T) {
	w := newWired(t, "discord")
	d := w.on.(*discord)
	w.pair()
	role := func(name string) (id string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		for _, r := range d.roles {
			if r["name"] == name && r["mentionable"] == true {
				id = r["id"].(string)
			}
		}
		return id
	}
	w.until("roles", func() bool { return role("web") != "" && role("api") != "" && role("web/report") != "" })
	if role("secret") != "" {
		t.Error("an agent that isn't in the chat has a role")
	}
	d.write(mine, "", "<@&"+role("web/report")+"> <@&"+role("web")+"> both of you")
	w.until("both", func() bool { return w.count() == 2 })
	if got := strings.Join(w.y.sent, ","); got != "web/report: both of you,web: both of you" {
		t.Errorf("%s", got)
	}
	d.write(mine, "", "<@9> <@&"+role("api")+">, and you")
	w.sent("api: and you")
	// In another channel, what names nobody isn't for it.
	d.write(mine, "1002", "just talking")
	d.write(mine, "1002", "@web here too")
	w.sent("web: here too")
	if strings.Contains(d.all(), "[1002] Who is that for") {
		t.Error("it meddles")
	}
	// Commands.
	d.mu.Lock()
	names := []string{}
	for _, c := range d.commands {
		names = append(names, fmt.Sprint(c["name"]))
	}
	d.mu.Unlock()
	if !slices.Contains(names, "ask") || !slices.Contains(names, "status") {
		t.Errorf("%q", names)
	}
	opt := func(name, value string, now bool) map[string]any {
		return map[string]any{"name": name, "value": value, "focused": now}
	}
	d.act(mine, 4, dcMain, map[string]any{"data": map[string]any{"name": "ask", "options": []any{opt("agent", "REP", true)}}})
	w.until("suggestions", func() bool { return strings.Contains(d.all(), `"choices":[{"name":"web/report"`) })
	d.act(someone, 4, dcMain, map[string]any{"data": map[string]any{"name": "ask", "options": []any{opt("agent", "", true)}}})
	w.until("none for others", func() bool { return strings.Contains(d.all(), `"choices":[]`) })
	d.act(mine, 2, dcMain, map[string]any{"data": map[string]any{"name": "ask", "options": []any{opt("agent", "api", false), opt("message", "by command", false)}}})
	w.sent("api: by command")
	d.act(someone, 2, dcMain, map[string]any{"data": map[string]any{"name": "ask", "options": []any{opt("agent", "api", false), opt("message", "steal", false)}}})
	w.until("no for others", func() bool { return strings.Contains(d.all(), "listens to somebody else") })
	d.act(mine, 2, dcMain, map[string]any{"data": map[string]any{"name": "screen", "options": []any{opt("agent", "web", false)}}})
	w.says("**web**")
	// An agent that's let go: its role goes.
	w.set1(func(t *connectors.Talk) { t.Agents = []string{"web"} })
	w.until("its role goes", func() bool { return role("api") == "" && role("web") != "" })
	if n := w.count(); n != 5 {
		t.Errorf("%q", w.y.sent)
	}
	// The channel it's in is deleted.
	d.do(func() { d.gone[dcMain] = true })
	d.write(mine, "", "/status")
	w.until("it says so", func() bool { return strings.Contains(w.talk().Trouble, "the channel you connected it in is gone") })
}

// Somebody tags an agent while the roles are still being made.
func TestDiscordTaggedAtOnce(t *testing.T) { clocked(t, testDiscordTaggedAtOnce) }

func testDiscordTaggedAtOnce(t *testing.T) {
	w := newWired(t, "discord")
	d := w.on.(*discord)
	w.pair()
	w.until("roles", func() bool { d.mu.Lock(); defer d.mu.Unlock(); return len(d.roles) >= 3 })
	time.Sleep(50 * time.Millisecond) // the names are looked up again after that
	d.do(func() {
		d.made = func(role map[string]any) {
			if role["name"] == "secret" {
				d.write(mine, "", "<@&"+role["id"].(string)+"> hi")
				time.Sleep(100 * time.Millisecond)
			}
		}
	})
	w.set1(func(t *connectors.Talk) { t.Agents = append(t.Agents, "secret") })
	w.sent("secret: hi")
}

func TestSlackOwn(t *testing.T) { clocked(t, testSlackOwn) }

func testSlackOwn(t *testing.T) {
	w := newWired(t, "slack")
	s := w.on.(*slack)
	w.pair()
	id := s.write(mine, "", "@web look at &lt;this&gt; &amp; <https://a.example.com/x|a.example.com/x>")
	w.sent("web: look at <this> & https://a.example.com/x")
	w.until("it's marked", func() bool { return strings.Contains(s.all(), "reactions.add "+id) })
	if !strings.Contains(s.all(), `"envelope_id":"e`+id) {
		t.Error("it isn't acknowledged")
	}
	w.y.do(func() { w.y.tasks[0].Status, w.y.tasks[0].Summary = wire.TaskCompleted, "seen" })
	p := w.says("seen")
	s.write(mine, p.id, "and more") // a thread on its answer
	w.sent("web: and more")
	s.write(mine, "", "edited", "subtype", "message_changed")
	s.write(mine, "", "a bot's", "bot_id", "B7")
	time.Sleep(50 * time.Millisecond)
	if w.count() != 2 {
		t.Errorf("%q", w.y.sent)
	}
	// Without its second key it isn't run, and says what it lacks.
	if err := w.set.SetKey(w.id, skKey, ""); err != nil {
		t.Fatal(err)
	}
	w.svc.Changed()
	if i := w.talk(); i.Lacks != "App-level token" || i.On {
		t.Errorf("%+v", i)
	}
}
