package messages_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/wire"
)

// top are the texts of an agent's menu over the first of what every agent's
// has, a submenu's under its own.
func top(r *uitest.Rig, agent string) (out []string) {
	first, _, _ := strings.Cut(strings.Join(texts(r.App.AgentMenu(agent)), "\n"), "\n\n")
	if !strings.Contains(first, "message") && !strings.Contains(first, "reply") {
		return nil
	}
	return strings.Split(first, "\n")
}

func texts(items []kit.MenuItem) (out []string) {
	for _, x := range items {
		out = append(out, x.Text)
		for _, y := range texts(x.Items) {
			out = append(out, "- "+y)
		}
	}
	return out
}

func is(t *testing.T, r *uitest.Rig, agent string, want ...string) {
	t.Helper()
	if got := top(r, agent); !slices.Equal(got, want) {
		t.Errorf("%s: %q, want %q", agent, got, want)
	}
}

func queue(m *coretest.Mesh, tasks ...wire.Task) {
	for _, x := range tasks {
		x.Status = "submitted"
		if x.Queued == "reply" {
			x.Status = "completed"
		}
		m.Snap.Tasks = append(m.Snap.Tasks, x)
	}
}

// A queued message is sent from the sidebar, without leaving what's on screen.
func TestSendFromTheSidebar(t *testing.T) {
	m := coretest.Sample()
	queue(m, wire.Task{TaskID: "t-20", From: "lead", To: "web", Message: "Use the new colours.", Queued: "message", Created: "2027-01-01T10:00:00Z"})
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.App.ShowAgent("api")
	r.Settle()
	is(t, r, "web", "Send the message from lead now")
	is(t, r, "api")
	r.Daemon.SentNote = "web is in the middle of a turn: it has the message, and takes it up as soon as it can."
	r.ChooseAgent("web", "Send the message from lead now")
	r.Called("SendNow t-20")
	r.Has("Sent t-20", "web is in the middle of a turn")
	if v := r.App.View.Peek(); v.Agent != "api" {
		t.Errorf("it went to %+v", v)
	}
	r.Until("nothing to send", func() bool { return top(r, "web") == nil })
}

// Of several, all go, the oldest first, or one. A reply waits at who asked.
func TestSendSeveral(t *testing.T) {
	m := coretest.Sample()
	queue(m,
		wire.Task{TaskID: "t-22", From: "api", To: "web", Message: "The route\nis /v2/users, " + strings.Repeat("and so on ", 20), Queued: "message", Created: "2027-01-01T10:02:00Z"},
		wire.Task{TaskID: "t-21", From: "web", To: "docs", Message: "Write it down", Summary: "Done.", Queued: "reply", Created: "2027-01-01T10:01:00Z"})
	r := uitest.New(t, uitest.Options{Mesh: m})
	is(t, r, "web", "Send all 2 queued messages now", "Send one of them now", "- docs: reply: Done.", "- api: The route is /v2/users, and so on and so on and so…")
	items := r.App.AgentMenu("web")
	one := items[1].Items[1]
	items[0].Run()
	r.Settle()
	r.Called("SendNow t-21")
	r.Called("SendNow t-22")
	calls := strings.Join(r.Daemon.Calls(), "\n")
	if strings.Index(calls, "SendNow t-21") > strings.Index(calls, "SendNow t-22") {
		t.Errorf("the newer went first: %s", calls)
	}
	r.Until("nothing to send", func() bool { return top(r, "web") == nil })
	one.Run() // from a menu that was open all the while
	r.Settle()
	r.Has("Nothing to send", "It went in by itself meanwhile.")
}

// One that fails is told, and the others go all the same.
func TestSendFails(t *testing.T) {
	m := coretest.Sample()
	queue(m, wire.Task{TaskID: "t-20", From: "lead", To: "web", Queued: "message"})
	r := uitest.New(t, uitest.Options{Mesh: m})
	r.Daemon.Fail("SendNow", errors.New("devbox's agentyard is older"))
	r.App.AgentMenu("web")[0].Run()
	r.Settle()
	r.Has("Sending t-20 now failed", "devbox's agentyard is older")
}

// What waits for the user is never sent from a menu: it's read first.
func TestHeldIsOnlyShown(t *testing.T) {
	m := coretest.Sample()
	edit(m, "t-14", func(x *wire.Task) { x.Queued = "message" }) // as the daemon says it of one to accept
	r := uitest.New(t, uitest.Options{Mesh: m})
	is(t, r, "docs", "Review 1 message waiting for you…")
	is(t, r, "infra@devbox", "Review 1 message waiting for you…")
	r.App.AgentMenu("docs")[0].Run()
	r.Settle()
	if v := r.App.View.Peek(); v.Kind != app.Messages {
		t.Errorf("it shows %+v", v)
	}
	if calls := strings.Join(r.Daemon.Calls(), "\n"); strings.Contains(calls, "SendNow") || strings.Contains(calls, "Accept") {
		t.Errorf("it was let in: %s", calls)
	}
}

// A row stands for its instances, and for its subagents while they're folded
// away, as its count does.
func TestSendToSubagents(t *testing.T) {
	m := coretest.Sample()
	m.AddSubs()
	queue(m,
		wire.Task{TaskID: "t-20", From: "web", To: "web/tests", Message: "One more", Queued: "message", Created: "2027-01-01T10:00:00Z"},
		wire.Task{TaskID: "t-21", From: "lead", To: "web", Message: "Hello", Queued: "message", Created: "2027-01-01T10:01:00Z"})
	r := uitest.New(t, uitest.Options{Mesh: m})
	is(t, r, "web", "Send the message from lead now")
	is(t, r, "web/tests", "Send the message from web now")
	r.App.Fold("web", true)
	r.Settle()
	is(t, r, "web", "Send all 2 queued messages now", "Send one of them now", "- web to web/tests: One more", "- lead: Hello")
}

// What a linked machine's own agents sent isn't in this one's list.
func TestQueuedElsewhere(t *testing.T) {
	m := coretest.Sample()
	m.Snap.Tasks = nil
	for i, c := range m.Snap.Cards {
		if c.Address == "infra@devbox" {
			m.Snap.Cards[i].Inbox = &registry.Inbox{Queued: 2}
		}
	}
	r := uitest.New(t, uitest.Options{Mesh: m})
	is(t, r, "infra@devbox", "2 messages queued on devbox, by agents there")
}
