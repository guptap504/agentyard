package broker

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/spec"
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

// What only passes by on a screen doesn't make it another prompt; what's asked
// does.
func TestSamePrompt(t *testing.T) {
	b := &Broker{agents: map[string]*agent{"web": {spec: &spec.Spec{Harness: "opencode"}}}}
	screen := strings.Split(" ! A title|  ┃  one|  ┃  two|  ┃  three|  ┃  four|  ┃| + 1 thought|  ┃  ⠴ echo hi|  ┃||  ┃  △ Permission required|  ┃|  ┃  $ echo hi|  ┃|  ┃  [Allow once]  Always allow   Reject|  ┃", "|")
	with := func(gone int, change ...string) string { // lines under the title; old, new, …
		l := slices.Concat(screen[:1], screen[1+gone:])
		for i := 0; i < len(change); i += 2 {
			at := slices.Index(l, "  ┃  "+change[i])
			l = slices.Replace(l, at, at+1, strings.Split("  ┃  "+change[i+1], "|")...)
		}
		return b.shown("web", l)
	}
	hint := []string{"⠴ echo hi", "⠦ echo hi|  ┃||     Press ctrl+b to move running work to the background"}
	was := with(0)
	for name, c := range map[string]struct {
		now  string
		same bool
	}{
		"its title too":               {b.shown("web", screen[2:]), true},
		"its spinner":                 {with(0, "⠴ echo hi", "⠦ echo hi"), true},
		"a hint":                      {with(0, hint...), true},
		"a hint, and the screen full": {with(2, hint...), true},
		"another command":             {with(0, "$ echo hi", "$ rm -r hi"), false},
		"another choice":              {with(0, "[Allow once]  Always allow   Reject", " Allow once  [Always allow]  Reject"), false},
		"much is gone":                {with(4), false},
		"one more below":              {with(0, "[Allow once]  Always allow   Reject", "[Allow once]  Always allow   Reject|Sure?"), false},
		"something above it changed":  {with(0, "four", "five"), false},
	} {
		if samePrompt(was, c.now) != c.same || samePrompt(c.now, was) != c.same {
			t.Errorf("%s: same is %v", name, !c.same)
		}
	}
	if samePrompt(b.shown("web", []string{"rm x", "Run it?", "1. Yes"}), b.shown("web", []string{"Run it?", "1. Yes"})) {
		t.Error("a short one lacks what it's about")
	}
}

// The user ends what an agent is doing, by its harness's own key, and only
// while it's at something. Its task ends with that.
func TestInterrupt(t *testing.T) {
	h := newHarness(t)
	h.answers = true
	fc := h.up("backend")
	ctx := context.Background()
	if err := h.b.Interrupt(ctx, "backend"); err == nil {
		t.Error("an idle one is interrupted")
	}
	if err := h.b.Interrupt(ctx, "nobody"); err == nil {
		t.Error("nobody is")
	}
	sent, err := h.b.SendFromUser("backend", "count to a million")
	if err != nil {
		t.Fatal(err)
	}
	var task wire.Task
	status := func() string { task, _ = h.b.TaskDetail(sent.TaskID); return task.Status }
	for range 400 {
		if h.advance(50 * time.Millisecond); status() == wire.TaskWorking && h.state("backend") == state.Working {
			break
		}
	}
	before := len(h.rex.Writes(fc.block))
	if err := h.b.Interrupt(ctx, "backend"); err != nil {
		t.Fatal(h.state("backend"), err)
	}
	h.b.mu.Lock()
	want := contextOf(h.b.agents["backend"].spec).Interrupt
	h.b.mu.Unlock()
	if got := strings.Join(h.rex.Writes(fc.block)[before:], ""); want == "" || got != want {
		t.Errorf("typed %q, want %q", got, want)
	}
	if status() != wire.TaskFailed || task.Error != InterruptedByUser {
		t.Errorf("its task: %+v", task)
	}
	if err := h.b.Interrupt(ctx, "backend"); err == nil {
		t.Error("twice at once is another key: Claude Code's Rewind")
	}
	// One whose turn is over and that owes a reply: the task ends, and
	// nothing is typed.
	h.up("frontend")
	sent, err = h.b.SendFromUser("frontend", "and back")
	if err != nil {
		t.Fatal(err)
	}
	for range 400 {
		if h.advance(50 * time.Millisecond); status() == wire.TaskWorking && h.state("frontend") == state.Working {
			break
		}
	}
	h.stop("frontend", 0)
	block := h.claude("frontend").block
	before = len(h.rex.Writes(block))
	if err := h.b.Interrupt(ctx, "frontend"); err != nil || status() != wire.TaskFailed || len(h.rex.Writes(block)) != before {
		t.Errorf("an idle one's task: %v, %s, %s, typed %q", err, h.state("frontend"), status(), h.rex.Writes(block)[before:])
	}
}
