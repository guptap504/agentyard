package connectors

import (
	"slices"
	"strings"
	"testing"
)

func chatBot(more string) string {
	return `connector { name = "telegram", ` + more + `
tool { name = "x", about = "x", run = function() return "" end }`
}

const isBot = `api = 5, hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" } }
local no = function() end
chat { open = no, send = no, edit = no, poll = no }`

func TestChatIsDeclared(t *testing.T) {
	c, err := Load(t.Context(), chatBot(isBot))
	if err != nil || c.Chat != ChatOwn || c.Second != nil {
		t.Fatalf("%+v %v", c, err)
	}
	with := func(chat string) string { return strings.Replace(isBot, "poll = no", chat, 1) }
	if c, err = Load(t.Context(), chatBot(with(`connect = no, receive = no, start = no, past = no, second = { title = "App key" }`))); err != nil || c.Second.Title != "App key" {
		t.Fatalf("%+v %v", c, err)
	}
	// One for agentyard 0.12.7 is still a plugin.
	if c, err = Load(t.Context(), chatBot(`api = 4, hosts = { "a.example.com" }, sign_in = key {}, chat = "telegram" }`)); err != nil || c.Chat == "" || c.Chat == ChatOwn {
		t.Fatalf("%+v %v", c, err)
	}
	for bad, says := range map[string]string{
		strings.Replace(isBot, "api = 5", "api = 4", 1):                               "api = 5",
		`api = 5, hosts = { "a.example.com" }, sign_in = key {}, chat = "telegram" }`: "chat { … }",
		strings.Replace(isBot, `sign_in = key { path = "/bot{key}" }`, "", 1):         "signs in with key",
		strings.Replace(isBot, "open = no,", "", 1):                                   "chat has open",
		with(`connect = no`): "receive, start and past",
		with(`poll = no, connect = no, receive = no, start = no, past = no`):                   "either poll or connect",
		with(`sing = no, poll = no`):                                                           "can't leave",
		with(`poll = 3`):                                                                       "poll is a function",
		with(`poll = no, second = "x"`):                                                        "second is",
		isBot + "\nchat { open = no, send = no, edit = no, poll = no }":                        "one chat",
		`api = 5, hosts = { "a.example.com" }, sign_in = key {} }` + "\nfail { text = \"x\" }": "is for the functions of chat",
	} {
		if _, err := Load(t.Context(), chatBot(bad)); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestTalkIsKept(t *testing.T) {
	s := Open(t.TempDir())
	_, a, err := s.Add(chatBot(isBot), "One")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Make("telegram", "Two")
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Chats(); len(c) != 0 {
		t.Errorf("%+v", c) // no key
	}
	if err := s.SetKey(a, "1:x", ""); err != nil {
		t.Fatal(err)
	}
	c, err := s.Chats()
	if err != nil || len(c) != 1 || c[0].Name != "One" || c[0].Key != "1:x" || !c[0].Talk.Act || len(c[0].Talk.Agents) != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if err := s.PairTalk(a, &TalkUser{ID: "7", Bot: "9"}); err != nil {
		t.Fatal(err)
	}
	// Setting it up changes nothing of who it listens to, whatever's sent.
	if err := s.SetTalk(a, Talk{Agents: []string{"web", "api", "web", "far@box"}, Tell: true, User: &TalkUser{ID: "666"}}); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Talk(a)
	if got.User == nil || got.User.ID != "7" || !slices.Equal(got.Agents, []string{"api", "far@box", "web"}) || got.Act || !got.Tell {
		t.Errorf("%+v", got)
	}
	if !got.Has("web/report") || !got.Has("web/report#2") || got.Has("webs") || got.Has("far") || !got.Has("far@box") {
		t.Error("Has")
	}
	for _, bad := range []string{"web/report", "", "a b", "web#2"} {
		if s.SetTalk(a, Talk{Agents: []string{bad}}) == nil {
			t.Errorf("%q is taken", bad)
		}
	}
	// An agent that's gone is no longer heard of; one of another machine may
	// only be away, unless that machine says it's gone.
	if err := s.Keep(func(a string) bool { return a == "api" || a == "far@box" }); err != nil {
		t.Fatal(err)
	}
	if err := s.KeepFar([]string{"laptop"}, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Talk(a); !slices.Equal(got.Agents, []string{"api", "far@box"}) || got.User == nil {
		t.Errorf("%+v", got)
	}
	if err := s.KeepFar([]string{"box"}, []string{"other@box"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Talk(a); !slices.Equal(got.Agents, []string{"api"}) {
		t.Errorf("gone on its machine: %+v", got.Agents)
	}
	l, _ := s.List()
	if len(l) != 2 || l[0].Talk == nil || l[0].Talk.User.ID != "7" || l[1].Talk.User != nil {
		t.Errorf("%+v", l)
	}
	if err := s.Remove(a); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Talk(a); got.User != nil {
		t.Error("it's kept")
	}
	_ = b
	if _, id, err := s.Add(strings.Replace(chatBot(`hosts = { "example.com" } }`), `"telegram"`, `"plain"`, 1), "Plain"); err != nil || s.SetTalk(id, Talk{}) == nil {
		t.Errorf("one with no chat is set up for one: %v", err)
	}
}
