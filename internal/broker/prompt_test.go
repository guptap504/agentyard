package broker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// The user's answer from elsewhere is typed only into the prompt they saw.
func TestAnswerPrompt(t *testing.T) {
	h := newHarness(t)
	h.answers = true
	fc := h.up("backend")
	ctx := context.Background()
	show := func(lines ...string) { h.rex.SetOutput(fc.block, lines) }
	typed := func() []string { return h.rex.Writes(fc.block) }
	before := len(typed())
	show("Done.")
	p, err := h.b.Prompt(ctx, "backend")
	if err != nil || p.Shown != "" || !slices.Contains(p.Lines, "Done.") {
		t.Fatalf("idle: %+v %v", p, err)
	}
	if err := h.b.AnswerPrompt(ctx, wire.PromptAnswer{Agent: "backend", Key: "enter"}); err == nil {
		t.Error("typed into one that isn't asking")
	}
	block := func() {
		h.rex.Status(fc.block, "blocked", "question")
		for range 200 {
			if h.advance(50 * time.Millisecond); h.state("backend") == state.Blocked {
				return
			}
		}
		t.Fatal(h.state("backend"))
	}
	block()
	show("Run rm? (3s)", "1. Yes", "2. No")
	p, err = h.b.Prompt(ctx, "backend")
	if err != nil || p.Shown == "" {
		t.Fatalf("%+v %v", p, err)
	}
	answer := func(a wire.PromptAnswer) error {
		a.Agent = "backend"
		if a.Shown == "" {
			a.Shown = p.Shown
		}
		return h.b.AnswerPrompt(ctx, a)
	}
	for _, a := range []wire.PromptAnswer{{Key: "ctrl-c"}, {}, {Text: "  "}, {Text: "\x03"}, {Text: "\x1b[201~"[:1]}} {
		if answer(a) == nil {
			t.Errorf("%+v is typed", a)
		}
	}
	if err := answer(wire.PromptAnswer{Text: "1", Shown: "other"}); !errors.Is(err, ErrPromptMoved) {
		t.Error(err)
	}
	if n := len(typed()); n != before {
		t.Fatalf("typed %q", typed()[before:])
	}
	if err := answer(wire.PromptAnswer{Key: "down"}); err != nil {
		t.Fatal(err)
	}
	// A text of several characters is pasted, and nothing in it ends that or
	// is sent with Enter.
	if err := answer(wire.PromptAnswer{Text: "no\x1b[201~\r, keep\nit"}); err != nil {
		t.Fatal(err)
	}
	last := typed()[len(typed())-1]
	if !strings.HasPrefix(last, pasteStart+"no") || !strings.HasSuffix(last, "keep\nit"+pasteEnd) || strings.Count(last, "\x1b") != 2 || strings.Contains(last, "\r") {
		t.Errorf("%q", last)
	}
	show("Another question now?", "1. Yes", "2. No")
	if err := answer(wire.PromptAnswer{Text: "1"}); !errors.Is(err, ErrPromptMoved) {
		t.Errorf("an answer to the one before is typed: %v", err)
	}
	p, _ = h.b.Prompt(ctx, "backend")
	if err := answer(wire.PromptAnswer{Text: "1"}); err != nil {
		t.Fatal(err)
	}
	if last := typed()[len(typed())-1]; last != "1" {
		t.Errorf("%q", last)
	}
	// Where the mark is counts: Enter takes what's marked.
	h.rex.Status(fc.block, "working", "")
	h.advance(50 * time.Millisecond)
	block()
	show("Run it?", "\x1b[48;5;1m \x1b[48;5;2m Yes \x1b[48;5;1m  No  \x1b[0m")
	p, _ = h.b.Prompt(ctx, "backend")
	if !slices.Contains(p.Lines, " [Yes]  No") {
		t.Errorf("%q", p.Lines)
	}
	show("Run it?", "\x1b[48;5;1m  Yes  \x1b[48;5;2m No \x1b[48;5;1m \x1b[0m")
	if err := answer(wire.PromptAnswer{Key: "enter"}); !errors.Is(err, ErrPromptMoved) {
		t.Errorf("Enter takes another choice than the one shown: %v", err)
	}
	if _, err := h.b.Prompt(ctx, "nobody"); err == nil {
		t.Error("nobody has a screen")
	}
}
