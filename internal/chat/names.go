package chat

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/registry"
)

// The user names an agent with as little typing as the service allows: each is
// a command of its own (/web …), and a message that says no name is answered
// with a button for each.

// slug is an agent's name as a command: web/report is web_report.
func slug(agent string) string {
	s := strings.Map(func(r rune) rune {
		switch {
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		}
		return '_'
	}, agent)
	return s[:min(len(s), 32)]
}

// named are the agents' commands. One that's taken gets a number.
func named(agents []string) []called {
	used := map[string]bool{"start": true}
	for _, c := range commands {
		used[c.name] = true
	}
	out := make([]called, 0, len(agents))
	for _, a := range agents {
		c := slug(a)
		for n := 2; used[c]; n++ {
			end := fmt.Sprint("_", n)
			c = slug(a)
			c = c[:min(len(c), 32-len(end))] + end
		}
		used[c] = true
		out = append(out, called{a, c})
	}
	return out
}

func (r *room) offers(ctx context.Context) {
	live, err := r.d.Live(ctx)
	if err != nil || r.chat().Talk.User == nil {
		return
	}
	r.offer(ctx, live)
}

// offer tells the service which agents there are, when that changed.
func (r *room) offer(ctx context.Context, live map[string]registry.Live) {
	all := r.reach(live)
	if !r.chat().Talk.Act {
		all = nil
	}
	if r.offered && slices.Equal(all, r.k.Named) || !r.waitedFor("offer", 0) {
		return
	}
	o := offer{Commands: commands, Agents: named(all)}
	for _, a := range r.k.Named {
		if !slices.Contains(all, a) {
			o.Gone = append(o.Gone, a)
		}
	}
	if err := r.line.Offer(ctx, o); err != nil {
		r.first["offer"] = time.Now().Add(5 * time.Minute)
		if ctx.Err() == nil {
			r.s.c.Log.Warn("chats: "+r.name()+" can't suggest the agents' names", "error", err.Error())
		}
		return
	}
	r.offered, r.k.Named = true, all
	r.save()
}

// turnFor is how long the next message is for the agent the user named alone.
const turnFor = 10 * time.Minute

// byName is a message that begins with an agent's command.
func (r *room) byName(ctx context.Context, m said, word, rest string) bool {
	live, err := r.d.Live(ctx)
	if err != nil {
		return false
	}
	all := named(r.reach(live))
	i := slices.IndexFunc(all, func(c called) bool { return c.Command == word })
	if i < 0 {
		return false
	}
	a := all[i].Agent
	switch {
	case !r.chat().Talk.Act:
		return false // what comes next says so
	case rest != "":
		r.hand(ctx, m, []string{a}, rest)
	default: // a tap on the name sends it alone
		r.k.Turns[m.Thread] = turn{a, clock().Add(turnFor)}
		if id, err := r.say(ctx, message{Thread: m.Thread, Text: "Your next message here goes to " + a + ".", Answer: a}); err == nil {
			r.remember(id, a)
		}
		r.save()
	}
	return true
}

// mostNames is how many agents a message offers as buttons.
const mostNames = 15

// which asks who a message is for.
func (r *room) which(ctx context.Context, m said, text string) {
	live, err := r.d.Live(ctx)
	if err != nil {
		return
	}
	all := r.reach(live)
	say := message{Thread: m.Thread, To: m.Message, Text: unsaid}
	x := ask{Do: "send", Text: text, Message: m.Message, Thread: m.Thread}
	for i, a := range all {
		if i == mostNames {
			say.Text += " There are more: start with a name, such as @" + all[i] + "."
			break
		}
		if i%3 == 0 {
			say.Buttons = append(say.Buttons, nil)
		}
		row := &say.Buttons[len(say.Buttons)-1]
		*row = append(*row, button{cut(a, 40), fmt.Sprint("to:", i)})
		x.Names = append(x.Names, a)
	}
	if id, err := r.say(ctx, say); err == nil {
		r.asks(id, x)
	}
}

// asks keeps what a message with buttons asks.
func (r *room) asks(id string, x ask) {
	if len(r.k.Asks) > 50 {
		clear(r.k.Asks)
	}
	r.k.Asks[id] = x
	r.save()
}

// ours says whether a message in a thread is for the bot, where others write
// too: it's in an agent's thread, or names one.
func (r *room) ours(m said) bool {
	if slices.Contains([]string{"@", "/", "!"}, m.Text[:min(1, len(m.Text))]) || r.of(m.To) != "" || r.noteOf(m.To) != nil {
		return true
	}
	if _, ok := r.k.Own[m.Thread]; ok {
		return true
	}
	for _, th := range r.k.Topics {
		if th == m.Thread {
			return true
		}
	}
	return false
}

// starts says whether it's the code the user pairs with.
func (r *room) starts(text string) bool {
	word, code, _ := strings.Cut(strings.TrimSpace(text), " ")
	if w := strings.ToLower(strings.TrimLeft(word, "/!")); w != "start" {
		return false
	}
	code = strings.TrimSpace(code)
	p := r.code()
	if r.me.typed() {
		code = strings.ToUpper(code)
	}
	if p.is(code) {
		return true
	}
	if r.me.typed() && p.waits() && code != "" { // it's short, so there are few tries
		if p.tries++; p.tries >= 10 {
			p = pairing{}
		}
		r.pair(p)
	}
	return false
}

func (r *room) hello() string {
	return "This is agentyard on " + cmp.Or(r.s.c.Computer, "your computer") + ". It listens to you alone."
}

// toast says what the message itself will say too: only where that passes by.
func (r *room) toast(say func(string), text string) {
	if !r.me.Toasts {
		text = ""
	}
	say(text)
}
