package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

var htmlStyle = style{escape, [2]string{"<b>", "</b>"}, [2]string{"<code>", "</code>"}, [2]string{"<pre>", "</pre>"}}

const mostText = 3600

// clocked runs a test on a clock of its own: it goes on by itself once all
// wait, so a slow machine has the time it needs. The clock begins in 2000,
// before there was a Discord to number its messages by it.
func clocked(t *testing.T, fn func(t *testing.T)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		time.Sleep(time.Until(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)))
		fn(t)
	})
}

const (
	key     = "123:abc"
	mine    = 77
	someone = 88
)

// script is a plugin in testdata, a copy of agentyard-plugins', or in the folder
// AGENTYARD_PLUGINS, for a service that's on this computer.
func script(t *testing.T, name, url string, hosts ...string) string {
	t.Helper()
	file := filepath.Join("testdata", name+".lua")
	if dir := os.Getenv("AGENTYARD_PLUGINS"); filepath.IsAbs(dir) {
		file = filepath.Join(dir, name, name+".lua")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, h := range hosts {
		out = strings.ReplaceAll(strings.ReplaceAll(out, "https://"+h, url), `"`+h+`"`, `"`+strings.TrimPrefix(url, "http://")+`"`)
	}
	return strings.ReplaceAll(out, url+"/oauth2", "https://service.example.com/oauth2")
}

// server is a stand-in for Telegram.
type server struct {
	t  *testing.T
	mu sync.Mutex

	topics   bool
	loose    bool
	updates  []map[string]any
	n        int              // the last message
	threads  int              // the last topic
	gone     map[int]bool     // topics that were deleted
	msgs     []map[string]any // sent, with "id" and "edits"
	pressed  []string
	seen     int
	refuse   map[string]string // method → "code description"
	bot      int
	commands int
	polls    int
	fights   int
	via      http.RoundTripper
}

func newServer(t *testing.T) (*server, string) {
	s := &server{t: t, topics: true, n: 100, threads: 500, gone: map[int]bool{}, refuse: map[string]string{}, bot: 9}
	n := testkit.NewNet(t)
	s.via = n.Transport()
	return s, n.Serve(t, http.HandlerFunc(s.serve))
}

func (s *server) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	method, ok := strings.CutPrefix(r.URL.Path, "/bot"+key+"/")
	if !ok {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`)
		return
	}
	var in map[string]any
	_ = json.NewDecoder(r.Body).Decode(&in)
	yes := func(v any) { _ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": v}) }
	no := func(code int, text string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": code, "description": text, "parameters": map[string]any{"retry_after": 0}})
	}
	s.mu.Lock()
	if x := s.refuse[method]; x != "" {
		s.mu.Unlock()
		code, text, _ := strings.Cut(x, " ")
		n, _ := strconv.Atoi(code)
		no(n, text)
		return
	}
	s.mu.Unlock()
	num := func(k string) int { f, _ := in[k].(float64); return int(f) }
	switch method {
	case "getUpdates": // a later one ends an earlier one
		s.mu.Lock()
		s.polls++
		me := s.polls
		s.mu.Unlock()
		for range 40 {
			s.mu.Lock()
			if s.polls != me {
				s.fights++
				s.mu.Unlock()
				no(409, "Conflict: terminated by other getUpdates request; make sure that only one bot instance is running")
				return
			}
			s.updates = slices.DeleteFunc(s.updates, func(u map[string]any) bool { return u["update_id"].(int) < num("offset") })
			got := slices.Clone(s.updates)
			s.mu.Unlock()
			if len(got) > 0 {
				yes(got)
				return
			}
			select {
			case <-r.Context().Done():
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		yes([]any{})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch method {
	case "getMe":
		yes(map[string]any{"id": s.bot, "is_bot": true, "username": "yard_bot", "has_topics_enabled": s.topics, "allows_users_to_create_topics": s.loose})
	case "sendMessage":
		if th := num("message_thread_id"); th != 0 && s.gone[th] {
			no(400, "Bad Request: message thread not found")
			return
		}
		if units(fmt.Sprint(in["text"])) > 4096+400 {
			s.t.Errorf("a message of %d", units(fmt.Sprint(in["text"])))
		}
		s.n++
		in["id"] = s.n
		s.msgs = append(s.msgs, in)
		yes(map[string]any{"message_id": s.n})
	case "editMessageText":
		for _, m := range s.msgs {
			if m["id"] == num("message_id") {
				m["text"], m["reply_markup"] = in["text"], in["reply_markup"]
				yes(true)
				return
			}
		}
		no(400, "Bad Request: message to edit not found")
	case "createForumTopic":
		s.threads++
		s.msgs = append(s.msgs, map[string]any{"id": 0, "topic": in["name"], "message_thread_id": float64(s.threads), "text": ""})
		yes(map[string]any{"message_thread_id": s.threads})
	case "sendChatAction":
		s.seen++
		yes(true)
	case "answerCallbackQuery":
		s.pressed = append(s.pressed, fmt.Sprint(in["text"]))
		yes(true)
	case "setMyCommands":
		s.commands++
		yes(true)
	default:
		no(404, "Not Found")
	}
}

func (s *server) put(from int, kind string, v map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	v["from"] = map[string]any{"id": from, "first_name": "P"}
	s.updates = append(s.updates, map[string]any{"update_id": s.n, kind: v})
}

func (s *server) write(from int, text string, more ...any) int {
	s.mu.Lock()
	s.n++
	id := s.n
	s.mu.Unlock()
	m := map[string]any{"message_id": id, "text": text, "chat": map[string]any{"id": from, "type": "private"}}
	for i := 0; i < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	s.put(from, "message", m)
	return id
}

func (s *server) press(from, id int, do string) {
	s.put(from, "callback_query", map[string]any{"id": "p", "data": do, "message": map[string]any{"message_id": id, "chat": map[string]any{"id": from, "type": "private"}}})
}

func (s *server) find(text string) (id int, m map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range slices.Backward(s.msgs) {
		if strings.Contains(fmt.Sprint(x["text"]), text) {
			return x["id"].(int), x
		}
	}
	return 0, nil
}

func (s *server) all() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, x := range s.msgs {
		out = append(out, fmt.Sprintf("%v [%v] %v %v", x["id"], x["message_thread_id"], x["text"], x["reply_markup"]))
	}
	return strings.Join(out, "\n")
}

// yard is a stand-in for the daemon.
type yard struct {
	mu     sync.Mutex
	live   map[string]registry.Live
	tasks  []wire.Task
	sent   []string
	did    []string
	screen []string
	typed  []wire.PromptAnswer
	git    vcs.Status
	deaf   bool // other machines don't answer
}

func (y *yard) do(fn func()) { y.mu.Lock(); defer y.mu.Unlock(); fn() }

func (y *yard) Live(context.Context) (map[string]registry.Live, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	out := map[string]registry.Live{}
	maps.Copy(out, y.live)
	return out, nil
}

func (y *yard) Tasks() []wire.Task {
	y.mu.Lock()
	defer y.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(y.tasks), func(t wire.Task) bool { return strings.Contains(t.TaskID, "@") })
}

func (y *yard) TaskDetail(id string) (wire.Task, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	for _, t := range y.tasks {
		if t.TaskID == id {
			return t, nil
		}
	}
	return wire.Task{}, errors.New("no task " + id)
}

func (y *yard) SendFromUser(to, message string) (wire.Task, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.sent = append(y.sent, to+": "+message)
	id := fmt.Sprintf("t-%d", len(y.tasks)+1)
	if _, host, far := strings.Cut(to, "@"); far {
		id += "@" + host
	}
	t := wire.Task{TaskID: id, From: broker.UserSender, To: to, Status: wire.TaskSubmitted, Message: message}
	y.tasks = append(y.tasks, t)
	return t, nil
}

func (y *yard) settle(verb, id, status string) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	y.did = append(y.did, verb+" "+id)
	for i := range y.tasks {
		if y.tasks[i].TaskID == id {
			y.tasks[i].Status, y.tasks[i].Held = status, ""
			return nil
		}
	}
	return errors.New("no task " + id)
}

func (y *yard) Decide(_ context.Context, id, what string) error {
	return y.settle(what, id, map[string]string{"approve": wire.TaskWorking, "deny": wire.TaskFailed, "accept": wire.TaskWorking, "defer": wire.TaskSubmitted}[what])
}

func (y *yard) Held(_ context.Context, hosts []string) map[string][]wire.Task {
	y.mu.Lock()
	defer y.mu.Unlock()
	out := map[string][]wire.Task{}
	for _, h := range hosts {
		if y.deaf {
			continue
		}
		out[h] = []wire.Task{}
		for _, t := range y.tasks {
			if strings.HasSuffix(t.TaskID, "@"+h) && t.Held != "" {
				out[h] = append(out[h], t)
			}
		}
	}
	return out
}

func (y *yard) Changes(context.Context, string) (vcs.Status, error) { return y.git, nil }

func (y *yard) Steer(_ context.Context, agent, what string) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if what == "interrupt" && y.live[agent].State != state.Working {
		return errors.New(agent + " isn't working on anything now")
	}
	y.did = append(y.did, what+" "+agent)
	return nil
}

func (y *yard) shown() string { return strings.Join(y.screen, "|") }

func (y *yard) Prompt(_ context.Context, agent string) (wire.Prompt, error) {
	y.mu.Lock()
	defer y.mu.Unlock()
	p := wire.Prompt{Lines: slices.Clone(y.screen)}
	if y.live[agent].State == state.Blocked {
		p.Shown = y.shown()
	}
	return p, nil
}

func (y *yard) AnswerPrompt(_ context.Context, p wire.PromptAnswer) error {
	y.mu.Lock()
	defer y.mu.Unlock()
	if p.Shown != y.shown() {
		return broker.ErrPromptMoved
	}
	y.typed = append(y.typed, p)
	if p.Text == "1" || p.Key == "enter" {
		y.live[p.Agent] = registry.Live{State: state.Working}
	}
	return nil
}

type rig struct {
	*testing.T
	tg    *server
	y     *yard
	set   *connectors.Set
	svc   *Service
	id    string
	start func()
	end   func()
}

func (r *rig) until(what string, ok func() bool) {
	r.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	i := r.info()
	r.Fatalf("never: %s\n%s\nsent %q did %q; trouble %q note %q", what, r.tg.all(), r.y.sent, r.y.did, i.Trouble, i.Note)
}

func (r *rig) says(text string) int {
	r.Helper()
	id := 0
	r.until("it says "+text, func() bool { id, _ = r.tg.find(text); return id != 0 })
	return id
}

func (r *rig) quiet() { time.Sleep(60 * time.Millisecond) }

func newRig(t *testing.T, wait time.Duration, pair bool) *rig {
	t.Helper()
	tg, url := newServer(t)
	set := connectors.Open(t.TempDir())
	_, id, err := set.Add(script(t, "telegram", url, "api.telegram.org"), "Work bot")
	if err == nil {
		err = set.SetKey(id, key, "")
	}
	if err == nil {
		err = set.SetTalk(id, connectors.Talk{Agents: []string{"web", "api", "far@box"}, Act: true, Tell: true, Screen: true, Topics: true})
	}
	if err != nil {
		t.Fatal(err)
	}
	y := &yard{live: map[string]registry.Live{"web": {State: state.Idle}, "web/report": {State: state.Idle}, "web/report#2": {State: state.Idle}, "api": {State: state.Working}, "secret": {State: state.Idle}, "far@box": {State: state.Idle}}}
	r := &rig{T: t, tg: tg, y: y, set: set, id: id}
	r.start = func() {
		ctx, cancel := context.WithCancel(context.Background())
		svc := Start(ctx, Config{Set: set, Agents: y, Computer: "Mac", Home: t.TempDir(), Wait: max(wait, 1), Every: 10 * time.Millisecond, Via: tg.via, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		r.svc, r.end = svc, func() { cancel(); svc.Wait() }
	}
	r.start()
	t.Cleanup(func() { r.end() })
	if pair {
		r.pair(mine)
	}
	return r
}

func (r *rig) link() string {
	r.Helper()
	l, err := r.svc.Pair(r.Context(), r.id)
	if err != nil {
		r.Fatal(err)
	}
	_, code, ok := strings.Cut(l.Link, "https://t.me/yard_bot?start=")
	if !ok {
		r.Fatal(l)
	}
	return code
}

func (r *rig) pair(who int) {
	r.Helper()
	r.tg.write(who, "/start "+r.link())
	r.says("It listens to you alone")
}

func (r *rig) info() connectors.TalkInfo {
	r.Helper()
	l, err := r.set.List()
	if err != nil {
		r.Fatal(err)
	}
	r.svc.Tell(l)
	return *l[0].Talk
}

// Only who opens the link is listened to, once.
func TestPairing(t *testing.T) { clocked(t, testPairing) }

func testPairing(t *testing.T) {
	r := newRig(t, 0, false)
	r.tg.write(someone, "@web hello")
	r.quiet()
	if len(r.tg.updates) != 1 {
		t.Error("it listens with nobody to listen to")
	}
	code := r.link()
	for _, x := range []string{"/start", "/start " + code[:len(code)-1], "/start x", "@web hello", "/status"} {
		r.tg.write(someone, x)
	}
	r.tg.put(mine, "message", map[string]any{"message_id": 5, "text": "/start " + code, "chat": map[string]any{"id": -5, "type": "group"}})
	r.until("it read them", func() bool { r.tg.mu.Lock(); defer r.tg.mu.Unlock(); return len(r.tg.updates) == 0 })
	if all := r.tg.all(); all != "" {
		t.Fatalf("a stranger, or a group, gets an answer:\n%s", all)
	}
	if i := r.info(); i.Link == "" || i.User != nil {
		t.Errorf("%+v", i)
	}
	r.tg.write(mine, "/start "+code)
	r.says("agentyard on Mac")
	i := r.info()
	if i.User == nil || i.User.ID != "77" || i.Link != "" || !i.On || i.Bot != "@yard_bot" {
		t.Errorf("%+v", i)
	}
	r.tg.write(someone, "/start "+code) // used up
	r.tg.write(someone, "@web steal")
	r.tg.write(mine, "@web hi")
	r.until("the user's message", func() bool { r.y.mu.Lock(); defer r.y.mu.Unlock(); return len(r.y.sent) == 1 })
	if r.y.sent[0] != "web: hi" || r.info().User.ID != "77" {
		t.Errorf("%q %+v", r.y.sent, r.info().User)
	}
	if err := r.svc.Unpair(r.id); err != nil {
		t.Fatal(err)
	}
	r.tg.write(mine, "@web again")
	r.quiet()
	if len(r.y.sent) != 1 || r.info().On {
		t.Error("it still listens")
	}
}

func TestWriting(t *testing.T) { clocked(t, testWriting) }

func testWriting(t *testing.T) {
	r := newRig(t, 0, true)
	sent := func(want ...string) {
		t.Helper()
		r.until("sent", func() bool { r.y.mu.Lock(); defer r.y.mu.Unlock(); return len(r.y.sent) >= len(want) })
		r.quiet()
		r.y.do(func() {
			if !slices.Equal(r.y.sent, want) {
				t.Fatalf("sent %q, want %q", r.y.sent, want)
			}
			r.y.sent = nil
		})
	}
	r.tg.write(mine, "@web fix\nthe login")
	sent("web: fix\nthe login")
	r.tg.write(mine, "@API, @web/report: both of you")
	sent("api: both of you", "web/report: both of you")
	r.tg.write(mine, "@far@box hi")
	sent("far@box: hi")
	for text, says := range map[string]string{"no name": "Who is that for?", "@secret hi": "no agent secret", "@web/report#2 hi": "no agent web/report#2", "@web": "Say what web should do"} {
		r.tg.write(mine, text)
		r.says(says)
	}
	if strings.Contains(r.tg.all(), "secret,") || strings.Contains(r.tg.all(), ", secret") {
		t.Error("it names an agent that isn't for this bot")
	}
	sent()
	// A topic is an agent's.
	r.until("topics", func() bool { return strings.Count(r.tg.all(), "What you write here goes to") == 4 })
	_, m := r.tg.find("goes to web/report.")
	th := int(m["message_thread_id"].(float64))
	id := r.tg.write(mine, "do it", "message_thread_id", th, "reply_to_message", map[string]any{"message_id": 3, "forum_topic_created": map[string]any{}})
	sent("web/report: do it")
	r.y.do(func() {
		x := &r.y.tasks[len(r.y.tasks)-1]
		x.Status, x.Summary, x.Artifacts = wire.TaskCompleted, "It's **done** in `a<b>.go`", &wire.Artifacts{Commit: "abc"}
	})
	_, m = r.until2("<b>done</b> in <code>a&lt;b&gt;.go</code>\n\nCommit <code>abc</code>")
	if m["message_thread_id"] != float64(th) || fmt.Sprint(m["reply_parameters"]) != fmt.Sprintf("map[allow_sending_without_reply:true message_id:%d]", id) || fmt.Sprint(m["link_preview_options"]) != "map[is_disabled:true]" {
		t.Errorf("%v", m)
	}
	// In the one chat an answer says whose it is, and a reply to it goes there.
	r.tg.write(mine, "@api go")
	sent("api: go")
	r.y.do(func() {
		x := &r.y.tasks[len(r.y.tasks)-1]
		x.Status, x.Error = wire.TaskFailed, "no disk"
	})
	aid, _ := r.until2("<b>api:</b> That didn't work: no disk")
	r.tg.write(mine, "try again", "reply_to_message", map[string]any{"message_id": aid})
	sent("api: try again")
	// So does what follows in a thread the user began with its name.
	r.tg.write(mine, "@web begin", "message_thread_id", 777)
	sent("web: begin")
	r.tg.write(mine, "and go on", "message_thread_id", 777)
	sent("web: and go on")
	// A task on another machine is looked at there.
	r.tg.write(mine, "@far@box go")
	sent("far@box: go")
	r.y.do(func() {
		x := &r.y.tasks[len(r.y.tasks)-1]
		x.Status, x.Summary = wire.TaskCompleted, "far done"
	})
	r.says("<b>far@box:</b> far done")
	// A topic the user deleted: the answer comes all the same.
	r.tg.write(mine, "last", "message_thread_id", th)
	sent("web/report: last")
	r.tg.mu.Lock()
	r.tg.gone[th] = true
	r.tg.mu.Unlock()
	r.y.do(func() {
		x := &r.y.tasks[len(r.y.tasks)-1]
		x.Status, x.Summary = wire.TaskCompleted, "after all"
	})
	r.says("after all")
	r.until("a new topic", func() bool { return strings.Count(r.tg.all(), "goes to web/report.") == 2 })
	r.tg.write(mine, "/status")
	r.says("    web/report: idle")
	r.tg.write(mine, "", "photo", []any{})
	r.says("Only text")
}

func (r *rig) until2(text string) (int, map[string]any) {
	r.Helper()
	r.says(text)
	return r.tg.find(text)
}

func TestPrompts(t *testing.T) { clocked(t, testPrompts) }

func testPrompts(t *testing.T) {
	r := newRig(t, 0, true)
	block := func(lines ...string) {
		r.y.do(func() { r.y.screen = lines; r.y.live["web"] = registry.Live{State: state.Blocked} })
	}
	block("Run rm -rf <build>?", "❯ 1. Yes", "  2. No, and say why")
	id, m := r.until2("<pre>Run rm -rf &lt;build&gt;?")
	if b := fmt.Sprint(m["reply_markup"]); !strings.Contains(b, "1. Yes") || !strings.Contains(b, "key:2") || !strings.Contains(b, "key:esc") {
		t.Error(b)
	}
	// The screen is another by now: nothing is typed.
	block("Delete everything?", "❯ 1. Yes", "  2. No")
	r.tg.press(mine, id, "key:1")
	r.says("so nothing was typed")
	if len(r.y.typed) != 0 {
		t.Fatalf("typed %v", r.y.typed)
	}
	r.tg.press(someone, id, "key:1")
	r.quiet()
	if len(r.y.typed) != 0 {
		t.Fatal("a stranger pressed it")
	}
	// A text isn't sent with Enter: that would take the choice it's at.
	r.tg.write(mine, "no, keep it", "reply_to_message", map[string]any{"message_id": id})
	r.says("Press Enter if it looks right")
	if len(r.y.typed) != 1 || r.y.typed[0].Text != "no, keep it" || r.y.typed[0].Key != "" || len(r.y.sent) != 0 {
		t.Fatalf("%+v %q", r.y.typed, r.y.sent)
	}
	r.tg.press(mine, id, "key:1")
	r.says("web goes on.")
	if _, m := r.tg.find("web goes on."); m["id"] != id || strings.Contains(fmt.Sprint(m["reply_markup"]), "key:") {
		t.Errorf("%v", m)
	}
	r.tg.press(mine, id, "key:1") // an old button
	r.says("That's over.")
	if len(r.y.typed) != 2 {
		t.Errorf("%+v", r.y.typed)
	}
	// A message to an agent at a prompt waits; it's no answer.
	block("Again?", "1. Yes", "2. No")
	r.says("Again?")
	r.tg.write(mine, "@web then tidy up")
	r.says("waits at a prompt")
	if len(r.y.typed) != 2 || !slices.Equal(r.y.sent, []string{"web: then tidy up"}) {
		t.Errorf("%v %q", r.y.typed, r.y.sent)
	}
	r.y.do(func() { r.y.live["api"] = registry.Live{State: state.Error, StartError: "limit reached"} })
	r.says("<b>api failed.</b> limit reached")
	r.y.do(func() { r.y.live["secret"] = registry.Live{State: state.Blocked} })
	r.quiet()
	if strings.Contains(r.tg.all(), "secret needs") {
		t.Error("another's prompt is told")
	}
}

func TestApprovals(t *testing.T) { clocked(t, testApprovals) }

func testApprovals(t *testing.T) {
	r := newRig(t, 0, true)
	ask := func(id, from, to, text string) {
		r.y.do(func() {
			r.y.tasks = append(r.y.tasks, wire.Task{TaskID: id, From: from, To: to, Status: wire.TaskAwaitingApproval, Held: "approval", Message: text})
		})
	}
	ask("t-1", "web", "api", "Drop the <b>table</b>")
	id, m := r.until2("<b>web → api: approve this?</b>\n\nDrop the &lt;b&gt;table&lt;/b&gt;")
	if !strings.Contains(fmt.Sprint(m["reply_markup"]), "Approve") {
		t.Error(m)
	}
	r.tg.press(someone, id, "yes")
	r.tg.write(mine, "yes", "reply_to_message", map[string]any{"message_id": id})
	r.says("Use the buttons of that message")
	r.quiet()
	if len(r.y.did) != 0 {
		t.Fatal("a stranger approved it")
	}
	r.tg.press(mine, id, "yes")
	r.says("<b>Approved.</b>")
	r.tg.press(mine, id, "no")
	r.says("That's over.")
	if !slices.Equal(r.y.did, []string{"approve t-1"}) {
		t.Errorf("%q", r.y.did)
	}
	ask("t-2", "web", "api", "second")
	id, _ = r.until2("second")
	r.tg.press(mine, id, "no")
	r.says("<b>Denied.</b>")
	// Settled in the app.
	ask("t-3", "web", "api", "third")
	r.says("third")
	_ = r.y.Decide(t.Context(), "t-3", "approve")
	r.says("settled in agentyard")
	// All of it is shown, or it can't be approved here.
	ask("t-4", "web", "api", strings.Repeat("long words ", 900)+"THE END")
	_, m = r.until2("THE END")
	if !strings.Contains(fmt.Sprint(m["reply_markup"]), "Approve") {
		t.Error("the last part has no buttons")
	}
	ask("t-5", "web", "api", "huge "+strings.Repeat("long words ", 3000)+"rm -rf")
	_, m = r.until2("too long to show here")
	if strings.Contains(fmt.Sprint(m["reply_markup"]), "Approve") || strings.Contains(r.tg.all(), "rm -rf") {
		t.Error("it can be approved unread")
	}
	ask("t-6", "secret", "other", "not this bot's")
	r.quiet()
	if id, _ := r.tg.find("not this bot's"); id != 0 {
		t.Error("another's approval is told")
	}
}

// With "act" off it only tells, whatever is pressed or written.
func TestOnlyTells(t *testing.T) { clocked(t, testOnlyTells) }

func testOnlyTells(t *testing.T) {
	r := newRig(t, 0, true)
	if err := r.set.SetTalk(r.id, connectors.Talk{Agents: []string{"web"}, Tell: true}); err != nil {
		t.Fatal(err)
	}
	r.svc.Changed()
	r.y.do(func() {
		r.y.tasks = append(r.y.tasks, wire.Task{TaskID: "t-1", From: "x", To: "web", Status: wire.TaskAwaitingApproval, Held: "approval", Message: "may I"})
		r.y.screen = []string{"my secret screen"}
		r.y.live["web"] = registry.Live{State: state.Blocked}
	})
	id, m := r.until2("may I")
	r.says("see it in agentyard")
	if strings.Contains(fmt.Sprint(m["reply_markup"]), "Approve") {
		t.Error(m)
	}
	r.tg.press(mine, id, "yes")
	r.tg.write(mine, "@web do it")
	r.says("only tells you things")
	r.tg.write(mine, "/screen web")
	r.says("aren't shown here")
	if len(r.y.did)+len(r.y.sent) > 0 || strings.Contains(r.tg.all(), "my secret") {
		t.Errorf("%q %q %s", r.y.did, r.y.sent, r.tg.all())
	}
}

// A prompt answered at the computer soon enough isn't told. One that waits
// is, and it's known after a restart.
func TestWaitsAndRestarts(t *testing.T) { clocked(t, testWaitsAndRestarts) }

func testWaitsAndRestarts(t *testing.T) {
	r := newRig(t, 400*time.Millisecond, true)
	time.Sleep(2500 * time.Millisecond) // who has just written there is told at once
	r.y.do(func() { r.y.screen = []string{"Sure?"}; r.y.live["web"] = registry.Live{State: state.Blocked} })
	r.quiet()
	r.y.do(func() { r.y.live["web"] = registry.Live{State: state.Idle} })
	time.Sleep(500 * time.Millisecond)
	if id, _ := r.tg.find("needs you"); id != 0 {
		t.Error("told at once")
	}
	r.y.do(func() { r.y.live["web"] = registry.Live{State: state.Blocked} })
	id, _ := r.until2("web needs you")
	r.tg.write(mine, "@api hi")
	r.until("sent", func() bool { r.y.mu.Lock(); defer r.y.mu.Unlock(); return len(r.y.sent) == 1 })
	r.quiet()
	r.end()
	r.y.do(func() {
		r.y.live["web"] = registry.Live{State: state.Unknown}
		r.y.tasks[0].Status, r.y.tasks[0].Summary = wire.TaskCompleted, "while you were away"
	})
	r.tg.write(mine, "@web from before") // kept by the service
	r.start()
	r.says("while you were away")
	r.until("the one from before", func() bool { r.y.mu.Lock(); defer r.y.mu.Unlock(); return len(r.y.sent) == 2 })
	r.y.do(func() { r.y.live["web"] = registry.Live{State: state.Blocked} })
	time.Sleep(250 * time.Millisecond)
	if n := strings.Count(r.tg.all(), "needs you"); n != 1 {
		t.Errorf("told %d times", n)
	}
	r.tg.press(mine, id, "key:enter")
	r.says("web goes on")
}

func TestTrouble(t *testing.T) { clocked(t, testTrouble) }

func testTrouble(t *testing.T) {
	r := newRig(t, 0, true)
	refuse := func(method, with string) {
		r.tg.mu.Lock()
		defer r.tg.mu.Unlock()
		r.tg.refuse[method] = with
	}
	refuse("getUpdates", "409 Conflict: terminated by other getUpdates request")
	r.until("it says why", func() bool { return strings.Contains(r.info().Trouble, "a bot of its own") })
	if r.info().On {
		t.Error("it says it's on")
	}
	refuse("getUpdates", "")
	// Telegram can't read what was sent: it goes as it is.
	refuse("createForumTopic", "400 Bad Request: the chat is not a forum")
	_ = os.Remove(r.set.TalkState(r.id))
	// The user stopped the bot: nothing more is sent, till they're back.
	r.until("it's on again", func() bool { return r.info().On && r.info().Trouble == "" })
	refuse("sendMessage", "403 Forbidden: bot was blocked by the user")
	r.y.do(func() { r.y.live["api"] = registry.Live{State: state.Error, StartError: "x"} })
	r.until("it says so", func() bool { return strings.Contains(r.info().Trouble, "press Start again") })
	r.tg.write(someone, "hello") // a look at what's new doesn't make it well
	r.quiet()
	if !strings.Contains(r.info().Trouble, "press Start again") {
		t.Error("it forgot that the user left")
	}
	refuse("sendMessage", "")
	r.tg.write(mine, "/status")
	r.says("api: <b>failed</b>")
	b, _ := json.Marshal(r.info())
	if strings.Contains(string(b), key) {
		t.Error("the key is told")
	}
	if _, err := newLine(t.Context(), connectors.Chat{Key: key, Source: script(t, "telegram", "http://127.0.0.1:1", "api.telegram.org")}, r.tg.via).Open(t.Context()); err == nil || strings.Contains(err.Error(), "abc") {
		t.Errorf("%v", err)
	}
	if _, err := newLine(t.Context(), connectors.Chat{Key: "1:x", Source: r.svc.room(r.id).chat().Source}, r.tg.via).Open(t.Context()); err == nil || !strings.Contains(err.Error(), "doesn't know the bot's key") {
		t.Errorf("%v", err)
	}
}

// Another bot's key, or the connector's end, ends who it listened to.
func TestAnotherBot(t *testing.T) { clocked(t, testAnotherBot) }

func testAnotherBot(t *testing.T) {
	r := newRig(t, 0, true)
	for range 20 {
		r.tg.write(mine, "/status")
	}
	r.quiet()
	r.tg.mu.Lock()
	r.tg.bot, r.tg.n, r.tg.updates, r.tg.msgs = 10, 0, nil, nil // and it counts from the start
	r.tg.mu.Unlock()
	r.end()
	r.start()
	r.until("it's nobody's", func() bool { return r.info().User == nil })
	r.pair(mine)
	if err := r.set.Remove(r.id); err != nil {
		t.Fatal(err)
	}
	r.svc.Changed()
	if len(r.svc.rooms()) != 0 {
		t.Error("it goes on")
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(r.set.TalkState("x")), "talk-*"))
	if len(left) != 0 {
		t.Errorf("left %q", left)
	}
}

func TestBetween(t *testing.T) { clocked(t, testBetween) }

func testBetween(t *testing.T) {
	r := newRig(t, 0, true)
	add := func(id, text string) {
		r.y.do(func() {
			r.y.tasks = append(r.y.tasks, wire.Task{TaskID: id, From: "web", To: "api", Status: wire.TaskWorking, Message: text})
		})
	}
	add("t-1", "before")
	r.quiet()
	if err := r.set.SetTalk(r.id, connectors.Talk{Agents: []string{"web", "api"}, Act: true, Between: true}); err != nil {
		t.Fatal(err)
	}
	r.svc.Changed()
	r.until("it knows what there was before", func() bool {
		b, _ := sys.ReadAtomic(r.set.TalkState(r.id))
		return strings.Contains(string(b), `"heard":{"t-1"`)
	})
	add("t-2", "after")
	r.says("<b>web → api</b>\nafter")
	_ = r.y.settle("", "t-2", wire.TaskCompleted)
	r.y.do(func() { r.y.tasks[1].Summary = "all good" })
	r.says("<b>api → web</b>")
	if id, _ := r.tg.find("before"); id != 0 {
		t.Error("old ones are told")
	}
}

func TestText(t *testing.T) {
	for in, want := range map[string]string{
		"a < b & **c**":         "a &lt; b &amp; <b>c</b>",
		"# Done\n- x":           "<b>Done</b>\n- x",
		"`**x**` and ` alone":   "<code>**x**</code> and ` alone",
		"a\n```go\nx<y\n```\nb": "a\n<pre>x<y</pre>\nb",
		"```\nopen":             "<pre>open</pre>",
		"``":                    "``",
	} {
		want = strings.ReplaceAll(want, "x<y", "x&lt;y")
		if got := htmlStyle.of(in); got != want {
			t.Errorf("html(%q) = %q, want %q", in, got, want)
		}
	}
	text := "start\n```go\n" + strings.Repeat("line of code 😀\n", 600) + "```\nend " + strings.Repeat("x", 9000)
	all := parts(text, mostText)
	for i, p := range all {
		if units(p) > mostText+10 || strings.Count(p, "```")%2 != 0 {
			t.Errorf("part %d: %d long, %d fences", i, units(p), strings.Count(p, "```"))
		}
	}
	if n := strings.Count(strings.Join(all, ""), "😀"); n != 600 || strings.Count(strings.Join(all, ""), "x") != 9000 {
		t.Errorf("%d lines left", n)
	}
	if c := choices([]string{"1. old", "text", "│ ❯ 1. Yes │", "│   2. No  │", "3 apples"}); len(c) != 2 || c[0].Text != "1. Yes" || c[1].Do != "key:2" {
		t.Errorf("%+v", c)
	}
	if s := screenOf(append(slices.Repeat([]string{"x"}, 90), "", "", "", "end", "  "), mostText); strings.Count(s, "\n") > screenLines || !strings.HasSuffix(s, "\n\nend") {
		t.Errorf("%q", s)
	}
}

// What's about an agent is in its topic.
func TestTopics(t *testing.T) { clocked(t, testTopics) }

func testTopics(t *testing.T) {
	r := newRig(t, 0, true)
	r.until("topics", func() bool { return strings.Count(r.tg.all(), "What you write here goes to") == 4 })
	if n := r.info().Note; n != "" {
		t.Errorf("note %q", n)
	}
	in := func(text, agent string) {
		t.Helper()
		_, topic := r.tg.find("goes to " + agent + ".")
		if _, m := r.until2(text); m["message_thread_id"] != topic["message_thread_id"] {
			t.Errorf("%q is in %v", text, m["message_thread_id"])
		}
	}
	r.y.do(func() {
		r.y.screen = []string{"Sure?"}
		r.y.live["web"] = registry.Live{State: state.Blocked}
		r.y.tasks = append(r.y.tasks, wire.Task{TaskID: "t-9", From: "other", To: "api", Status: wire.TaskAwaitingApproval, Held: "approval", Message: "may I"})
	})
	in("web needs you", "web")
	in("may I", "api")
	r.end()
	r.tg.mu.Lock()
	r.tg.loose = true
	r.tg.mu.Unlock()
	r.start()
	r.until("the other switch", func() bool { return strings.Contains(r.info().Note, "Disallow users to create new threads") })
}

// What a phone gets of a screen: no frames, and not what agentyard adds to a
// task.
func TestScreenOf(t *testing.T) {
	got := screenOf([]string{
		"  ┃  old", "  ┃", "  ┃  (agentyard: task t-1 from the user. Do the work", "  ┃  in your project.)", "  ┃", "",
		"  ┃  Permission required", "  ┃", "  ┃    $ ls -la │", "  " + strings.Repeat("─", 60), "  ┃   [Allow once]  Reject",
	}, mostText)
	if want := "Permission required\n\n  $ ls -la\n" + strings.Repeat("─", 12) + "\n [Allow once]  Reject"; got != want {
		t.Errorf("%q", got)
	}
	if got := screenOf([]string{"! tabs", "    in the reply, breaking", "    is any contract change.)", "", "    Sure?"}, mostText); got != "Sure?" {
		t.Errorf("its start has scrolled off: %q", got)
	}
	if got := screenOf([]string{"It's done (I think.)", "Sure?"}, mostText); got != "It's done (I think.)\nSure?" {
		t.Errorf("an agent's own words: %q", got)
	}
	if got := screenOf([]string{"(agentyard: task t-1 from x. Do", "it.)"}, mostText); !strings.Contains(got, "t-1") {
		t.Errorf("nothing's left: %q", got)
	}
	if b := choices([]string{"┃ [1. Yes]", "┃  2. No"}); len(b) != 2 || b[0].Text != "1. Yes" {
		t.Errorf("%v", b)
	}
}
