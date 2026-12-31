package agent

import (
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/icon"
	"github.com/guptap504/agentyard/desktop/ui/kit"
	"github.com/guptap504/agentyard/internal/disk"
)

// removal is Remove from agentyard… of an agent, until it's answered.
type removal struct {
	agent, where, folder string
	there                string   // " on <machine>", for another machine's
	unsaved              []string // its files with changes that aren't saved
	asked                *ui.Signal[bool]
	takes                *ui.Signal[*core.Removal] // what goes with it, once asked
	why                  *ui.Signal[string]        // why that couldn't be told
	purge                *ui.Signal[bool]
	browser              bool     // its browser has a profile of its own
	main                 string   // the agent it's a subagent of, "" for a whole agent
	subs                 []string // its own subagents, which go with it
}

// remove asks before an agent is taken out: what stays, what closes, and
// whether what agentyard keeps of it is deleted too.
func (v *view) remove(agent string) {
	a, x := v.a, v.a.PeekAgent(agent)
	if x == nil {
		return
	}
	q := &removal{agent: agent, where: "mesh.yaml", unsaved: a.Unsaved(agent), browser: a.OwnBrowser(agent),
		asked: ui.NewSignal(false), takes: ui.NewSignal(&core.Removal{}), why: ui.NewSignal(""), purge: ui.NewSignal(false)}
	q.main = x.Parent
	for _, y := range app.SubsOf(a.Snap.Peek(), agent) {
		q.subs = append(q.subs, y.Name)
	}
	if h := app.Host(x.Card); h != "" {
		q.where = h + "'s mesh.yaml (and this computer's list)"
		q.there = " on " + h
	}
	if x.Path != nil && *x.Path != "" {
		q.folder = " (" + *x.Path + ")"
	}
	v.removing.Set(q)
	app.Go(a, func() (core.Removal, error) { return a.Core.Removal(agent) }, func(r core.Removal, err error) {
		if err != nil {
			q.why.Set(err.Error())
		}
		q.takes.Set(&r)
		q.asked.Set(true)
	})
}

// removeDialog is its dialog.
func (v *view) removeDialog() {
	now := ui.NewSignal[*removal](nil) // kept as it closes, for its way out
	open := follow(func() bool { return v.removing.Get() != nil }, func(on bool) {
		if !on {
			v.removing.Set(nil)
		}
	})
	ui.Watch(v.removing.Get, func(q, _ *removal) {
		if q != nil {
			now.Set(q)
		}
	})
	with := func(fn func(*removal)) func() {
		return func() {
			ui.DynamicOn(now.Get, func(q *removal) {
				if q != nil {
					fn(q)
				}
			})
		}
	}
	kit.Dialog{Title: "Remove an agent", Icon: icon.Trash2, Width: 520,
		TitleOf: func() string {
			if q := now.Get(); q != nil {
				return "Remove " + q.agent + "?"
			}
			return ""
		},
		Body: with(func(q *removal) { q.body() }),
		Footer: with(func(q *removal) {
			kit.Button(kit.Outline, kit.MD, nil, "Cancel", func() { v.removing.Set(nil) }).AutoFocus() // nothing goes for an Enter pressed once too often
			ui.DynamicOn(q.action, func(action string) {
				kit.Button(kit.Danger, kit.MD, nil, action, func() { v.removeNow(q) }).Disabled(func() bool { return !q.asked.Get() })
			})
		}),
	}.Show(open)
}

func (v *view) removeNow(q *removal) {
	purge := q.purge.Peek()
	v.removing.Set(nil)
	v.a.Act("Removing "+q.agent, func() error {
		err := v.a.Core.Remove(q.agent, purge)
		if now := v.a.Core.Now(); now.Agent(q.agent) == nil { // out, even if not all of it could be deleted
			v.a.Post(func() { v.a.Discard(q.agent) })
		}
		return err
	})
}

func (q *removal) action() string {
	switch purge := q.purge.Get(); {
	case len(q.unsaved) > 0 && purge:
		return "Discard, remove and delete"
	case len(q.unsaved) > 0:
		return "Discard and remove"
	case purge:
		return "Remove and delete"
	}
	return "Remove"
}

func (q *removal) body() {
	if len(q.unsaved) > 0 {
		ui.Text("Your changes to "+app.Files(q.unsaved)+" aren't saved, and removing it forgets them.").Style(kit.Wide, s.TextColor(kit.Amber))
	}
	if q.main != "" {
		ui.Text(func() string {
			out := "It stops, and its entry leaves " + strings.TrimSuffix(q.where, " (and this computer's list)") + ". " + q.main + ", its sandbox and its folder stay as they are"
			if q.purge.Get() {
				return out + "."
			}
			return out + ", and so does this one's conversation: adding a subagent of the same name picks it up."
		}).Style(kit.Wide)
	} else {
		q.whole()
	}
	ui.Show(func() bool { return !q.asked.Get() }, func() {
		ui.Text("Looking at what it has open and keeps…").Role(ui.RoleStatus).Style(kit.Wide, kit.Small)
	})
	ui.Show(func() bool { return q.takes.Get().Terminals.Open > 0 }, func() {
		ui.Text(func() string { return closing(q.takes.Get().Terminals) }).Style(kit.Wide)
	})
	ui.Show(func() bool { return q.why.Get() != "" }, func() {
		ui.Text(func() string { return "What it has open and keeps can't be told: " + q.why.Get() }).Style(kit.Wide, kit.Small).Selectable()
	})
	ui.DynamicOn(func() string {
		if p := q.takes.Get().Purge; p != nil {
			return deleting(*p)
		}
		return ""
	}, func(label string) {
		if label != "" {
			detail := "Its saved state and logins. Never the project folder."
			switch {
			case q.main != "":
				detail = "What was said in it. Never the project folder."
			case q.takes.Peek().Purge.Template:
				detail = "Its saved state and logins, and the template that no other agent uses. Never the project folder."
			}
			kit.Checkbox(q.purge, label, detail)
		}
	})
}

// whole says what goes with an agent that's not a subagent.
func (q *removal) whole() {
	ui.Text(func() string {
		out := "Its agent stops and its entry leaves " + q.where + ". The project folder" + q.folder + " stays"
		if q.purge.Get() {
			return out + ": nothing in it is deleted."
		}
		return out + ", and so does what agentyard keeps for the agent: its saved state (history, logins) and its sandbox, if it has one. " +
			"Adding the folder again picks them up; agentyard remove --purge" + q.there + " deletes them."
	}).Style(kit.Wide)
	if q.browser {
		ui.Text("Its browser's own profile is deleted, with the cookies, sign-ins and history in it.").Style(kit.Wide)
	}
	if len(q.subs) > 0 {
		ui.Text(kit.Plural(len(q.subs), "subagent") + " of it " + map[bool]string{true: "goes", false: "go"}[len(q.subs) == 1] + " too: " + strings.Join(q.subs, ", ") + ".").Style(kit.Wide)
	}
}

// closing says which terminals a removal closes.
func closing(t core.Terminals) string {
	out := "Its " + strconv.Itoa(t.Open) + " open terminals are closed, with what runs in them"
	if t.Open == 1 {
		out = "Its open terminal is closed, with what runs in it"
	}
	if len(t.Programs) > 0 {
		out += ": " + strings.Join(t.Programs, ", ")
	}
	return out + "."
}

// deleting is the choice to delete what agentyard keeps of the agent.
func deleting(p core.Purge) string {
	what := "history"
	switch {
	case p.Sandbox != "" && p.State:
		what = p.Sandbox + " and history"
	case p.Sandbox != "":
		what = p.Sandbox
	}
	if p.Bytes > 0 { // a subagent's isn't measured
		what += ", " + disk.Human(p.Bytes)
	}
	return "Also delete its " + what + ". This can't be undone."
}
