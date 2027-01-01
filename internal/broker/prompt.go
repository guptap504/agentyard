package broker

// Answering an agent's prompt from outside its window: the user, in a chat
// (internal/chat), who saw its screen there.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/screen"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/wire"
)

// promptLines is how much of its screen an answer is to.
const promptLines = 40

// promptKeys are the keys an answer can be besides a text.
var promptKeys = map[string]string{"enter": "\r", "esc": "\x1b", "up": "\x1b[A", "down": "\x1b[B", "left": "\x1b[D", "right": "\x1b[C", "tab": "\t", "space": " "}

// ErrPromptMoved: the screen isn't the one the answer was for.
var ErrPromptMoved = errors.New("its screen is another by now: look again before you answer")

var moving = regexp.MustCompile(`\b\d+(\.\d+)?\s?(ms|s|m|h)\b|[\x{2800}-\x{28ff}]`) // a clock, a spinner

// Prompt is an agent's screen and, while it waits at a prompt that can be
// answered, what an answer to it has to name.
func (b *Broker) Prompt(ctx context.Context, addr string) (wire.Prompt, error) {
	r, err := b.ReadTab(ctx, wire.TabParams{Agent: addr, Lines: promptLines})
	if err != nil {
		return wire.Prompt{}, err
	}
	lines := r.Lines
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	b.mark(ctx, addr, lines)
	p := wire.Prompt{Lines: lines}
	if b.atPrompt(addr) == nil {
		p.Shown = b.shown(addr, lines)
	}
	return p, nil
}

// frame is what's drawn around a text, and blanks.
func frame(r rune) bool { return unicode.IsSpace(r) || r >= 0x2500 && r <= 0x259f }

// lineSum is how much of Shown is a line.
const lineSum = 8

// shown is a sum for each line that says something: of all but what moves, and
// what its harness says is no part of a prompt.
func (b *Broker) shown(addr string, lines []string) string {
	b.mu.Lock()
	var aside func(string) bool
	if a := b.agents[addr]; a != nil {
		aside = statusOf(a.spec).Aside
	}
	b.mu.Unlock()
	var out strings.Builder
	for _, l := range lines {
		if l = strings.TrimFunc(moving.ReplaceAllString(l, ""), frame); l == "" || aside != nil && aside(l) {
			continue
		}
		sum := sha256.Sum256([]byte(l))
		out.WriteString(hex.EncodeToString(sum[:lineSum/2]))
	}
	return out.String()
}

// samePrompt: what shown says is the same, but for a few lines at the top of a
// full screen, which others pushed out or let in again. One or two above those
// may stay where they are, such as a title.
func samePrompt(a, b string) bool {
	if len(a) > len(b) {
		a, b = b, a
	}
	gone := len(b) - len(a)
	if gone == 0 {
		return a == b
	}
	if len(a) < 8*lineSum || gone > 3*lineSum {
		return false
	}
	for top := 0; top <= 2*lineSum; top += lineSum {
		if a[:top] == b[:top] && a[top:] == b[top+gone:] {
			return true
		}
	}
	return false
}

// mark puts the choice that's marked on a screen by its color alone in
// brackets: in a text it's lost, and it's what Enter takes.
func (b *Broker) mark(ctx context.Context, addr string, lines []string) {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil || a.block.ID == "" {
		b.mu.Unlock()
		return
	}
	rex, block := b.rexOf(a), a.block.ID
	b.mu.Unlock()
	c, err := rex.Capture(ctx, block)
	if err != nil {
		return
	}
	marks := screen.Marks(c.VT, promptLines)
	for i, l := range lines {
		if m, ok := marks[strings.TrimRight(l, " \t\u00a0")]; ok {
			lines[i] = m
		}
	}
}

// atPrompt says why addr has no prompt the user can answer, nil if it has.
func (b *Broker) atPrompt(addr string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil {
		return fmt.Errorf("no agent %q on this host", addr)
	}
	l := b.liveOf(a, b.clk.Now())
	switch {
	case l.State != state.Blocked:
		return fmt.Errorf("%s isn't waiting for an answer any more", addr)
	case l.StateReason == state.ReasonSignIn || l.StateReason == state.ReasonLoginRefused:
		return fmt.Errorf("%s waits for a sign-in: do that in agentyard", addr)
	}
	return nil
}

// AnswerPrompt types the user's answer to the prompt they saw (Prompt): a key
// of promptKeys, or a text, without Enter. A text of several characters is
// pasted, so that none of it is taken for a key.
func (b *Broker) AnswerPrompt(ctx context.Context, p wire.PromptAnswer) error {
	now, err := b.Prompt(ctx, p.Agent)
	if err != nil {
		return err
	}
	if err := b.atPrompt(p.Agent); err != nil {
		return err
	}
	if p.Shown == "" || !samePrompt(p.Shown, now.Shown) {
		return ErrPromptMoved
	}
	data, isKey := promptKeys[p.Key]
	switch text := clean(p.Text); {
	case p.Key != "" && !isKey:
		return fmt.Errorf("there's no key %q", p.Key)
	case isKey:
	case strings.TrimSpace(text) == "":
		return errors.New("the answer is empty")
	case len(text) == 1:
		data = text
	default:
		data = pasteStart + text + pasteEnd
	}
	b.mu.Lock()
	a := b.agents[p.Agent]
	if a == nil || a.block.ID == "" {
		b.mu.Unlock()
		return fmt.Errorf("%s isn't running", p.Agent)
	}
	rex, block, s := b.rexOf(a), a.block.ID, a.spec
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := typeInto(ctx, rex, block, s, data); err != nil {
		return err
	}
	b.audit(audit.Entry{Kind: "prompt_answered", Agent: p.Agent, Detail: map[string]any{"key": p.Key, "bytes": len(p.Text), "via": "chat"}})
	if p.Key == "enter" || p.Key == "esc" || len(p.Text) == 1 { // the others only move in it
		b.mu.Lock()
		a.m.Apply(state.Answered{At: b.clk.Now()})
		b.mu.Unlock()
		b.kick(a)
		b.publish()
	}
	return nil
}

// InterruptedByUser is why a task failed that the user cut short.
const InterruptedByUser = "interrupted by user"

// Interrupt ends what an agent is doing, by its harness's own key for that:
// the user says so, in a chat. The task it's on fails back to its sender, as
// at a stop: nothing else would end it.
func (b *Broker) Interrupt(ctx context.Context, addr string) error {
	b.mu.Lock()
	a := b.agents[addr]
	if a == nil {
		b.mu.Unlock()
		return fmt.Errorf("no agent %q on this host", addr)
	}
	now := b.clk.Now()
	st := b.liveOf(a, now).State
	working := st == state.Working && a.block.ID != ""
	if t := b.tasks[a.current]; t != nil && t.open() && (st == state.Idle || st == state.Waiting) { // its turn is over, and it may yet be asked for its reply
		defer b.mu.Unlock()
		b.audit(audit.Entry{Kind: "interrupted", Agent: addr, Task: t.ID, Detail: map[string]any{"via": "chat"}})
		b.failTask(t, InterruptedByUser)
		b.kick(a)
		return nil
	}
	again := now.Sub(a.interrupted) < 5*time.Second
	if working && !again {
		a.interrupted = now
	}
	rex, block, s, on := b.rexOf(a), a.block.ID, a.spec, a.current
	b.mu.Unlock()
	keys := contextOf(s).Interrupt
	switch {
	case !working:
		return fmt.Errorf("%s isn't working on anything now", addr)
	case again:
		return fmt.Errorf("%s was told that just now", addr)
	case keys == "":
		return fmt.Errorf("%s has no key for that: do it in its window", addr)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for i, k := range keys { // one after the other: at once, two are another key
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(150 * time.Millisecond):
			}
		}
		if err := typeInto(ctx, rex, block, s, string(k)); err != nil {
			return err
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.audit(audit.Entry{Kind: "interrupted", Agent: addr, Task: on, Detail: map[string]any{"via": "chat"}})
	if t := b.tasks[on]; t != nil && a.current == on {
		b.failTask(t, InterruptedByUser)
	}
	b.kick(a)
	return nil
}
