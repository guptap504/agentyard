package attachui

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/ui"
)

//go:fix inline
func strp(s string) *string { return new(s) }

// cards: backend running (a task held for approval), frontend stopped,
// docs working.
func cards() []registry.Card {
	return []registry.Card{
		{Address: "backend", Name: "backend", Kind: "project", State: state.Idle, Harness: "claude", Lifecycle: "resident", Inbound: "auto", RexSession: "backend", Path: new("~/code/backend"), Inbox: &registry.Inbox{AwaitingApproval: 1}},
		{Address: "frontend", Name: "frontend", Kind: "project", State: state.Stopped, Harness: "claude", Lifecycle: "on-demand", Inbound: "auto", RexSession: "frontend"},
		{Address: "docs", Name: "docs", Kind: "project", State: state.Working, Harness: "agy", Lifecycle: "resident", Inbound: "ask", Task: new("t-3")},
	}
}

func TestAttachHelpHasKeys(t *testing.T) {
	s := strings.Join(AttachHelp("ctrl-]", `ctrl-\`), "\n")
	for _, want := range []string{"ctrl-]", "next window of this agent", "go to: every agent"} {
		if !strings.Contains(s, want) {
			t.Errorf("help lacks %q:\n%s", want, s)
		}
	}
}

func TestAttachBindings(t *testing.T) {
	b := AttachBindings()
	for k, want := range map[string]string{"n": ActNextWindow, "right": ActNextWindow, "p": ActPrevWindow, "3": "window-3", "j": ActNextAgent, "k": ActPrevAgent, "tab": ActLast, "g": ActPick, "c": ActShell, "d": ActDetach, "a": ActAttention} {
		if b[k] != want {
			t.Errorf("%s → %q, want %q", k, b[k], want)
		}
	}
	for _, bare := range []string{"ctrl+a", "ctrl+b", "ctrl+e", "ctrl+r", "ctrl+l", "ctrl+w", "enter", "esc"} {
		if b[bare] != "" {
			t.Errorf("%s is bound: keys after the prefix should be plain", bare)
		}
	}
}

func TestPicker(t *testing.T) {
	snap := struct{ Cards []registry.Card }{cards()}
	req := PickRequest{
		Agents: []PickAgent{
			{Card: snap.Cards[0], Windows: []ui.Window{{ID: "w1", Label: "agent"}, {ID: "w2", Label: "shell"}}},
			{Card: snap.Cards[1]}, // stopped
			{Card: snap.Cards[2], Windows: []ui.Window{{ID: "d1", Label: "agent"}}},
		},
		Here: Spot{Agent: "backend", Window: "w2"}, Prefix: "ctrl-]", Detach: `ctrl-\`,
		Peek: func(_ context.Context, s Spot, _ int) ([]string, error) {
			return []string{"peek " + s.Agent + " " + s.Window}, nil
		},
	}
	pk := func(keys ...string) (*picker, PickResult) {
		p := newPicker(context.Background(), req)
		if cmd := p.peekCmd(); cmd != nil {
			p.gotPeek(cmd().(peekMsg))
		}
		for _, k := range keys {
			p.press(k)
		}
		return p, p.res
	}
	p, _ := pk()
	s := stripANSI(p.render())
	for _, want := range []string{"backend", "1 agent", "2 shell  ← you were here", "frontend", "enter starts it", "docs", "peek backend w2", "c new shell"} {
		if !strings.Contains(s, want) {
			t.Errorf("picker lacks %q:\n%s", want, s)
		}
	}
	if _, r := pk("down", "enter"); r.Agent != "frontend" || r.Window != "" || r.Cancel {
		t.Errorf("down enter = %+v", r)
	}
	if _, r := pk("down", "down", "enter"); r.Agent != "docs" || r.Window != "d1" {
		t.Errorf("down down enter = %+v (the header row is skipped)", r)
	}
	if _, r := pk("up", "1"); r.Agent != "backend" || r.Window != "w1" {
		t.Errorf("1 = %+v", r)
	}
	if _, r := pk("c"); !r.Shell || r.Agent != "backend" {
		t.Errorf("c = %+v", r)
	}
	if _, r := pk("esc"); !r.Cancel {
		t.Errorf("esc = %+v", r)
	}
	if _, r := pk("ctrl+\\"); !r.Detach {
		t.Errorf("ctrl-\\ = %+v", r)
	}
	if p, _ := pk("?"); !strings.Contains(stripANSI(p.render()), "While attached, ctrl-] then") {
		t.Errorf("? shows no keys:\n%s", stripANSI(p.render()))
	}
}

// Pick on a terminal: keys in either encoding, the screen drawn with \r\n,
// the alternate screen left at the end.
func TestPickTerminal(t *testing.T) {
	snap := struct{ Cards []registry.Card }{cards()}
	req := PickRequest{Agents: []PickAgent{
		{Card: snap.Cards[0], Windows: []ui.Window{{ID: "w1", Label: "agent"}, {ID: "w2", Label: "shell"}}},
		{Card: snap.Cards[2], Windows: []ui.Window{{ID: "d1", Label: "agent"}}},
	}, Here: Spot{Agent: "backend", Window: "w1"}}
	var out strings.Builder
	in := strings.NewReader("\x1b[106u" + "j" + "\r") // kitty j, j, enter
	r, err := Pick(context.Background(), req, in, &out, func() (int, int, error) { return 80, 24, nil })
	if err != nil || r.Agent != "docs" || r.Window != "d1" {
		t.Fatalf("Pick = %+v, %v", r, err)
	}
	o := out.String()
	if !strings.HasPrefix(o, "\x1b[?1049h") || !strings.HasSuffix(o, "\x1b[?1049l") || !strings.Contains(stripANSI(o), "here\r\n\r\n  backend") {
		t.Errorf("screen %q", o)
	}
	if r, _ := Pick(context.Background(), req, strings.NewReader(""), io.Discard, nil); !r.Cancel {
		t.Errorf("input closed: %+v", r)
	}
}

// An older daemon (started before an upgrade) rejects mesh.yaml keys it
