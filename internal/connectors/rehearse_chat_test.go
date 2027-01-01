package connectors

import (
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const talks = `connector { api = 5, name = "talks", about = "Talks", hosts = { "api.talks.example", "ws.talks.example" }, sign_in = key { header = "Authorization", prefix = "Bot " } }
tool { name = "me", about = "Me", run = function() return "me" end }
chat {
  second = { title = "Other key" },
  open = function(at) local r, a = http.post("https://api.talks.example/open", { json = {}, second = true, any = true })
    if a.status == 401 then fail { kind = "key", text = "No such key." } end
    if a.status == 429 then fail { kind = "later", text = "Slow down.", wait = 1.5 } end
    return { id = r.id, name = "@b" } end,
  connect = function(at) return "wss://ws.talks.example/" end,
  receive = function(at, text, code)
    if text == "" then fail { kind = "key", text = "closed with " .. code } end
    local m = json.decode(text)
    print("got", m.op)
    if m.op == 10 then
      keep.set("seq", 7)
      socket.every(0.5)
      socket.send('{"token":"{key}"}', true)
      socket.ready()
    else
      hear { who = m.who, text = m.text, chat = at.chat }
    end
  end,
  beat = function(at) socket.send(tostring(keep.get("seq"))) end,
  start = function(at) return "0" end,
  past = function(at, from) return json.list({}) end,
  send = function(at, m) return http.post("https://api.talks.example/send", { json = { to = at.chat, thread = at.threads[1], text = m.text } }).id end,
  edit = function(at, id, m) end,
}`

func TestRehearseChat(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "talks/talks.lua", talks)
	at := filepath.Join(dir, "talks")
	run := func(fn, args string, kept map[string]any, answers ...Answer) *ChatRehearsal {
		t.Helper()
		try := ChatTry{Function: fn, At: ChatAt{Chat: "c1", User: "u1", Threads: []string{"t1"}}, Kept: kept}
		if err := try.Arguments(json.RawMessage(args)); err != nil {
			t.Fatal(err)
		}
		r, err := RehearseChat(t.Context(), at, try, answers)
		if err != nil {
			t.Fatal(err)
		}
		if b, _ := json.Marshal(r); strings.Contains(string(b), standIn) || strings.Contains(string(b), standIn2) {
			t.Errorf("%s: %s", fn, b)
		}
		return r
	}
	r := run("open", ``, nil, Answer{Body: `{"id":"b1"}`}, Answer{Method: "PUT"})
	if m, _ := r.Gave.(map[string]any); m["id"] != "b1" || len(r.Sent) != 1 || !r.Sent[0].Second || r.Sent[0].SignIn || r.Sent[0].Headers["Authorization"] != "" || len(r.Unused) != 1 {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	if r = run("open", ``, nil, Answer{Status: 401}); !reflect.DeepEqual(r.Fail, &ChatFail{Kind: "key", Text: "No such key."}) || r.Problem != nil {
		t.Errorf("%+v", r)
	}
	if r = run("open", ``, nil, Answer{Status: 429}); r.Fail == nil || r.Fail.Wait != 1.5 {
		t.Errorf("%+v", r.Fail)
	}
	if r = run("open", ``, nil); r.Problem == nil || !strings.Contains(r.Problem.Text, "answers has none that fits POST") || len(r.Sent) != 1 {
		t.Errorf("%+v", r.Problem)
	}
	// A message, as the list or alone.
	for _, in := range []string{`[{"text":"hi"}]`, `{"text":"hi"}`} {
		r = run("send", in, nil, Answer{Body: `{"id":"m1"}`})
		if r.Gave != "m1" || len(r.Sent) != 1 || !r.Sent[0].SignIn || r.Sent[0].Second || r.Sent[0].Body != `{"text":"hi","thread":"t1","to":"c1"}` {
			t.Errorf("%+v %+v", r, r.Problem)
		}
	}
	// What a connection says: JSON, or the text it is.
	for _, in := range []string{`[{"op":10}]`, `["{\"op\":10}"]`} {
		r = run("receive", in, nil)
		if r.Problem != nil || !r.Ready || r.Every != 0.5 || !reflect.DeepEqual(r.SentText, []string{`{"token":"[hidden]"}`}) || len(r.Kept) != 1 || !reflect.DeepEqual(r.Printed, []string{"got  10"}) {
			t.Errorf("%+v %+v", r, r.Problem)
		}
	}
	if r = run("receive", `{"op":0,"who":"u1","text":"hey"}`, nil); len(r.Heard) != 1 || r.Heard[0].(map[string]any)["text"] != "hey" {
		t.Errorf("%+v", r)
	}
	if r = run("receive", `["",4004]`, nil); r.Fail == nil || r.Fail.Text != "closed with 4004" {
		t.Errorf("%+v %+v", r.Fail, r.Problem)
	}
	if r = run("beat", ``, map[string]any{"seq": 41}); !reflect.DeepEqual(r.SentText, []string{"41"}) {
		t.Errorf("%+v %+v", r, r.Problem)
	}
	if _, err := RehearseChat(t.Context(), at, ChatTry{Function: "poll"}, nil); err == nil || !strings.Contains(err.Error(), "it has beat, connect") {
		t.Error(err)
	}
	put(t, dir, "notes/notes.lua", notes)
	if _, err := RehearseChat(t.Context(), filepath.Join(dir, "notes"), ChatTry{Function: "open"}, nil); err == nil || !strings.Contains(err.Error(), "no chat") {
		t.Error(err)
	}
}
