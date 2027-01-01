package chat

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/vcs"
	"github.com/guptap504/agentyard/internal/wire"
)

// commands are those the service lists for the user. Where one is about an
// agent, its name follows, or it's the one whose topic it's in.
var commands = []command{
	{"status", "How your agents are", ""},
	{"waiting", "What waits for you, shown again", ""},
	{"tasks", "What your agents are at", ""},
	{"screen", "An agent's screen", "agent"},
	{"changes", "What changed in an agent's folder", "agent"},
	{"interrupt", "End what an agent is doing now", "agent"},
	{"stop", "Stop an agent", "agent"},
	{"restart", "Restart an agent", "agent"},
	{"mute", "No notices for a while, such as 2h, or off", "time"},
	{"help", "How to write to an agent", ""},
}

type command struct{ name, about, takes string }

// slash is a command as it's written there.
func (r *room) slash(c string) string { return cmp.Or(r.me.Slash, "/") + c }

// command does one, and says whether it was one.
func (r *room) command(ctx context.Context, m said, word, rest string) bool {
	tell := func(text string) { r.say(ctx, message{Thread: m.Thread, Text: text}) }
	word = "/" + strings.ToLower(strings.SplitN(word[1:], "@", 2)[0])
	switch word {
	case "/start", "/help":
		tell(r.help(ctx))
	case "/status":
		tell(r.status(ctx))
	case "/waiting":
		r.waiting(ctx, m)
	case "/tasks":
		tell(r.tasks(ctx))
	case "/mute":
		tell(r.mute(rest))
	case "/screen":
		r.screen(ctx, m, rest)
	case "/changes", "/stop", "/restart", "/interrupt":
		if word != "/changes" && !r.chat().Talk.Act {
			tell("This bot only tells you things. To do that with it, turn that on in agentyard: Connectors, " + r.name() + ".")
			break
		}
		a, live, ok := r.one(ctx, m, rest)
		if !ok {
			break
		}
		if word == "/changes" {
			st, err := r.d.Changes(ctx, a)
			if err != nil {
				tell(safe(err.Error()))
				break
			}
			tell("**" + a + "**\n" + changes(st))
			break
		}
		r.steer(ctx, m, a, word[1:], live[a])
	default:
		return r.byName(ctx, m, word[1:], rest)
	}
	return true
}

// one is the agent a command is about.
func (r *room) one(ctx context.Context, m said, name string) (string, map[string]registry.Live, bool) {
	text := ""
	if name != "" {
		text = "@" + strings.TrimPrefix(name, "@")
	}
	no := func(text string) (string, map[string]registry.Live, bool) {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: text})
		return "", nil, false
	}
	to, _, problem := r.whom(ctx, m, text)
	if problem != "" {
		return no(problem)
	}
	live, err := r.d.Live(ctx)
	if err != nil {
		return no("agentyard can't tell now: " + safe(err.Error()))
	}
	if why := r.away(live, to[0]); why != "" {
		return no(to[0] + " can't be reached now: " + why + ".")
	}
	return to[0], live, true
}

// ask is a question with a button: what the user wants done with an agent
// that's at something.
//
// With Do "send", it's whom the Text of a message is for, one of Names.
type ask struct {
	Agent, Do             string
	Names                 []string `json:",omitempty"`
	Text, Message, Thread string   `json:",omitempty"`
}

// by says whether it's one of these that it's about.
func (x ask) by(has func(string) bool) bool {
	return x.Do == "send" || has(x.Agent)
}

var steered = map[string][2]string{"stop": {"Stop it", "stopped"}, "restart": {"Restart it", "restarting"}, "interrupt": {"", "told to end what it's doing"}}

func (r *room) steer(ctx context.Context, m said, a, do string, l registry.Live) {
	tell := func(x message) string {
		x.Thread, x.To = m.Thread, m.Message
		id, _ := r.say(ctx, x)
		return id
	}
	switch {
	case do == "interrupt" && l.State == state.Blocked:
		tell(message{Text: a + " waits for your answer at a prompt. See it with " + r.slash("screen") + " " + a + ": Esc there ends it."})
		return
	case do == "stop" && l.State == state.Stopped:
		tell(message{Text: a + " isn't running."})
		return
	case do != "interrupt" && slices.Contains([]state.State{state.Working, state.Waiting, state.Blocked}, l.State):
		if id := tell(message{Text: a + " is at something, which ends with that. It keeps its conversation.", Buttons: [][]button{{{steered[do][0], "do"}, {"Leave it", "leave"}}}}); id != "" {
			r.asks(id, ask{Agent: a, Do: do})
		}
		return
	}
	tell(message{Text: r.steered(ctx, a, do)})
}

func (r *room) steered(ctx context.Context, a, do string) string {
	err := r.d.Steer(ctx, a, do)
	r.s.c.Log.Info("chats: the user has "+a+" "+do+" in "+r.name(), "agent", a, "ok", err == nil)
	if err != nil {
		return safe(err.Error())
	}
	return a + " is " + steered[do][1] + "."
}

// chose is the button of an ask.
func (r *room) chose(ctx context.Context, m said, x ask) {
	delete(r.k.Asks, m.Message)
	r.save()
	if x.Do == "send" {
		n, err := strconv.Atoi(strings.TrimPrefix(m.Text, "to:"))
		if err != nil || n < 0 || n >= len(x.Names) {
			return
		}
		_ = r.line.Pressed(ctx, m.Press, "")
		a := x.Names[n]
		if !r.chat().Talk.Has(a) {
			_ = r.line.Edit(ctx, m.Message, message{Text: a + " can't be reached here any more."})
			return
		}
		_ = r.line.Edit(ctx, m.Message, message{Text: "That's for " + a + "."})
		r.remember(m.Message, a)
		r.hand(ctx, said{Thread: x.Thread, Message: x.Message}, []string{a}, x.Text)
		return
	}
	text := x.Agent + " goes on."
	if m.Text == "do" {
		_ = r.line.Pressed(ctx, m.Press, "")
		live, _ := r.d.Live(ctx)
		if why := r.away(live, x.Agent); why != "" {
			text = x.Agent + " can't be reached now: " + why + "."
		} else {
			text = r.steered(ctx, x.Agent, x.Do)
		}
	} else {
		_ = r.line.Pressed(ctx, m.Press, "")
	}
	_ = r.line.Edit(ctx, m.Message, message{Text: text})
}

// waiting shows what waits for the user again, below.
func (r *room) waiting(ctx context.Context, m said) {
	live, err := r.d.Live(ctx)
	if err != nil {
		r.say(ctx, message{Thread: m.Thread, Text: "agentyard can't tell now: " + safe(err.Error())})
		return
	}
	n := 0
	for key, x := range maps.Clone(r.k.Notes) {
		if x.Task == "" && r.away(live, x.Agent) != "" || x.Task != "" && !r.knows(x.Task) {
			continue
		}
		if err := r.line.Edit(ctx, x.Message, message{Text: "This is shown again below."}); err != nil && ctx.Err() == nil {
			r.s.c.Log.Warn("chats: can't change a message", "error", err.Error())
		}
		delete(r.k.Notes, key)
		n++
	}
	r.save()
	tell := r.chat().Talk.Tell
	was := len(r.k.Notes)
	r.now = true // look shows all there is, muted or not
	if tell {
		r.look(ctx)
	}
	r.now = false
	if tell && len(r.k.Notes) > was {
		return
	}
	var names []string
	for _, a := range r.reach(live) {
		if live[a].State == state.Blocked || live[a].State == state.Error {
			names = append(names, a)
		}
	}
	text := "Nothing waits for you."
	if len(names) > 0 {
		text = quoted(names) + " need you. See with " + r.slash("screen") + " " + names[0] + "."
		if len(names) == 1 {
			text = names[0] + " needs you. See with " + r.slash("screen") + " " + names[0] + "."
		}
	}
	r.say(ctx, message{Thread: m.Thread, Text: text})
}

// mostTasks is how many /tasks shows.
const mostTasks = 15

func (r *room) tasks(ctx context.Context) string {
	t := r.chat().Talk
	all := r.d.Tasks()
	for _, far := range r.afar {
		all = append(all, far...)
	}
	for _, x := range r.k.Sent { // those on other machines are kept there
		if strings.Contains(x.Task, "@") && !slices.ContainsFunc(all, func(t wire.Task) bool { return t.TaskID == x.Task }) {
			if full, err := r.d.TaskDetail(x.Task); err == nil {
				all = append(all, full)
			}
		}
	}
	var b strings.Builder
	n := 0
	for _, x := range all {
		if closed(x.Status) || !t.Has(x.To) && !t.Has(x.From) {
			continue
		}
		if n++; n > mostTasks {
			continue
		}
		how := ""
		switch {
		case x.Held == "approval", x.Held == "accept":
			how = " (waits for you)"
		case x.Status != wire.TaskWorking:
			how = " (not begun)"
		}
		fmt.Fprintf(&b, "**%s → %s**%s: %s\n", you(x.From), safe(x.To), how, cut(safe(strings.Join(strings.Fields(x.Message), " ")), 100))
	}
	for _, x := range r.k.Waits {
		n++
		fmt.Fprintf(&b, "**you → %s** (kept until it can be reached): %s\n", x.Agent, cut(safe(x.Text), 100))
	}
	switch {
	case n == 0:
		return "No tasks are open."
	case n > mostTasks:
		fmt.Fprintf(&b, "And more: see agentyard, Messages.")
	}
	return b.String()
}

func you(from string) string {
	if from == broker.UserSender {
		return "you"
	}
	return safe(from)
}

// mute has it tell nothing that isn't an answer, for a while.
func (r *room) mute(rest string) string {
	rest = strings.ToLower(strings.TrimSpace(rest))
	if slices.Contains([]string{"off", "0", "stop", "no"}, rest) {
		r.k.Mute = time.Time{}
		r.save()
		return "You hear again when an agent needs you."
	}
	d := time.Hour
	if rest != "" {
		n, unit := rest, time.Hour
		for s, u := range map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour} {
			if x, ok := strings.CutSuffix(rest, s); ok {
				n, unit = x, u
			}
		}
		x, err := strconv.Atoi(strings.TrimSpace(n))
		if err != nil || x < 1 || x > 1000 {
			return "For how long? Such as " + r.slash("mute 30m, ") + r.slash("mute 2h, ") + r.slash("mute 1d, or ") + r.slash("mute off.")
		}
		d = min(time.Duration(x)*unit, 30*24*time.Hour)
	}
	r.k.Mute = clock().Add(d)
	r.save()
	return "No notices for " + long(d) + ". You still get answers to what you write. " + r.slash("waiting") + " shows what waits, and " + r.slash("mute off") + " ends this."
}

func (r *room) muted() bool { return !r.now && clock().Before(r.k.Mute) }

// long is a time in words.
func long(d time.Duration) string {
	n, unit := int(d.Round(time.Minute)/time.Minute), "minute"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Round(time.Hour)/(24*time.Hour)), "day"
	case d >= 2*time.Hour || d == time.Hour:
		n, unit = int(d.Round(time.Hour)/time.Hour), "hour"
	}
	if n = max(n, 1); n != 1 {
		unit += "s"
	}
	return fmt.Sprintf("%d %s", n, unit)
}

// mostFiles is how many /changes names.
const mostFiles = 30

func changes(st vcs.Status) string {
	if !st.Repo {
		return "Its folder has no git repository."
	}
	var b strings.Builder
	switch {
	case st.Branch != "":
		b.WriteString("On `" + safe(st.Branch) + "`")
	default:
		b.WriteString("On no branch, at `" + safe(st.Head) + "`")
	}
	if st.Ahead > 0 {
		fmt.Fprintf(&b, ", %d not pushed", st.Ahead)
	}
	if st.Behind > 0 {
		fmt.Fprintf(&b, ", %d not pulled", st.Behind)
	}
	if st.Op != "" {
		b.WriteString(", in the middle of a " + safe(st.Op))
	}
	if len(st.Files) == 0 {
		return b.String() + ". Nothing is uncommitted."
	}
	fmt.Fprintf(&b, ". Uncommitted: %d\n", len(st.Files))
	for i, f := range st.Files {
		if i == mostFiles {
			fmt.Fprintf(&b, "and %d more", len(st.Files)-i)
			break
		}
		how := "changed"
		switch x := strings.TrimSpace(f.Index + f.Work); {
		case f.Conflict:
			how = "conflict"
		case strings.ContainsAny(x, "?A"):
			how = "new"
		case strings.Contains(x, "D"):
			how = "deleted"
		case strings.Contains(x, "R"):
			how = "renamed"
		}
		b.WriteString(how + " `" + safe(strings.ReplaceAll(f.Path, "`", "'")) + "`\n")
	}
	return b.String()
}
