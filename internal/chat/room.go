package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/connectors"
	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
	"github.com/guptap504/agentyard/internal/sys"
	"github.com/guptap504/agentyard/internal/wire"
)

// room is one connector's private chat with the user. All it does there, it
// does one after the other.
type room struct {
	s    *Service
	id   string // the connector's
	line *line
	stop context.CancelFunc
	done chan struct{}
	wake chan struct{}

	mu      sync.Mutex
	at      connectors.Chat
	p       pairing
	me      me
	on      bool
	trouble string
	note    string

	k     kept
	left  error                // why the bot can't write to the user, if it can't
	first map[string]time.Time // when what may be told was first seen
	far   time.Time            // when tasks on other machines were last asked for
	here  time.Time            // when the user last said something there
	asked time.Time            // when the bot was last asked whether it has topics
	// busied is when the chat last showed that an answer is on its way.
	busied time.Time
	now    bool                   // what waits is shown, also while it's quiet
	afar   map[string][]wire.Task // what waits for the user on other machines that answered
	d      Agents
	back   chan back // what the one that stood in for this did

	// Of one that stands in for another computer's (stand.go):
	in             *standby
	host, computer string // what that computer calls this machine, and its own name

	asking  sync.Mutex
	lease   lease  // under mu, as what follows
	saved   []byte // k as it was last saved
	saves   int
	turn    int      // k's
	threads []string // k's
	mark    string   // k's
	from    spot
	offered bool      // the service knows the agents' names
	marked  time.Time // when it last said that it listens
	hurry   func()    // ends the look that is going on
	breaks  int       // how often the other one may have listened meanwhile
}

// kept is where it is, for the next daemon.
type kept struct {
	Next   spot              `json:"next"`             // in what the service sent
	Bot    string            `json:"bot,omitempty"`    // whose updates those are
	User   string            `json:"user,omitempty"`   // whose chat the rest is about, with which bot
	Topics map[string]string `json:"topics,omitempty"` // the thread of each agent
	Own    map[string]string `json:"own,omitempty"`    // the agent of each thread the user began
	About  []about           `json:"about,omitempty"`  // which agent a message is of, the newest last
	Sent   []sent            `json:"sent,omitempty"`   // the user's tasks that are open
	Notes  map[string]*note  `json:"notes,omitempty"`  // what was told and isn't over: agent:… or task:…
	Heard  map[string]string `json:"heard,omitempty"`  // agents' own tasks, and how far they were told
	Seen   []string          `json:"seen,omitempty"`   // the user's last messages: a service may give one twice
	Turns  map[string]turn   `json:"turns,omitempty"`  // whom the next message in a thread is for, as the user said before
	Named  []string          `json:"named,omitempty"`  // the agents the service was told of
	Mark   string            `json:"mark,omitempty"`   // the message that says who listens (attend), of which standby
	MarkOf string            `json:"mark_of,omitempty"`
	Waits  []sent            `json:"waits,omitempty"` // what the user wrote to agents that can't be reached now
	Did    []string          `json:"did,omitempty"`   // what was passed on last, by did: both may get or keep one
	Asks   map[string]ask    `json:"asks,omitempty"`  // by their message
	Mute   time.Time         `json:"mute,omitzero"`
	Turn   int               `json:"turn,omitempty"` // the last of the machine that stands in
	Over   []string          `json:"over,omitempty"` // in its turn: the tasks and notes that were ended
}

type about struct{ Message, Agent string }

type sent struct {
	Task, Agent, Thread, Message string
	Text                         string `json:",omitempty"` // of one in Waits
}

type note struct {
	Agent, Task string
	Message     string // the one with the buttons
	Text        string
	Shown       string // the prompt's
	State       string
}

// turn is for one message, soon.
type turn struct {
	Agent string
	Until time.Time
}

const (
	mostAbout = 400
	mostSeen  = 300
)

func newRoom(s *Service, c connectors.Chat, p pairing) *room {
	r := &room{s: s, id: c.ID, at: c, p: p, line: newLine(s.ctx, c, s.c.Via), done: make(chan struct{}), wake: make(chan struct{}, 1), first: map[string]time.Time{}, d: s.c.Agents, back: make(chan back)}
	return r
}

func (k *kept) fill() {
	if k.Topics == nil {
		k.Topics = map[string]string{}
	}
	if k.Own == nil {
		k.Own = map[string]string{}
	}
	if k.Notes == nil {
		k.Notes = map[string]*note{}
	}
	if k.Asks == nil {
		k.Asks = map[string]ask{}
	}
	if k.Turns == nil {
		k.Turns = map[string]turn{}
	}
}

func (r *room) save() {
	b, err := json.Marshal(r.k)
	r.known()
	if err == nil && r.in != nil {
		err = r.in.keep(b)
	} else if err == nil {
		r.mu.Lock()
		r.saved, r.turn = b, r.k.Turn
		r.saves++
		r.mu.Unlock()
		err = sys.WriteAtomic(r.s.c.Set.TalkState(r.id), b, 0o600)
	}
	if err != nil {
		r.s.c.Log.Warn("chats: can't keep where "+r.name()+" is", "error", err.Error())
	}
}

func (r *room) name() string { return r.chat().Name }

func (r *room) chat() connectors.Chat {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.at
}

func (r *room) code() pairing {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p
}

func (r *room) set(c connectors.Chat) {
	r.mu.Lock()
	other := r.at.Talk.Standby != c.Talk.Standby
	r.at = c
	if other && r.hurry != nil {
		r.hurry()
	}
	r.mu.Unlock()
	r.where()
	r.nudge()
}

// known is what the listener has of k.
func (r *room) known() {
	r.mu.Lock()
	r.threads = slices.AppendSeq(slices.Collect(maps.Values(r.k.Topics)), maps.Keys(r.k.Own))
	r.mark = r.k.Mark
	r.mu.Unlock()
	r.where()
}

// where tells the line where the chat is.
func (r *room) where() {
	if r.line.err != nil {
		return
	}
	at := connectors.ChatAt{Chat: r.to()}
	r.mu.Lock()
	if u := r.at.Talk.User; u != nil {
		at.User = u.ID
	}
	at.Threads = r.threads
	r.mu.Unlock()
	r.line.bot.At(at)
}

func (r *room) pair(p pairing) {
	r.mu.Lock()
	r.p = p
	r.mu.Unlock()
}

func (r *room) nudge() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

func (r *room) is(on bool, trouble string) {
	r.mu.Lock()
	changed := r.trouble != trouble
	r.on, r.trouble = on, trouble
	r.mu.Unlock()
	if changed && trouble != "" {
		r.s.c.Log.Warn("chats: "+r.name()+": "+trouble, "connector", r.id)
	}
}

func (r *room) tell(t *connectors.TalkInfo) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t.On, t.Bot, t.Trouble = r.on && r.at.Talk.User != nil, r.me.Name, r.trouble
	if r.at.Talk.User != nil && r.at.Talk.Topics {
		t.Note = r.note
	}
	if r.at.Talk.Standby != "" && r.at.Talk.User != nil {
		t.Stands, t.Standing = !r.lease.at.IsZero() && r.lease.err == "", r.lease.err
	}
	if r.p.waits() && r.me.ID != "" {
		t.Link, t.Code, t.How = r.me.invite(r.p)
		t.Until = r.p.until
	}
}

// heard is what one look at the service gave.
type heard struct {
	all  []said
	next spot
	err  error
	mild bool // the other one listened too, and lets go
	done chan struct{}
}

func (r *room) run(ctx context.Context) {
	for wait := 5 * time.Second; ; wait = min(2*wait, 2*time.Minute) {
		who, err := r.line.Open(ctx)
		if err == nil {
			r.mu.Lock()
			r.me = who
			r.mu.Unlock()
			break
		}
		if ctx.Err() != nil {
			return
		}
		r.is(false, err.Error())
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
	r.asked = time.Now()
	if r.k.Bot != r.me.ID { // another bot counts its updates from elsewhere
		r.k = kept{Bot: r.me.ID}
		r.k.fill()
		r.save()
	}
	if u := r.chat().Talk.User; u != nil && u.Bot != r.me.ID { // the key is another bot's by now
		if r.in != nil {
			<-ctx.Done()
			return
		}
		crash.Go(func() { _ = r.s.Unpair(r.id) })
		<-ctx.Done()
		return
	}
	r.mine()
	r.known()
	r.is(true, "")
	in := make(chan heard)
	crash.Go(func() { r.listen(ctx, r.k.Next, in) })
	crash.Go(func() { r.renew(ctx) })
	tick := time.NewTicker(r.s.c.Every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case h := <-in:
			if h.err != nil {
				if !h.mild || r.in != nil {
					r.is(false, h.err.Error())
				}
				continue
			}
			for _, m := range h.all {
				r.take(ctx, m)
			}
			if r.left != nil {
				r.is(true, r.left.Error())
			} else {
				r.is(true, "")
			}
			if h.next != r.k.Next {
				r.k.Next = h.next
				r.save()
			}
			close(h.done)
		case b := <-r.back:
			r.k.join(b.k, b.host)
			r.mu.Lock()
			r.from = r.k.Next
			r.mu.Unlock()
			r.save()
			close(b.done)
		case <-r.wake:
		case <-tick.C:
		}
		if r.chat().Talk.User == nil {
			if !r.code().waits() {
				crash.Go(r.s.Changed) // nobody came: it ends
			}
			continue
		}
		if r.lost() {
			continue
		}
		r.look(ctx)
	}
}

// yields is how long one that stands in lets go of the bot after another
// began to listen: that's the computer itself, which can't say so.
const yields = 5 * time.Minute

func (r *room) listen(ctx context.Context, from spot, out chan<- heard) {
	defer r.line.Rest()
	wait, fights := 3*time.Second, 0
	for ctx.Err() == nil {
		if r.hold(ctx); ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		from = further(from, r.from)
		breaks := r.breaks
		r.mu.Unlock()
		h := heard{done: make(chan struct{})}
		var next string
		if h.err = r.yield(ctx); h.err == nil {
			on, done := context.WithCancel(ctx)
			r.mu.Lock()
			r.hurry = done
			r.mu.Unlock()
			wait := pollFor
			if r.in != nil || r.standby() != "" { // to look again who's to listen
				wait = min(wait, r.s.c.Gone/3)
			}
			h.all, next, h.err = r.line.Next(on, string(from), wait)
			hurried := on.Err() != nil
			if done(); h.err != nil && hurried && ctx.Err() == nil {
				continue // from the same place
			}
		}
		h.next = spot(next)
		if ctx.Err() != nil {
			return
		}
		r.mu.Lock()
		slept := r.breaks != breaks
		r.mu.Unlock()
		if h.err == nil && (slept || r.lost()) { // whoever listens now gets these again, unless the other one had them
			continue
		}
		if isKind(h.err, taken) {
			fights++
			h.mild = r.in != nil || r.standby() != "" && fights < 10
		} else {
			fights = 0
		}
		select {
		case <-ctx.Done():
			return
		case out <- h:
		}
		if h.err != nil {
			if isKind(h.err, badKey) {
				wait = 2 * time.Minute
			}
			if h.mild {
				if wait = time.Second; r.in != nil {
					wait = yields
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			wait = min(2*wait, time.Minute)
			continue
		}
		wait, from = 3*time.Second, h.next
		select { // the service forgets these at the next look
		case <-ctx.Done():
			return
		case <-h.done:
		}
	}
}

// mine forgets what was kept of a chat with somebody else, or as another bot.
func (r *room) mine() {
	u := r.chat().Talk.User
	if u == nil {
		return
	}
	if is := u.ID + " " + u.Bot; r.k.User != is {
		r.k = kept{Next: r.k.Next, Bot: r.k.Bot, User: is}
		r.k.fill()
		r.save()
	}
}

// ---- what the user says

// help says how to write to the agents there are.
func (r *room) help(ctx context.Context) string {
	a := "web"
	live, err := r.d.Live(ctx)
	if err == nil {
		all := r.reach(live)
		if len(all) == 0 {
			return "You can reach no agent here yet: choose them in agentyard, Connectors, " + r.name() + "."
		}
		a = all[0]
	}
	where := "Start with an agent's name"
	if r.me.Topics && r.chat().Talk.Topics {
		where = "Write to an agent in its topic, or anywhere with its name first"
	}
	x := cmp.Or(r.me.Slash, "/")
	var b strings.Builder
	b.WriteString(where + ":\n@" + a + " what are you working on?\nOr reply to one of its messages.\n")
	for _, c := range commands {
		b.WriteString("\n" + x + c.name + ": " + c.about)
	}
	return b.String()
}

func (r *room) take(ctx context.Context, m said) {
	c := r.chat()
	if m.Chat == "" {
		return
	}
	if m.Press == "" && r.starts(m.Text) {
		r.meet(ctx, m)
		return
	}
	if u := c.Talk.User; u == nil || u.ID != m.Who {
		return // not the user: no word, and no trace
	}
	if m.Chat != r.to() {
		return // the user too, but somewhere else: others may read along
	}
	if m.Press == "" {
		if slices.Contains(r.k.Seen, m.Message) {
			return
		}
		r.k.Seen = append(r.k.Seen, m.Message)
		r.k.Seen = r.k.Seen[max(0, len(r.k.Seen)-mostSeen):]
	}
	if r.me.Shared && m.Thread != "" && m.Press == "" && !r.ours(m) {
		return
	}
	r.left, r.here = nil, time.Now()
	if m.Press != "" {
		r.press(ctx, m)
		return
	}
	text := strings.TrimSpace(m.Text)
	if m.Other {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "Only text gets through for now."})
		if text == "" {
			return
		}
	}
	word, rest, _ := strings.Cut(text, " ")
	if (strings.HasPrefix(word, "/") || strings.HasPrefix(word, "!")) && r.command(ctx, m, word, strings.TrimSpace(rest)) {
		return
	}
	if !c.Talk.Act {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "This bot only tells you things. To write to agents with it, turn that on in agentyard: Connectors, " + c.Name + "."})
		return
	}
	if n := r.noteOf(m.To); n != nil && n.Task == "" && n.Shown != "" {
		r.answer(ctx, m, n, wire.PromptAnswer{Text: text})
		return
	}
	if n := r.noteOf(m.To); n != nil && n.Task != "" && !strings.HasPrefix(text, "@") {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "Use the buttons of that message to decide. To write to an agent, start with its name."})
		return
	}
	to, text, problem := r.whom(ctx, m, text)
	if t, ok := r.k.Turns[m.Thread]; ok {
		delete(r.k.Turns, m.Thread)
		r.save()
		if (problem == "" || problem == unsaid) && clock().Before(t.Until) && !strings.HasPrefix(strings.TrimSpace(m.Text), "@") && (r.of(m.To) == "" || r.of(m.To) == t.Agent) {
			to, problem = []string{t.Agent}, ""
		}
	}
	if problem == unsaid {
		r.which(ctx, m, text)
		return
	}
	if problem != "" {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: problem})
		return
	}
	if text == "" {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "Say what " + quoted(to) + " should do."})
		return
	}
	if m.Thread != "" && len(to) == 1 && !slices.Contains(slices.Collect(maps.Values(r.k.Topics)), m.Thread) {
		if len(r.k.Own) >= mostAbout {
			clear(r.k.Own)
		}
		r.k.Own[m.Thread] = to[0]
	}
	r.hand(ctx, m, to, text)
}

// hand gives it to those it's for, or keeps it for them.
func (r *room) hand(ctx context.Context, m said, to []string, text string) {
	live, _ := r.d.Live(ctx)
	for _, a := range to {
		x := sent{Agent: a, Thread: m.Thread, Message: m.Message, Text: text}
		why := r.away(live, a)
		if r.unheard(live, a) {
			why = r.standby() + " is only just connected"
		}
		if why != "" {
			if len(r.k.Waits) >= mostWaits {
				r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "That didn't get to " + a + ": " + why + ", and too much waits for that already."})
				continue
			}
			r.k.Waits = append(r.k.Waits, x)
			r.save()
			r.say(ctx, message{Thread: m.Thread, To: m.Message, Quiet: true, Text: "Kept for " + a + ": " + why + ". It gets this once it can be reached."})
			continue
		}
		r.pass(ctx, x, live[a])
	}
	r.busied = time.Time{}
	r.busy(ctx, nil)
}

const mostWaits = 100

const mostDid = 200

func didKey(x sent) string { return x.Message + " " + x.Agent }

func (r *room) did(x sent) {
	if k := didKey(x); !slices.Contains(r.k.Did, k) {
		r.k.Did = append(r.k.Did, k)
		r.k.Did = r.k.Did[max(0, len(r.k.Did)-mostDid):]
	}
}

// pass gives an agent what the user wrote.
func (r *room) pass(ctx context.Context, x sent, l registry.Live) {
	r.did(x)
	t, err := r.d.SendFromUser(x.Agent, x.Text)
	if err != nil {
		r.say(ctx, message{Thread: x.Thread, To: x.Message, Text: "That didn't get to " + x.Agent + ": " + safe(err.Error())})
		return
	}
	x.Task, x.Text = t.TaskID, ""
	r.k.Sent = append(r.k.Sent, x)
	r.save()
	_ = r.line.Got(ctx, x.Message)
	if l.State == state.Blocked {
		r.say(ctx, message{Thread: x.Thread, To: x.Message, Quiet: true, Text: x.Agent + " waits at a prompt. It gets this once that's answered."})
	}
}

// waits passes on what was kept for agents that can be reached again.
func (r *room) waits(ctx context.Context, live map[string]registry.Live) {
	for _, x := range slices.Clone(r.k.Waits) {
		if r.unheard(live, x.Agent) || r.away(live, x.Agent) != "" {
			continue
		}
		r.k.Waits = slices.DeleteFunc(r.k.Waits, func(y sent) bool { return x == y })
		r.did(x)
		r.save() // first: twice is worse than not at all, which is said
		t := r.chat().Talk
		if _, ok := live[x.Agent]; !ok || !t.Act || !t.Has(x.Agent) {
			r.say(ctx, message{Thread: x.Thread, To: x.Message, Text: "That didn't get to " + x.Agent + ": it can't be reached here any more."})
			continue
		}
		r.say(ctx, message{Thread: x.Thread, To: x.Message, Quiet: true, Text: x.Agent + " can be reached again, and has this now."})
		r.pass(ctx, x, live[x.Agent])
	}
}

// busy shows that the agents the user wrote to are at it, for the first
// minutes: what takes longer than that isn't waited for there. One that's idle
// (live says) isn't at it, once it had the time to begin.
func (r *room) busy(ctx context.Context, live map[string]registry.Live) {
	if time.Since(r.busied) < busyFor || time.Since(r.here) > 5*time.Minute {
		return
	}
	var in []string
	for _, x := range r.k.Sent {
		if live[x.Agent].State == state.Idle && time.Since(r.here) > 10*time.Second {
			continue
		}
		if r.k.Notes["agent:"+x.Agent] == nil && !slices.Contains(in, x.Thread) && len(in) < 3 {
			in = append(in, x.Thread)
		}
	}
	for _, th := range in {
		r.busied = time.Now()
		_ = r.line.Busy(ctx, th)
	}
}

// busyFor is how long the service shows it, and a little less.
const busyFor = 4500 * time.Millisecond

// meet pairs with who sent the code.
func (r *room) meet(ctx context.Context, m said) {
	c := r.chat()
	u := &connectors.TalkUser{ID: m.Who, Name: cut(safe(m.Name), 80), Bot: r.me.ID, Chat: m.Chat}
	r.pair(pairing{}) // it's for once
	if err := r.s.c.Set.PairTalk(c.ID, u); err != nil {
		r.s.c.Log.Warn("chats: can't keep who "+c.Name+" listens to", "error", err.Error())
		return
	}
	c.Talk.User = u
	r.set(c)
	r.mine()
	r.left, r.here = nil, time.Now()
	r.s.c.Log.Info("chats: "+c.Name+" listens to the account that opened its link", "connector", c.ID)
	r.say(ctx, message{Text: r.hello() + "\n\n" + r.help(ctx)})
	r.offers(ctx)
}

// reach are the agents the user can write to here, by name: not a subagent's
// further instances, nor a task's worker.
func (r *room) reach(live map[string]registry.Live) []string {
	t := r.chat().Talk
	var out []string
	for _, a := range slices.Sorted(maps.Keys(live)) {
		if t.Has(a) && !strings.Contains(a, "#") && live[a].StateReason != state.ReasonNotShared {
			out = append(out, a)
		}
	}
	return out
}

// unsaid: nothing says who a message is for.
const unsaid = "Who is that for?"

// whom says who a message is for, and what's left of it: those it names at its
// start, or the one it replies to, or whose topic it's in.
func (r *room) whom(ctx context.Context, m said, text string) (to []string, rest, problem string) {
	live, err := r.d.Live(ctx)
	if err != nil {
		return nil, "", "agentyard can't tell now: " + safe(err.Error())
	}
	all := r.reach(live)
	if len(all) == 0 {
		return nil, "", "You can reach no agent here: choose them in agentyard, Connectors, " + r.name() + "."
	}
	rest = text
	for strings.HasPrefix(rest, "@") {
		end := strings.IndexAny(rest, " \t\n")
		if end < 0 {
			end = len(rest)
		}
		word := strings.TrimRight(rest[1:end], ",:;.")
		i := slices.IndexFunc(all, func(a string) bool { return strings.EqualFold(a, word) })
		if i < 0 {
			if len(to) > 0 {
				break
			}
			return nil, "", "There's no agent " + cut(safe(word), 60) + " here. You can write to " + quoted(all) + "."
		}
		if !slices.Contains(to, all[i]) {
			to = append(to, all[i])
		}
		rest = strings.TrimSpace(rest[end:])
	}
	if len(to) > 0 {
		return to, rest, ""
	}
	a := r.of(m.To)
	if a == "" && m.Thread != "" {
		a = r.k.Own[m.Thread]
		for who, th := range r.k.Topics {
			if th == m.Thread {
				a = who
			}
		}
	}
	switch {
	case a != "" && slices.Contains(all, a):
		return []string{a}, rest, ""
	case a != "":
		return nil, "", a + " can't be reached here now. You can write to " + quoted(all) + "."
	case len(all) == 1:
		return all, rest, ""
	}
	return nil, rest, unsaid
}

// of is the agent a message was about.
func (r *room) of(id string) string {
	if id == "" {
		return ""
	}
	for _, x := range r.k.About {
		if x.Message == id {
			return x.Agent
		}
	}
	return ""
}

func (r *room) noteOf(id string) *note {
	if id == "" {
		return nil
	}
	for _, n := range r.k.Notes {
		if n.Message == id {
			return n
		}
	}
	return nil
}

var words = map[state.State]string{state.Stopped: "not running", state.Building: "starting", state.Starting: "starting", state.Idle: "idle", state.Waiting: "waiting", state.Working: "working", state.Blocked: "**needs you**", state.Error: "**failed**", state.Unknown: "unknown"}

func (r *room) status(ctx context.Context) string {
	live, err := r.d.Live(ctx)
	if err != nil {
		return "agentyard can't tell now: " + safe(err.Error())
	}
	all := r.reach(live)
	if len(all) == 0 {
		return "You can reach no agent here: choose them in agentyard, Connectors, " + r.name() + "."
	}
	var b strings.Builder
	for _, a := range all {
		l := live[a]
		w := cmp.Or(words[l.State], string(l.State))
		switch {
		case l.StateReason == state.ReasonLinkDown:
			w = r.away(live, a)
		case l.State == state.Waiting && l.Awaits > 0:
			w = "waits for its subagents"
		}
		if config.MainOf(a) != a {
			b.WriteString("    ")
		}
		b.WriteString(a + ": " + w + "\n")
	}
	if r.in != nil {
		b.WriteString("\n" + r.host + " answers here while " + cmp.Or(r.computer, "your computer") + " is away.")
	}
	if left := r.k.Mute.Sub(clock()); left > 0 {
		b.WriteString("\nNo notices for " + long(left) + ".")
	}
	return b.String()
}

func (r *room) screen(ctx context.Context, m said, name string) {
	if !r.chat().Talk.Screen {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: "Agents' screens aren't shown here: you turned that off in agentyard."})
		return
	}
	a, _, ok := r.one(ctx, m, name)
	if !ok {
		return
	}
	p, err := r.d.Prompt(ctx, a)
	if err != nil {
		r.say(ctx, message{Thread: m.Thread, To: m.Message, Text: safe(err.Error())})
		return
	}
	if id, err := r.say(ctx, message{Thread: m.Thread, Text: "**" + a + "**", Screen: cmp.Or(screenOf(p.Lines, r.me.Text), "(nothing)")}); err == nil {
		r.remember(id, a)
		r.save()
	}
}

// ---- buttons

func (r *room) press(ctx context.Context, m said) {
	done := func(text string) { _ = r.line.Pressed(ctx, m.Press, text) }
	n, c := r.noteOf(m.Message), r.chat()
	if x, ok := r.k.Asks[m.Message]; ok && c.Talk.Act && x.by(c.Talk.Has) {
		r.chose(ctx, m, x)
		return
	}
	r.mu.Lock()
	alone := r.lease.alone
	r.mu.Unlock()
	switch {
	case n == nil && alone:
		done(c.Talk.Standby + " may have asked that, and it isn't connected now. Try again in a while.")
		return
	case n == nil:
		r.toast(done, "That's over.")
		_ = r.line.Edit(ctx, m.Message, message{Text: "That's over."})
		return
	case !c.Talk.Act:
		done("You turned that off in agentyard.")
		return
	case n.Task == "" && !c.Talk.Has(n.Agent):
		done(n.Agent + " can't be reached here any more.")
		return
	}
	live, err := r.d.Live(ctx)
	if why := r.away(live, n.Agent); err == nil && (why != "" || n.Task != "" && !r.knows(n.Task)) {
		done("Not now: " + cmp.Or(why, "its machine isn't connected") + ".")
		return
	}
	if key, ok := strings.CutPrefix(m.Text, "key:"); ok {
		a := wire.PromptAnswer{Key: key}
		if len(key) == 1 {
			a = wire.PromptAnswer{Text: key}
		}
		done("")
		r.answer(ctx, m, n, a)
		return
	}
	word, what := "", ""
	switch m.Text {
	case "look":
		done("")
		r.again(ctx, n, "")
		return
	case "yes":
		what, word = "approve", "Approved."
	case "no":
		what, word = "deny", "Denied."
	case "now":
		what, word = "accept", "Handed over."
	case "later":
		what, word = "defer", "It gets it once it's free."
	default:
		done("")
		return
	}
	if err := r.d.Decide(ctx, n.Task, what); err != nil {
		done(safe(err.Error()))
		return
	}
	for host, far := range r.afar { // it was asked for a moment ago
		r.afar[host] = slices.DeleteFunc(far, func(t wire.Task) bool { return t.TaskID == n.Task })
	}
	r.s.c.Log.Info("chats: the user says "+m.Text+" to "+n.Task+" in "+c.Name, "connector", c.ID, "task", n.Task)
	r.toast(done, word)
	r.over(ctx, "task:"+n.Task, word)
}

// answer types the user's answer to a prompt, and shows what came of it.
func (r *room) answer(ctx context.Context, m said, n *note, a wire.PromptAnswer) {
	a.Agent, a.Shown = n.Agent, n.Shown
	err := r.d.AnswerPrompt(ctx, a)
	r.s.c.Log.Info("chats: the user answers the prompt of "+n.Agent+" in "+r.name(), "agent", n.Agent, "ok", err == nil)
	if err != nil {
		text := safe(err.Error())
		if strings.Contains(text, broker.ErrPromptMoved.Error()) { // also from another machine
			text = "Its screen changed before you answered, so nothing was typed. This is how it is now."
		}
		r.again(ctx, n, text)
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(min(1200*time.Millisecond, r.s.c.Every)):
	}
	extra := ""
	if a.Text != "" && len(a.Text) > 1 {
		extra = "Your text is typed in. Press Enter if it looks right."
	}
	r.again(ctx, n, extra)
}

// again shows a prompt as it is now, in the message it had.
func (r *room) again(ctx context.Context, n *note, extra string) {
	live, err := r.d.Live(ctx)
	if err == nil && live[n.Agent].State != state.Blocked {
		r.over(ctx, "agent:"+n.Agent, n.Agent+" goes on.")
		return
	}
	m, shown := r.prompt(ctx, n.Agent, live[n.Agent])
	if extra != "" {
		m.Text += "\n" + extra
	}
	n.Shown = shown
	if err := r.line.Edit(ctx, n.Message, m); err != nil {
		r.s.c.Log.Warn("chats: can't change a message", "error", err.Error())
	}
	r.save()
}

// over ends a note: its buttons go.
func (r *room) over(ctx context.Context, key, word string) {
	n := r.k.Notes[key]
	if n == nil {
		return
	}
	text := word
	if n.Task != "" {
		text = strings.TrimSpace(n.Text + "\n\n**" + word + "**")
	}
	if err := r.line.Edit(ctx, n.Message, message{Text: text}); err != nil && ctx.Err() == nil {
		r.s.c.Log.Warn("chats: can't change a message", "error", err.Error())
	}
	delete(r.k.Notes, key)
	r.ended(key)
	r.save()
}

// ended notes what this one settled in the place of another.
func (r *room) ended(key string) {
	if r.in != nil {
		r.k.Over = append(r.k.Over, key)
	}
}

// ---- what the user is told

func (r *room) to() string {
	if u := r.chat().Talk.User; u != nil {
		return cmp.Or(u.Chat, u.ID)
	}
	return ""
}

// say sends a message. In a topic that's gone, it's sent outside of one.
func (r *room) say(ctx context.Context, m message) (string, error) {
	if r.to() == "" {
		return "", errLeft
	}
	if r.left != nil {
		return "", r.left
	}
	id, err := r.line.Send(ctx, m)
	if errors.Is(err, errNoThread) && m.Thread != "" {
		maps.DeleteFunc(r.k.Topics, func(_, th string) bool { return th == m.Thread })
		r.save()
		m.Thread, m.To = "", ""
		id, err = r.line.Send(ctx, m)
	}
	if errors.Is(err, errLeft) {
		r.left = err
		r.is(true, err.Error())
	} else if err != nil && ctx.Err() == nil {
		r.s.c.Log.Warn("chats: "+r.name()+": a message wasn't sent", "error", err.Error())
	}
	return id, err
}

// tried says whether a message that wasn't sent is to be let go: the service
// won't have it, so trying again is no use.
func tried(err error) bool {
	return err == nil || isKind(err, unfit) || errors.Is(err, errNoThread)
}

// long is say for a text that may take several. The buttons are at the last,
// whose ID it gives with its text.
func (r *room) long(ctx context.Context, m message, most int) (id, last string, err error) {
	all := parts(m.Text, r.me.Text)
	if len(all) > most {
		all = append(all[:most-1], cut(all[most-1], r.me.Text-100)+"\n\nThe rest is in agentyard, Messages.")
	}
	for i, p := range all {
		x := message{Thread: m.Thread, Calls: m.Calls && i == 0, Text: p, Quiet: m.Quiet || i > 0}
		if i == 0 {
			x.To = m.To
		}
		if i == len(all)-1 {
			x.Buttons, x.Screen = m.Buttons, m.Screen
		}
		if id, err = r.say(ctx, x); err != nil {
			return "", "", err
		}
		last = p
	}
	return id, last, nil
}

func (r *room) remember(id, agent string) {
	r.k.About = append(r.k.About, about{id, agent})
	r.k.About = r.k.About[max(0, len(r.k.About)-mostAbout):]
}

// look tells what's new.
func (r *room) look(ctx context.Context) {
	if r.left != nil {
		return
	}
	live, err := r.d.Live(ctx)
	if err != nil {
		return
	}
	tasks := r.d.Tasks()
	r.waits(ctx, live)
	r.replies(ctx, tasks)
	r.agents(ctx, live)
	r.held(ctx, tasks)
	r.between(ctx, tasks)
	r.topics(ctx, live)
	r.offer(ctx, live)
	r.attend(ctx)
	r.busy(ctx, live)
	for k := range r.first {
		if time.Since(r.first[k]) > 24*time.Hour {
			delete(r.first, k)
		}
	}
}

// waited says that what's told under key has gone on for long enough. A user
// who's in the chat just now is told at once, or who asks what waits.
func (r *room) waited(key string) bool {
	if r.now || time.Since(r.here) < 6*r.s.c.Wait {
		return true
	}
	if r.first[key].IsZero() {
		r.first[key] = time.Now()
	}
	return time.Since(r.first[key]) >= r.s.c.Wait
}

func (r *room) replies(ctx context.Context, tasks []wire.Task) {
	far := time.Since(r.far) > 4*r.s.c.Every
	if far {
		r.far = time.Now()
		var hosts []string
		for _, a := range r.chat().Talk.Agents {
			if _, host, ok := strings.Cut(a, "@"); ok && !slices.Contains(hosts, host) {
				hosts = append(hosts, host)
			}
		}
		if r.afar = nil; len(hosts) > 0 {
			r.afar = r.d.Held(ctx, hosts)
		}
	}
	for _, x := range slices.Clone(r.k.Sent) {
		if r.in != nil && !r.knows(x.Task) {
			continue
		}
		i := slices.IndexFunc(tasks, func(t wire.Task) bool { return t.TaskID == x.Task })
		if i < 0 && (!strings.Contains(x.Task, "@") || !far) {
			if !strings.Contains(x.Task, "@") {
				r.forget(x) // the user cleared it
			}
			continue
		}
		if i >= 0 && !closed(tasks[i].Status) {
			if tasks[i].Held == "accept" { // it's the user who asks, from here
				_ = r.d.Decide(ctx, x.Task, "accept")
			}
			continue
		}
		t, err := r.d.TaskDetail(x.Task)
		if err != nil {
			if strings.Contains(err.Error(), "no task ") {
				r.forget(x)
			}
			continue
		}
		if !closed(t.Status) {
			continue
		}
		if !r.chat().Talk.Has(x.Agent) {
			r.forget(x)
			continue
		}
		text := safe(t.Summary)
		switch {
		case t.Status == wire.TaskFailed && t.Error == broker.InterruptedByUser:
			text = "That was stopped."
		case t.Status == wire.TaskFailed:
			text = "That didn't work: " + cmp.Or(safe(t.Error), text, "no reason given")
		case t.Status == wire.TaskCanceled:
			text = "That was stopped. " + safe(t.Error)
		}
		if a := t.Artifacts; a != nil && a.Commit != "" {
			text += "\n\nCommit `" + safe(a.Commit) + "`"
		}
		if x.Thread == "" || r.k.Topics[x.Agent] != x.Thread {
			text = "**" + x.Agent + ":** " + text
		}
		id, _, err := r.long(ctx, message{Thread: x.Thread, To: x.Message, Text: cmp.Or(strings.TrimSpace(text), "Done.")}, 6)
		if err == nil {
			r.remember(id, x.Agent)
		}
		if tried(err) {
			r.forget(x)
		}
	}
}

func closed(status string) bool {
	return status == wire.TaskCompleted || status == wire.TaskFailed || status == wire.TaskCanceled
}

func (r *room) forget(x sent) {
	r.k.Sent = slices.DeleteFunc(r.k.Sent, func(y sent) bool { return x == y })
	r.ended(x.Task)
	r.save()
}

// prompt is the message about an agent that needs the user or failed, and
// what an answer to it names.
func (r *room) prompt(ctx context.Context, agent string, l registry.Live) (message, string) {
	t := r.chat().Talk
	if l.State == state.Error {
		return message{Text: "**" + agent + " failed.** " + cut(safe(cmp.Or(l.StartError, "Its page in agentyard says why.")), 1500)}, ""
	}
	m := message{Text: "**" + agent + " needs you.**"}
	if l.StateReason == state.ReasonSignIn || l.StateReason == state.ReasonLoginRefused {
		m.Text += " It waits for you to sign in: do that in agentyard."
		return m, ""
	}
	if !t.Screen {
		m.Text += " It waits at a prompt: see it in agentyard."
		return m, ""
	}
	p, err := r.d.Prompt(ctx, agent)
	if err != nil {
		m.Text += " It waits at a prompt. Its screen can't be shown: " + cut(safe(err.Error()), 300)
		return m, ""
	}
	m.Screen = screenOf(p.Lines, r.me.Text)
	if !t.Act || p.Shown == "" {
		return m, ""
	}
	for _, c := range choices(p.Lines) {
		m.Buttons = append(m.Buttons, []button{c})
	}
	m.Buttons = append(m.Buttons, []button{{"←", "key:left"}, {"↑", "key:up"}, {"↓", "key:down"}, {"→", "key:right"}}, []button{{"Enter", "key:enter"}, {"Esc", "key:esc"}, {"Look again", "look"}})
	return m, p.Shown
}

func (r *room) agents(ctx context.Context, live map[string]registry.Live) {
	t := r.chat().Talk
	for key, n := range maps.Clone(r.k.Notes) {
		if n.Task != "" {
			continue
		}
		l := live[n.Agent]
		if r.away(live, n.Agent) != "" && t.Has(n.Agent) {
			continue
		}
		if (string(l.State) == n.State || l.State == state.Unknown) && t.Has(n.Agent) {
			continue
		}
		word := n.Agent + " goes on."
		if l.State == state.Stopped || l.State == "" {
			word = n.Agent + " was stopped."
		}
		r.over(ctx, key, word)
		delete(r.first, key)
	}
	for _, a := range slices.Sorted(maps.Keys(live)) {
		l, key := live[a], "agent:"+a
		if !t.Tell || !t.Has(a) || l.State != state.Blocked && l.State != state.Error || l.StateReason == state.ReasonLinkDown {
			if r.k.Notes[key] == nil {
				delete(r.first, key)
			}
			continue
		}
		if r.k.Notes[key] != nil || r.muted() || !r.waited(key) {
			continue
		}
		m, shown := r.prompt(ctx, a, l)
		m.Thread = r.k.Topics[a]
		id, err := r.say(ctx, m)
		if !tried(err) {
			return
		}
		r.k.Notes[key] = &note{Agent: a, Message: id, Shown: shown, State: string(l.State)}
		if id != "" {
			r.remember(id, a)
		}
		r.save()
	}
}

// mostAsked is how many messages a request may take: it's all shown, or it
// can't be approved there.
const mostAsked = 4

func (r *room) held(ctx context.Context, tasks []wire.Task) {
	t := r.chat().Talk
	open := map[string]bool{}
	for _, far := range r.afar {
		tasks = append(tasks, far...)
	}
	for _, x := range tasks {
		// What an agent asks agentyard for is that agent's; else it's about
		// what comes to the one it's for.
		mine := t.Has(x.To) || t.Has(x.From)
		if x.Held != "approval" && x.Held != "accept" || !mine || !t.Tell {
			continue
		}
		if slices.ContainsFunc(r.k.Sent, func(s sent) bool { return s.Task == x.TaskID }) {
			continue
		}
		key := "task:" + x.TaskID
		open[key] = true
		if r.k.Notes[key] != nil || r.muted() || !r.waited(key) {
			continue
		}
		full, err := r.d.TaskDetail(x.TaskID)
		if err != nil {
			continue
		}
		m := message{Calls: true, Thread: cmp.Or(r.k.Topics[x.From], r.k.Topics[x.To]), Text: "**" + safe(x.From) + " → " + safe(x.To) + ": approve this?**\n\n", Buttons: [][]button{{{"Approve", "yes"}, {"Deny", "no"}}}}
		if x.Held == "accept" {
			m.Text = "**" + safe(x.From) + " → " + safe(x.To) + ":** somebody is at " + safe(x.To) + "'s window. Hand it this now?\n\n"
			m.Buttons = [][]button{{{"Hand it over", "now"}, {"Later", "later"}}}
		}
		m.Text += safe(full.Message)
		if !t.Act {
			m.Buttons = nil
		}
		if len(parts(m.Text, r.me.Text)) > mostAsked {
			m.Text = cut(m.Text, 1200) + "\n\nIt's too long to show here, so look at it in agentyard, Messages, to decide."
			m.Buttons = nil
		}
		id, last, err := r.long(ctx, m, mostAsked)
		if !tried(err) {
			return
		}
		r.k.Notes[key] = &note{Agent: x.To, Task: x.TaskID, Message: id, Text: last}
		r.save()
	}
	for key, n := range maps.Clone(r.k.Notes) {
		if n.Task != "" && !open[key] && r.knows(n.Task) {
			word := "That was settled in agentyard."
			if slices.ContainsFunc(tasks, func(x wire.Task) bool { return x.TaskID == n.Task && x.Held != "" }) { // this bot isn't to tell of it any more
				word = "Decide this in agentyard."
			}
			r.over(ctx, key, word)
			delete(r.first, key)
		}
	}
}

// between shows what agents send each other, from when that was turned on.
func (r *room) between(ctx context.Context, tasks []wire.Task) {
	t := r.chat().Talk
	if r.in != nil {
		return // the computer itself knows what it told
	}
	if !t.Between {
		if r.k.Heard != nil {
			r.k.Heard = nil
			r.save()
		}
		return
	}
	isNew := r.k.Heard == nil
	now, changed := map[string]string{}, isNew
	for _, x := range tasks {
		if x.From == broker.UserSender || x.From == broker.CheckSender || x.From == x.To || !t.Has(x.To) && !t.Has(x.From) || x.Held == "approval" {
			continue
		}
		stage := "sent"
		if closed(x.Status) {
			stage = "done"
		}
		was := r.k.Heard[x.TaskID]
		now[x.TaskID] = stage
		if was == stage || isNew {
			continue
		}
		full, err := r.d.TaskDetail(x.TaskID)
		if err != nil {
			now[x.TaskID] = was
			continue
		}
		from, to, text := x.From, x.To, full.Message
		if stage == "done" {
			from, to, text = x.To, x.From, cmp.Or(full.Summary, full.Error, full.Status)
		}
		about := x.To
		if !t.Has(about) {
			about = x.From
		}
		id, _, err := r.long(ctx, message{Thread: r.k.Topics[about], Quiet: true, Text: "**" + safe(from) + " → " + safe(to) + "**\n" + cut(safe(text), 3000)}, 1)
		if !tried(err) {
			now[x.TaskID] = was
			break
		}
		if id != "" {
			r.remember(id, about)
		}
		changed = true
	}
	for id, was := range r.k.Heard { // one not got to this time keeps its place
		if _, ok := now[id]; !ok && slices.ContainsFunc(tasks, func(t wire.Task) bool { return t.TaskID == id }) {
			now[id] = was
		}
	}
	if changed || len(now) != len(r.k.Heard) {
		r.k.Heard = now
		r.save()
	}
}

// topics makes one thread at a time: the service takes few at once.
func (r *room) topics(ctx context.Context, live map[string]registry.Live) {
	if !r.chat().Talk.Topics {
		return
	}
	if r.me.Note != "" {
		if time.Since(r.asked) > time.Minute {
			r.asked = time.Now()
			if who, err := r.line.Open(ctx); err == nil {
				r.mu.Lock()
				r.me = who
				r.mu.Unlock()
			}
		}
	}
	r.noting(r.me.Note)
	if !r.me.Topics {
		return
	}
	for _, a := range r.reach(live) {
		if r.k.Topics[a] != "" {
			continue
		}
		if !r.waitedFor("topic:"+a, 0) {
			continue
		}
		th, err := r.line.Topic(ctx, a)
		if err != nil {
			r.first["topic:"+a] = time.Now().Add(5 * time.Minute) // not again at once
			if ctx.Err() == nil {
				r.noting("There's no topic for " + a + " yet: " + err.Error())
				r.s.c.Log.Warn("chats: no topic for "+a, "error", err.Error())
			}
			return
		}
		r.k.Topics[a] = th
		r.save()
		if id, err := r.say(ctx, message{Thread: th, Quiet: true, Text: "What you write here goes to " + a + "."}); err == nil {
			r.remember(id, a)
			r.save()
		}
		return
	}
}

// waitedFor says whether the time kept under key is past.
func (r *room) waitedFor(key string, d time.Duration) bool {
	at, ok := r.first[key]
	return !ok || time.Since(at) >= d
}

func (r *room) noting(text string) {
	r.mu.Lock()
	r.note = text
	r.mu.Unlock()
}
