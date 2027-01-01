package connectors

import (
	"slices"
	"strings"
	"testing"
)

func chatBot(more string) string {
	return `connector { name = "telegram", ` + more + ` }
tool { name = "x", about = "x", run = function() return "" end }`
}

const isBot = `api = 4, hosts = { "api.telegram.org" }, sign_in = key { path = "/bot{key}" }, chat = "telegram"`

func TestChatIsDeclared(t *testing.T) {
	c, err := Load(t.Context(), chatBot(isBot))
	if err != nil || c.Chat != ChatTelegram {
		t.Fatalf("%+v %v", c, err)
	}
	for bad, says := range map[string]string{
		strings.Replace(isBot, "api = 4", "api = 3", 1):                            "api = 4",
		strings.Replace(isBot, `chat = "telegram"`, `chat = "irc"`, 1):             "only over",
		strings.Replace(isBot, "api.telegram.org", "example.com", 1):               "one of the hosts",
		`api = 4, hosts = { "api.telegram.org" }, chat = "telegram"`:               "signs in with key",
		strings.Replace(isBot, `chat = "telegram"`, `chat = "telegram", x = 1`, 1): "x",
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
	if err := s.SetKey(a, "1:x"); err != nil {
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
	// only be away.
	if err := s.Keep(func(a string) bool { return a == "api" }); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Talk(a); !slices.Equal(got.Agents, []string{"api", "far@box"}) || got.User == nil {
		t.Errorf("%+v", got)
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
	if _, id, err := s.Add(strings.Replace(chatBot(`hosts = { "example.com" }`), `"telegram"`, `"plain"`, 1), "Plain"); err != nil || s.SetTalk(id, Talk{}) == nil {
		t.Errorf("one with no chat is set up for one: %v", err)
	}
}
