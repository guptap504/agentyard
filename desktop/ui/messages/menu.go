package messages

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
)

// reader is the agent a queued message is typed into: a reply goes to who
// sent the task.
func reader(t core.Task) string {
	if t.Queued == "reply" {
		return t.From
	}
	return t.To
}

// writer is who it's from.
func writer(t core.Task) string {
	if t.Queued == "reply" {
		return t.To
	}
	return t.From
}

// waitsFor is whether t waits for the agent in the sidebar's row of agent,
// which stands for its instances, and while they're folded away for its
// subagents.
func (v *view) waitsFor(agent, reader string) bool {
	return app.FirstOf(reader) == agent || v.a.Folded.Peek()[agent] && app.MainOf(reader) == agent
}

// menu is the top of an agent's menu while messages wait for it: to send them
// now, without going to Messages. What needs the user's word is only shown
// there, where they can read all of it first.
func (v *view) menu(agent string) []kit.MenuItem {
	snap := v.a.Snap.Peek()
	var queued, asks []core.Task
	for _, t := range snap.Tasks {
		switch {
		case (t.Held == "approval" || t.Held == "accept") && v.waitsFor(agent, t.To):
			asks = append(asks, t)
		case t.Queued != "" && v.waitsFor(agent, reader(t)):
			queued = append(queued, t)
		}
	}
	oldest := func(p, q core.Task) int { return strings.Compare(p.Created, q.Created) }
	slices.SortStableFunc(queued, oldest)
	slices.SortStableFunc(asks, oldest)
	var out []kit.MenuItem
	if len(asks) > 0 {
		out = append(out, kit.MenuItem{Text: "Review " + kit.Plural(len(asks), "message") + " waiting for you…", Run: func() { v.a.Go(app.Target{Task: asks[0].TaskID}) }})
	}
	switch len(queued) {
	case 0:
		// A linked machine says how many wait there, and has its own agents'
		// to send.
		if x := v.a.PeekAgent(agent); x != nil && app.Host(x.Card) != "" && x.Inbox != nil && x.Inbox.Queued > 0 {
			out = append(out, kit.MenuItem{Text: kit.Plural(x.Inbox.Queued, "message") + " queued on " + app.Host(x.Card) + ", by agents there", Disabled: true})
		}
	case 1:
		what := "message"
		if queued[0].Queued == "reply" {
			what = "reply"
		}
		out = append(out, kit.MenuItem{Text: "Send the " + what + " from " + name(writer(queued[0])) + " now", Run: func() { v.sendAll(queued) }})
	default:
		one := kit.MenuItem{Text: "Send one of them now"}
		for _, t := range queued {
			from := name(writer(t))
			if to := reader(t); app.FirstOf(to) != agent {
				from += " to " + to
			}
			text := t.Message
			if t.Queued == "reply" {
				text = "reply: " + cmp.Or(t.Summary, t.Message)
			}
			one.Items = append(one.Items, kit.MenuItem{Text: from + ": " + start(text, 50), Run: func() { v.sendAll([]core.Task{t}) }})
		}
		out = append(out, kit.MenuItem{Text: "Send all " + kit.Plural(len(queued), "queued message") + " now", Run: func() { v.sendAll(queued) }}, one)
	}
	return out
}

// start is the start of an agent's text, on one line.
func start(text string, n int) string {
	r := []rune(strings.Join(strings.Fields(kit.Calm(text)), " "))
	if len(r) > n {
		return strings.TrimSpace(string(r[:n])) + "…"
	}
	return string(r)
}

// sendAll sends them now, the oldest first. One that went in by itself while
// the menu was open is no failure.
func (v *view) sendAll(ts []core.Task) {
	still := map[string]bool{}
	for _, t := range v.a.Snap.Peek().Tasks {
		still[t.TaskID] = t.Queued != ""
	}
	ts = slices.DeleteFunc(slices.Clone(ts), func(t core.Task) bool { return !still[t.TaskID] })
	if len(ts) == 0 {
		v.a.Hint("Nothing to send", "It went in by itself meanwhile.")
		return
	}
	what := ts[0].TaskID
	if len(ts) > 1 {
		what = kit.Plural(len(ts), "message")
	}
	app.Go(v.a, func() (string, error) {
		var notes []string
		var errs []error
		for _, t := range ts {
			note, err := v.a.Core.SendNow(t.TaskID)
			if err != nil {
				errs = append(errs, err)
			} else if note != "" && !slices.Contains(notes, note) {
				notes = append(notes, note)
			}
		}
		return strings.Join(notes, "\n"), errors.Join(errs...)
	}, func(note string, err error) {
		if err != nil {
			v.a.Fail("Sending "+what+" now", err)
		} else if note != "" {
			v.a.Hint("Sent "+what, note)
		}
	})
}
