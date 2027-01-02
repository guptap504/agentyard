package connectors

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	rt "github.com/arnodel/golua/runtime"
	"github.com/coder/websocket"

	"github.com/guptap504/agentyard/internal/crash"
)

// A plugin brings a chat service with chat { … }: functions that say how the
// bot signs in, listens, and writes there. What's said, to whom, and who may
// is agentyard's (internal/chat).
//
// Each call is a run of its own, as a tool's is. What a script wants to know
// at the next one it gives to keep.set.

// ChatSecond is a key that a chat needs besides the sign-in's.
type ChatSecond struct {
	Title string `json:"title"`
	About string `json:"about,omitempty"`
}

// chatFns are the functions of chat { … }, and whether it has to have them. Of
// poll and connect it has one.
var chatFns = map[string]bool{
	"open": true, "send": true, "edit": true,
	"poll":    false,                                                                 // Next by asking
	"connect": false, "receive": false, "beat": false, "start": false, "past": false, // or by a connection
	"topic": false, "busy": false, "pressed": false, "offer": false, "got": false, "marked": false,
}

func (x *run) addChat(args []rt.Value) ([]rt.Value, error) {
	c := x.declared
	switch {
	case c == nil:
		return nil, errors.New("connector { … } comes before chat { … }")
	case c.API < 5:
		return nil, errors.New("chat { … } needs api = 5")
	case c.Chat != "":
		return nil, errors.New("a connector has one chat")
	case c.Sign.Kind != SignKey:
		return nil, errors.New("chat: a bot signs in with key { … }")
	case len(args) == 0:
		return nil, errors.New("chat { … } takes a table")
	}
	tb, ok := args[0].TryTable()
	if !ok {
		return nil, errors.New("chat { … } takes a table")
	}
	for _, n := range sortedKeys(chatFns) {
		f := tb.Get(rt.StringValue(n))
		if f.IsNil() {
			if chatFns[n] {
				return nil, fmt.Errorf("chat has %s = function(at) … end", n)
			}
			continue
		}
		if _, ok := f.TryCallable(); !ok {
			return nil, fmt.Errorf("chat: %s is a function", n)
		}
		x.chat[n] = f
		c.chatHas = append(c.chatHas, n)
		x.r.SetTable(tb, rt.StringValue(n), rt.NilValue)
	}
	has := func(n string) bool { return slices.Contains(c.chatHas, n) }
	switch {
	case has("poll") == has("connect"):
		return nil, errors.New("chat has either poll or connect")
	case has("connect") && (!has("receive") || !has("start") || !has("past")):
		return nil, errors.New("chat: with connect it has receive, start and past")
	}
	f, err := fields("chat", args, "second")
	if err != nil {
		return nil, err
	}
	if f["second"] != nil {
		m, ok := f["second"].(map[string]any)
		if !ok || str(m["title"]) == "" {
			return nil, errors.New(`chat: second is { title = "…", about = "…" }`)
		}
		c.Second = &ChatSecond{Title: oneLine(str(m["title"])), About: oneLine(str(m["about"]))}
	}
	c.Chat = ChatOwn
	return nil, nil
}

// ChatAt is where a bot's chat is, for its functions.
type ChatAt struct {
	Chat    string   // "" until the user paired
	User    string   // the account it listens to
	Threads []string // that it has to do with
}

func (a ChatAt) lua() map[string]any {
	list := func(l []string) []any {
		out := make([]any, len(l))
		for i := range l {
			out[i] = l[i]
		}
		return out
	}
	return map[string]any{"chat": a.Chat, "user": a.User, "threads": list(a.Threads)}
}

// ChatError is what a script says is the matter, with fail { … }.
type ChatError struct {
	Kind string // one of chatKinds, or ""
	Text string
	Wait time.Duration
}

func (e *ChatError) Error() string { return e.Text }

// key: the service doesn't know it. left: the bot can't write to the user any
// more. thread: that thread is gone. unfit: the service won't have that
// message. later: after wait. taken: another program listens.
var chatKinds = []string{"key", "left", "thread", "unfit", "later", "taken"}

// maxKept is what a chat may keep between its calls.
const maxKept = 1 << 20

// Bot runs the chat of a plugin, with the keys of one connector.
type Bot struct {
	c           *Connector
	key, second string
	client      *http.Client

	mu   sync.Mutex
	at   ChatAt
	kept map[string]json.RawMessage
	size int
}

// NewBot is the chat of a script. via carries what it says to the service, nil
// for the network (a test has one of its own).
func NewBot(ctx context.Context, source, key, second string, via http.RoundTripper) (*Bot, error) {
	c, err := Load(ctx, source)
	if err != nil {
		return nil, err
	}
	if c.Chat != ChatOwn {
		return nil, fmt.Errorf("%s has no chat", c.Title)
	}
	return &Bot{c: c, key: key, second: second, client: &http.Client{Transport: via}, kept: map[string]json.RawMessage{}}, nil
}

// Title is the service's name.
func (b *Bot) Title() string { return b.c.Title }

// Has says whether the script has a function.
func (b *Bot) Has(fn string) bool { return slices.Contains(b.c.chatHas, fn) }

// At says where the chat is.
func (b *Bot) At(at ChatAt) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.at = at
}

func (b *Bot) where() ChatAt {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.at
}

// Call runs one of the script's functions, and gives what it returns.
func (b *Bot) Call(ctx context.Context, fn string, in ...any) (any, error) {
	return b.call(ctx, nil, fn, in...)
}

func (b *Bot) call(ctx context.Context, w *wire, fn string, in ...any) (any, error) {
	return b.try(ctx, w, nil, fn, in...)
}

func (b *Bot) try(ctx context.Context, w *wire, tried *Tried, fn string, in ...any) (any, error) {
	ctx, cancel := context.WithTimeout(ctx, maxTime)
	defer cancel()
	x, err := newRun(ctx, &caller{c: b.c, tool: Tool{Name: "chat", Write: true}, secret: []string{b.key, b.second}, tried: tried, auth: func(r *http.Request) error {
		b.c.Sign.put(r, b.key)
		return nil
	}})
	if err != nil {
		return nil, err
	}
	x.bot, x.wire = b, w
	if err := x.load(b.c.source); err != nil {
		return nil, err
	}
	f, ok := x.chat[fn]
	if !ok {
		return nil, fmt.Errorf("the script's chat has no %s", fn)
	}
	x.client = b.client // not before: it declares itself first
	var out any
	err = x.limited(func(th *rt.Thread) error {
		args := []rt.Value{x.toLua(b.where().lua())}
		for _, v := range in {
			args = append(args, x.toLua(v))
		}
		v, err := rt.Call1(th, f, args...)
		if err != nil {
			return err
		}
		out, err = toGo(v)
		return err
	})
	switch {
	case err == nil:
		return out, nil
	case ctx.Err() != nil && ctx.Err() != context.DeadlineExceeded:
		return nil, ctx.Err()
	case x.failed != nil && strings.Contains(err.Error(), x.failed.Text):
		return nil, x.failed
	}
	return nil, err
}

// wire is a connection of a bot's.
type wire struct {
	send  func(string) error
	hear  func(any)
	ready func()
	every func(time.Duration)
}

// Connect opens the connection that the script's connect names, and returns
// once the script says it's ready. What the script hears goes to hear, and why
// the connection ended, which it does in the end, to end.
func (b *Bot) Connect(ctx context.Context, hear func(any), end func(error)) (stop func(), err error) {
	got, err := b.Call(ctx, "connect")
	if err != nil {
		return nil, err
	}
	at, err := url.Parse(str(got))
	if err != nil || at.Scheme != "wss" && at.Scheme != "ws" {
		return nil, errors.New("connect gives an address that starts with wss://")
	}
	web := *at
	web.Scheme = "http" + strings.TrimPrefix(at.Scheme, "ws")
	if err := b.c.allows(&web); err != nil {
		return nil, err
	}
	first, cancel := context.WithTimeout(ctx, oneRequest)
	defer cancel()
	c, _, err := websocket.Dial(first, at.String(), &websocket.DialOptions{HTTPClient: &http.Client{Transport: b.client.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	if err != nil {
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err // without the address, which may have a ticket in it
		}
		return nil, fmt.Errorf("can't reach %s: %w", b.Title(), err)
	}
	c.SetReadLimit(maxAnswer)
	on, off := context.WithCancel(context.WithoutCancel(ctx))
	quit := func() { off(); _ = c.CloseNow() }
	ready, over, beat := make(chan struct{}), make(chan error, 1), make(chan time.Duration, 1)
	var was sync.Once
	w := &wire{hear: hear,
		send: func(s string) error {
			ctx, cancel := context.WithTimeout(on, 10*time.Second)
			defer cancel()
			return c.Write(ctx, websocket.MessageText, []byte(s))
		},
		ready: func() { was.Do(func() { close(ready) }) },
		every: func(d time.Duration) {
			select {
			case beat <- d:
			default:
			}
		}}
	finish := func(err error) {
		select {
		case over <- err:
			quit()
			end(err)
		default:
		}
	}
	crash.Go(func() {
		for {
			_, raw, err := c.Read(on)
			if err != nil {
				if code := websocket.CloseStatus(err); code >= 0 && b.Has("receive") {
					// The service's word for it may say what the user has to do.
					_, said := b.call(context.WithoutCancel(on), w, "receive", "", int64(code))
					if e, ok := errors.AsType[*ChatError](said); ok {
						finish(e)
						return
					}
				}
				finish(fmt.Errorf("the connection to %s broke: %w", b.Title(), err))
				return
			}
			if _, err := b.call(on, w, "receive", string(raw)); err != nil {
				finish(err)
				return
			}
		}
	})
	crash.Go(func() {
		var every time.Duration
		for {
			var next <-chan time.Time
			if every > 0 {
				next = time.After(every)
			}
			select {
			case <-on.Done():
				return
			case every = <-beat:
				continue
			case <-next:
			}
			if _, err := b.call(on, w, "beat"); err != nil {
				finish(err)
				return
			}
		}
	})
	select {
	case <-ready:
		return quit, nil
	case err := <-over:
		return nil, err
	case <-first.Done():
		quit()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%s took the connection, and said nothing more", b.Title())
	}
}

// chatLib gives the script what only a chat's functions can use.
func (x *run) chatLib(env *rt.Table) {
	fn := func(t *rt.Table, name string, f func([]any) (any, error)) {
		x.def(t, name, func(args []rt.Value) ([]rt.Value, error) {
			if x.bot == nil {
				return nil, fmt.Errorf("%s is for the functions of chat { … }", name)
			}
			in := make([]any, len(args))
			for i, a := range args {
				v, n, err := toGoSized(a)
				if err != nil {
					return nil, err
				}
				x.r.RequireCPU(uint64(n))
				in[i] = v
			}
			out, err := f(in)
			if err != nil {
				return nil, err
			}
			return []rt.Value{x.toLua(out)}, nil
		})
	}
	keep := rt.NewTable()
	fn(keep, "get", func(in []any) (any, error) {
		k, err := text(in, 0)
		if err != nil {
			return nil, err
		}
		x.bot.mu.Lock()
		raw := x.bot.kept[k]
		x.bot.mu.Unlock()
		if raw == nil {
			return nil, nil
		}
		return decodeJSON(raw)
	})
	fn(keep, "set", func(in []any) (any, error) {
		k, err := text(in, 0)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(arg(in, 1))
		if err != nil {
			return nil, err
		}
		b := x.bot
		b.mu.Lock()
		defer b.mu.Unlock()
		size := b.size - len(k) - len(b.kept[k]) + len(k) + len(raw)
		if b.kept[k] == nil {
			size += len(k)
		}
		if size > maxKept {
			return nil, errors.New("keep: that's over 1 MB")
		}
		b.kept[k], b.size = raw, size
		return nil, nil
	})
	x.r.SetEnv(env, "keep", rt.TableValue(keep))

	sock := rt.NewTable()
	on := func(name string, f func([]any) (any, error)) {
		fn(sock, name, func(in []any) (any, error) {
			if x.wire == nil {
				return nil, fmt.Errorf("socket.%s is for receive and beat", name)
			}
			return f(in)
		})
	}
	// With true after it, {key} in the text is the user's key: a script never
	// has that itself.
	on("send", func(in []any) (any, error) {
		s, err := text(in, 0)
		if err != nil {
			return nil, err
		}
		if arg(in, 1) == true {
			s = strings.ReplaceAll(s, keyMark, x.bot.key)
		}
		if err := x.wire.send(s); err != nil {
			return nil, fmt.Errorf("the connection to %s broke", x.bot.Title())
		}
		return nil, nil
	})
	on("ready", func([]any) (any, error) { x.wire.ready(); return nil, nil })
	on("every", func(in []any) (any, error) {
		var s float64
		switch v := arg(in, 0).(type) {
		case int64:
			s = float64(v)
		case float64:
			s = v
		}
		if s < 0.02 || s > 3600 {
			return nil, errors.New("socket.every takes seconds")
		}
		x.wire.every(time.Duration(s * float64(time.Second)))
		return nil, nil
	})
	x.r.SetEnv(env, "socket", rt.TableValue(sock))
	fn(env, "hear", func(in []any) (any, error) {
		if x.wire == nil {
			return nil, errors.New("hear is for receive: poll and past return what there is")
		}
		x.wire.hear(arg(in, 0))
		return nil, nil
	})
	fn(env, "fail", func(in []any) (any, error) {
		m, _ := arg(in, 0).(map[string]any)
		e := &ChatError{Kind: str(m["kind"]), Text: clip(x.hide(oneLine(str(m["text"]))), maxErr/2)}
		if e.Text == "" || e.Kind != "" && !slices.Contains(chatKinds, e.Kind) {
			return nil, fmt.Errorf(`fail { kind = "…", text = "…" }: kind is one of %s`, strings.Join(chatKinds, ", "))
		}
		switch v := m["wait"].(type) {
		case int64:
			e.Wait = time.Duration(v) * time.Second
		case float64:
			e.Wait = time.Duration(v * float64(time.Second))
		}
		x.failed = e
		return nil, errors.New(e.Text)
	})
}

// ChatFunctions are the names of what chat { … } can have.
func ChatFunctions() []string { return slices.Sorted(maps.Keys(chatFns)) }
