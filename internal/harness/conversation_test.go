package harness

import (
	"slices"
	"testing"
)

// Where the conversation is, through what a harness with a background does.
func TestConversationHear(t *testing.T) {
	start := func(id string) Event { return Event{Kind: SessionStart, SessionID: id} }
	prompt := func(id string) Event { return Event{Kind: PromptSubmitted, SessionID: id} }
	in := func(job, from string, e Event) Event { e.Detached, e.Job, e.MovedFrom = true, job, from; return e }
	for _, c := range []struct {
		name string
		evs  []Event
		want Conversation
	}{
		{"in the window", []Event{start("a"), prompt("a")}, Conversation{Session: "a"}},
		{"cleared", []Event{start("a"), start("b")}, Conversation{Session: "b"}},
		{"moved", []Event{start("a"), in("j", "a", start("b"))}, Conversation{"a", "b", "j"}},
		{"moved, and on", []Event{start("a"), in("j", "a", start("b")), in("j", "", prompt("b"))}, Conversation{"a", "b", "j"}},
		{"moved, cleared there", []Event{start("a"), in("j", "a", start("b")), in("j", "", start("c"))}, Conversation{"a", "c", "j"}},
		{"moved again", []Event{start("a"), in("j", "a", start("b")), start("b"), in("k", "b", start("c"))}, Conversation{"b", "c", "k"}},
		{"a copy", []Event{start("a"), in("j", "", start("b")), in("j", "", prompt("b"))}, Conversation{Session: "a"}},
		{"another's move", []Event{start("a"), in("j", "x", start("b"))}, Conversation{Session: "a"}},
		{"a task handed off", []Event{start("a"), in("j", "a", start("b")), in("k", "", prompt("c"))}, Conversation{"a", "b", "j"}},
		{"back in the window", []Event{start("a"), in("j", "a", start("b")), start("b")}, Conversation{Session: "b"}},
		{"the end of the old window", []Event{start("a"), in("j", "a", start("b")), {Kind: SessionEnd, SessionID: "a"}}, Conversation{"a", "b", "j"}},
		{"moved before anyone listened", []Event{in("j", "", start("s")), in("j", "", prompt("b"))}, Conversation{"", "b", "j"}},
		{"a subagent's", []Event{start("a"), {Kind: SessionStart, SessionID: "z", Subagent: true}}, Conversation{Session: "a"}},
		{"no id", []Event{start("a"), start("")}, Conversation{Session: "a"}},
	} {
		var got Conversation
		for _, e := range c.evs {
			got.Hear(e)
		}
		if got != c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestLaunchResume(t *testing.T) {
	l := Launch{Continue: []string{"resume", "--last"}}
	argv := []string{"x", "resume", "--last", "hi"}
	if got := l.Resume(argv, []string{"resume", "id"}); !slices.Equal(got, []string{"x", "resume", "id", "hi"}) || argv[2] != "--last" {
		t.Errorf("%q, from %q", got, argv)
	}
	if got := l.Resume([]string{"x", "hi"}, []string{"y"}); !slices.Equal(got, []string{"x", "hi"}) {
		t.Errorf("nothing to replace: %q", got)
	}
}
