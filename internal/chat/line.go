package chat

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/guptap504/agentyard/internal/connectors"
)

// line is a bot at a chat service, in the place where it's with the user: a
// private chat, or channels of theirs. The plugin says how each is done there
// (connectors.Bot), and in me, what differs; room does the rest the same for
// all services. Places, threads and messages are known by what the service
// calls them.
type line struct {
	bot  *connectors.Bot
	err  error // why there's none
	me   me
	feed *feed // of a service that sends by itself
}

type me struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Link is where the user opens the chat, or brings the bot in. With {code}
	// in it, opening it pairs them. Otherwise they write the code, and How
	// says where.
	Link   string `json:"link"`
	How    string `json:"how"`
	Topics bool   `json:"topics"` // it can make threads
	Note   string `json:"note"`   // what the user could change there, for threads
	Toasts bool   `json:"toasts"` // pressed's words pass by. Otherwise they stay.
	Shared bool   `json:"shared"` // others write there too, so what's in no thread of the bot's isn't for it
	Slash  string `json:"slash"`  // what a command begins with: the service may keep / to itself
	Text   int    `json:"text"`   // how long a message may be, with room for what goes around it
	Rows   int    `json:"rows"`   // of buttons, and how many in one
	Wide   int    `json:"wide"`
	Looks  bool   `json:"looks"` // what it sends may get lost, so past is asked now and then too
	Style  struct {
		HTML bool      `json:"html"` // &, < and > are written &amp;, &lt; and &gt;
		Bold [2]string `json:"bold"`
		Code [2]string `json:"code"`
		Pre  [2]string `json:"pre"`
	} `json:"style"`
}

func (m me) typed() bool { return !strings.Contains(m.Link, codeMark) }

const codeMark = "{code}"

// word is an ID: a script may have it as a number.
type word string

func (w *word) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(w))
	}
	if string(b) == "null" {
		return nil
	}
	var n json.Number
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	*w = word(n)
	return nil
}

// said is a message from somebody, or with Press, a button of Message.
type said struct {
	Who, Name string
	Chat      string // "" if the bot isn't to listen there
	Thread    string
	Message   string
	To        string // the message it replies to
	Text      string
	Other     bool // it has something besides text
	Press     string
}

// given is said, as a script gives it. At is where it is in what the service
// sent; "" of what's no message.
type given struct {
	Who     word   `json:"who"`
	Name    string `json:"name"`
	Chat    word   `json:"chat"`
	Thread  word   `json:"thread"`
	Message word   `json:"message"`
	To      word   `json:"to"`
	Text    string `json:"text"`
	Other   bool   `json:"other"`
	Press   word   `json:"press"`
	At      word   `json:"at"`
}

func (g given) item() item {
	return item{said{string(g.Who), g.Name, string(g.Chat), string(g.Thread), string(g.Message), string(g.To), g.Text, g.Other, string(g.Press)}, string(g.At)}
}

// message is one to send: Text with Markdown's **, ` and ```, then Screen as
// it is.
type message struct {
	Thread, To string
	Text       string
	Screen     string
	Buttons    [][]button
	Quiet      bool   // the phone makes no sound
	Calls      bool   // the user is called by name, where a message alone tells them nothing
	Answer     string // the user is to answer it: whom that's for
}

type button struct{ Text, Do string }

// offer is what the user can say there.
type offer struct {
	Commands []command
	Agents   []called
	Gone     []string // agents that were offered, and aren't any more
}

// called is an agent, and the command that's its name.
type called struct{ Agent, Command string }

// kind is what's the matter when a service says no.
type kind string

const (
	badKey kind = "key"   // it doesn't know the key
	taken  kind = "taken" // another one listens
	unfit  kind = "unfit" // it won't have that message, so trying again is no use
	later  kind = "later"
)

// refused is an answer that isn't a yes.
type refused struct {
	Kind kind
	Text string // for the user
	wait time.Duration
}

func (r *refused) Error() string { return r.Text }

func isKind(err error, k kind) bool {
	r, ok := errors.AsType[*refused](err)
	return ok && r.Kind == k
}

var (
	errNoThread = errors.New("the topic is gone")
	errLeft     = errors.New("the bot can't write to you any more") // what the service gives says how to change that
)

// why is a script's error as the room knows it.
func why(err error) error {
	e, ok := errors.AsType[*connectors.ChatError](err)
	switch {
	case !ok:
		return err
	case e.Kind == "thread":
		return errNoThread
	case e.Kind == "left":
		return fmt.Errorf("%w: %s", errLeft, e.Text)
	}
	return &refused{Kind: kind(e.Kind), Text: e.Text, wait: e.Wait}
}

// again does it up to three times more while the service says "later".
func again(ctx context.Context, do func() error) error {
	for try := 0; ; try++ {
		err := do()
		r, ok := errors.AsType[*refused](err)
		if !ok || r.Kind != later || try == 3 || r.wait > time.Minute {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(max(r.wait, time.Second)):
		}
	}
}

func newLine(ctx context.Context, c connectors.Chat, via http.RoundTripper) *line {
	l := &line{}
	if c.Source == "" {
		l.err = errors.New("this connector is too old to have a chat. Update it, in agentyard under Connectors")
		return l
	}
	if l.bot, l.err = connectors.NewBot(ctx, c.Source, c.Key, c.Second, via); l.err == nil && l.bot.Has("connect") {
		l.feed = newFeed(l)
	}
	return l
}

func (l *line) can(what string) bool { return l.err == nil && l.bot.Has(what) }

// call runs one of the plugin's functions, and reads what it gives into out.
func (l *line) call(ctx context.Context, out any, fn string, in ...any) error {
	if l.err != nil {
		return l.err
	}
	return again(ctx, func() error {
		got, err := l.bot.Call(ctx, fn, in...)
		if err != nil {
			return why(err)
		}
		return l.read(got, out, fn)
	})
}

func (l *line) read(got, out any, fn string) error {
	if out == nil {
		return nil
	}
	b, err := json.Marshal(got)
	if err == nil {
		if fn != "open" && string(b) == "{}" { // what an empty list is in Lua
			b = []byte("null")
		}
		err = json.Unmarshal(b, out)
	}
	if err != nil {
		return fmt.Errorf("the plugin's %s gives something else than it should: %v", fn, err)
	}
	return nil
}

// Open signs in, and says who the bot is.
func (l *line) Open(ctx context.Context) (me, error) {
	var m struct {
		me
		ID word `json:"id"`
	}
	if err := l.call(ctx, &m, "open"); err != nil {
		return me{}, err
	}
	m.me.ID = string(m.ID)
	if m.me.ID == "" {
		return me{}, errors.New("the plugin's open gives no id of the bot")
	}
	if m.Text < 500 || m.Text > 100_000 {
		m.Text = 1800
	}
	if m.Slash != "!" {
		m.Slash = "/"
	}
	m.Link, m.How, m.Note = cut(m.Link, 2000), cut(safe(m.How), 600), cut(safe(m.Note), 600)
	if m.Link != "" && !strings.HasPrefix(m.Link, "https://") {
		m.Link = ""
	}
	if l.me = m.me; l.feed != nil {
		l.feed.looksToo(m.Looks)
	}
	return l.me, nil
}

// Next waits for what came after from, for about as long as wait, and says
// where to go on. What it gave comes again if from isn't where it said. "":
// from now on.
func (l *line) Next(ctx context.Context, from string, wait time.Duration) ([]said, string, error) {
	if l.err != nil {
		return nil, from, l.err
	}
	if l.feed != nil {
		return l.feed.next(ctx, from, wait)
	}
	got, err := l.bot.Call(ctx, "poll", from, int64(max(1, wait/time.Second)))
	if err != nil {
		return nil, from, why(err)
	}
	var all struct {
		Messages json.RawMessage `json:"messages"`
		Next     word            `json:"next"`
	}
	if err := l.read(got, &all, "poll"); err != nil {
		return nil, from, err
	}
	var list []given
	if len(all.Messages) > 0 && all.Messages[0] == '[' {
		if err := json.Unmarshal(all.Messages, &list); err != nil {
			return nil, from, fmt.Errorf("the plugin's poll gives something else than it should: %v", err)
		}
	}
	out := make([]said, len(list))
	for i, g := range list {
		out[i] = g.item().said
	}
	return out, cmp.Or(string(all.Next), from), nil
}

// Rest lets go of the service until the next Next: another one listens.
func (l *line) Rest() {
	if l.feed != nil {
		l.feed.rest()
	}
}

// pollFor is how long one look waits.
const pollFor = 30 * time.Second

func (l *line) lua(m message) map[string]any {
	text, plain := l.style().of(m.Text), m.Text
	if m.Screen != "" {
		y := l.style()
		screen := m.Screen
		if y.pre[0] == "```\n" { // what would end the code early is changed
			screen = strings.ReplaceAll(screen, "```", "ˋˋˋ")
		}
		text += "\n" + y.pre[0] + y.escape(screen) + y.pre[1]
		plain = strings.TrimSpace(plain + "\n\n" + m.Screen)
	}
	rows := []any{}
	for _, r := range fewer(m.Buttons, l.me.Rows, l.me.Wide) {
		row := []any{}
		for _, b := range r {
			row = append(row, map[string]any{"text": b.Text, "press": b.Do})
		}
		rows = append(rows, row)
	}
	out := map[string]any{"text": text, "plain": plain, "buttons": rows, "quiet": m.Quiet, "calls": m.Calls}
	for k, v := range map[string]string{"thread": m.Thread, "to": m.To, "answer": m.Answer} {
		if v != "" {
			out[k] = v
		}
	}
	return out
}

func (l *line) style() style {
	y, s := style{escape: func(s string) string { return s }, bold: [2]string{"**", "**"}, code: [2]string{"`", "`"}, pre: [2]string{"```\n", "\n```"}}, l.me.Style
	if s.HTML {
		y.escape = escape
	}
	for _, x := range []struct{ to, from *[2]string }{{&y.bold, &s.Bold}, {&y.code, &s.Code}, {&y.pre, &s.Pre}} {
		if x.from[0] != "" {
			*x.to = *x.from
		}
	}
	return y
}

// fewer puts buttons in at most rows rows, of at most wide each. 0: as many as
// there are.
func fewer(all [][]button, rows, wide int) [][]button {
	wide = cmp.Or(wide, 1000)
	if (rows == 0 || len(all) <= rows) && !slices.ContainsFunc(all, func(r []button) bool { return len(r) > wide }) {
		return all
	}
	out := slices.Collect(slices.Chunk(slices.Concat(all...), wide))
	return out[:min(cmp.Or(rows, len(out)), len(out))]
}

// Send gives the message's ID.
func (l *line) Send(ctx context.Context, m message) (string, error) {
	var id word
	if err := l.call(ctx, &id, "send", l.lua(m)); err != nil {
		return "", err
	}
	if id == "" {
		return "", errors.New("the plugin's send gives no id of the message")
	}
	return string(id), nil
}

// Edit changes one: its text, and its buttons to those given.
func (l *line) Edit(ctx context.Context, id string, m message) error {
	return l.call(ctx, nil, "edit", id, l.lua(m))
}

// Topic makes a thread.
func (l *line) Topic(ctx context.Context, name string) (string, error) {
	var id word
	err := l.call(ctx, &id, "topic", name)
	if err == nil && id == "" {
		err = errors.New("the service made none")
	}
	return string(id), err
}

// Busy shows the user for some seconds that an answer is on its way, Got that
// a message of theirs arrived, and Pressed that their button did, with a few
// words or none.
func (l *line) Busy(ctx context.Context, thread string) error {
	return l.may(ctx, "busy", thread)
}

func (l *line) Got(ctx context.Context, id string) error { return l.may(ctx, "got", id) }

func (l *line) Pressed(ctx context.Context, press, text string) error {
	return l.may(ctx, "pressed", press, text)
}

func (l *line) may(ctx context.Context, fn string, in ...any) error {
	if !l.can(fn) {
		return nil
	}
	return l.call(ctx, nil, fn, in...)
}

// Offer has the service suggest these to the user as they type.
func (l *line) Offer(ctx context.Context, o offer) error {
	commands, agents, gone := []any{}, []any{}, []any{}
	for _, c := range o.Commands {
		commands = append(commands, map[string]any{"name": c.name, "about": c.about, "takes": c.takes})
	}
	for _, a := range o.Agents {
		agents = append(agents, map[string]any{"name": a.Agent, "command": a.Command})
	}
	for _, a := range o.Gone {
		gone = append(gone, a)
	}
	return l.may(ctx, "offer", map[string]any{"commands": commands, "agents": agents, "gone": gone})
}

// Marked says how long ago a message was last changed.
func (l *line) Marked(ctx context.Context, id string) (time.Duration, error) {
	var age float64
	err := l.call(ctx, &age, "marked", id)
	return time.Duration(age * float64(time.Second)), err
}

// spot is where a line is in what it was sent. Services count up, so a longer
// one, or a later one of the same length, is further.
type spot string

func (s *spot) UnmarshalJSON(b []byte) error {
	var n int64
	if json.Unmarshal(b, &n) == nil { // as v0.12.7 wrote it
		if *s = ""; n > 0 {
			*s = spot(fmt.Sprint(n))
		}
		return nil
	}
	return json.Unmarshal(b, (*string)(s))
}

func further(a, b spot) spot {
	if c := cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b)); c > 0 {
		return a
	}
	return b
}

func units(s string) int { return len(utf16.Encode([]rune(s))) }
