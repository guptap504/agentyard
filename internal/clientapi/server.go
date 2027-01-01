package clientapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/wire"
)

// Backend does what an app asks.
type Backend interface {
	Hello() Hello // without Protocol and Methods
	State(ctx context.Context) State
	// Events are the steps of what's under way, and tell that the state may
	// have changed. The channel closes when they end.
	Events(ctx context.Context) (<-chan Event, error)

	Start(ctx context.Context, agent string) error
	Stop(ctx context.Context, agent string) error
	Restart(ctx context.Context, agent string) error
	Add(ctx context.Context, p AddParams) (Added, error)
	Remove(ctx context.Context, p RemoveParams) error
	Folders(ctx context.Context, p FoldersParams) (Folders, error)
	Options(ctx context.Context, p OptionsParams) (Options, error)

	SendTask(ctx context.Context, p SendParams) (Task, error)
	Task(ctx context.Context, id string) (Task, error)
	Accept(ctx context.Context, id string) error
	Defer(ctx context.Context, id string) error
	SendNow(ctx context.Context, id string) (Sent, error)
	Approve(ctx context.Context, id string) error
	Deny(ctx context.Context, id string) error

	Tabs(ctx context.Context, agent string) (Tabs, error)
	OpenTab(ctx context.Context, p OpenTabParams) (Tab, error)
	CloseTab(ctx context.Context, p TabParams) error
	// Find is where a tab's terminal is ("": the agent's own).
	Find(ctx context.Context, agent, tab string) (Terminal, error)
}

// Terminal is a tab's terminal, found.
type Terminal interface {
	Tab() string
	// Run shows it until ctx ends or it does.
	Run(ctx context.Context, s Screen) (reason string, closed bool)
}

// Screen is the app's side of a terminal.
type Screen struct {
	In       io.Reader
	Out      io.Writer
	Size     func() (cols, rows int, err error)
	Resized  <-chan struct{}
	Focus    <-chan bool
	Grid     func(cols, rows int) // the size the output is laid out for
	ReadOnly bool
	History  int
}

// Failure is an error of a kind.
type Failure struct {
	Kind    string
	Message string
}

func (f *Failure) Error() string { return f.Message }

const (
	maxLine    = 4 << 20 // of the app's: a pasted text at most
	maxCalls   = 64      // answered at once
	maxInput   = 1 << 20 // typed and not taken yet, a terminal
	maxScreens = 32
)

// How often the state is read with nothing said to have changed, and how
// soon after a change: many come together.
var (
	pollEvery = 2 * time.Second
	settle    = 100 * time.Millisecond
)

type server struct {
	b     Backend
	ctx   context.Context
	out   *wire.Writer
	calls chan struct{}
	wg    sync.WaitGroup
	wake  chan struct{}

	mu      sync.Mutex
	watched bool
	follows sync.Once
	events  bool
	screens map[string]*screen
	last    int
}

// method is one that can be asked: the types it takes and gives, for the
// test that holds it to what's promised, and what it does.
type method struct {
	in, out any
	// inOrder: it's done before the next message is read, so it may not wait.
	inOrder bool
	do      func(s *server, ctx context.Context, params any) (any, error)
	then    func(s *server, result any) // once it's answered
}

type none struct{}

func call[P, R any](do func(s *server, ctx context.Context, p P) (R, error)) method {
	return method{in: *new(P), out: *new(R), do: func(s *server, ctx context.Context, p any) (any, error) { return do(s, ctx, *p.(*P)) }}
}

func act[P any](do func(s *server, ctx context.Context, p P) error) method {
	return call(func(s *server, ctx context.Context, p P) (none, error) { return none{}, do(s, ctx, p) })
}

func ordered(m method) method { m.inOrder = true; return m }

func then(m method, f func(s *server, result any)) method { m.then = f; return m }

var methods map[string]method

func init() { // not in the declaration: hello lists them
	methods = map[string]method{
		MethodState: call(func(s *server, ctx context.Context, _ none) (State, error) { return s.b.State(ctx), nil }),
		MethodWatch: then(call(func(s *server, ctx context.Context, _ none) (State, error) { return s.b.State(ctx), nil }),
			func(s *server, r any) { s.watch(r.(State)) }),
		MethodEvents: ordered(act(func(s *server, _ context.Context, _ none) error {
			s.mu.Lock()
			s.events = true
			s.mu.Unlock()
			s.follow()
			return nil
		})),

		MethodStart:   act(func(s *server, ctx context.Context, p AgentParams) error { return s.changed(s.b.Start(ctx, p.Agent)) }),
		MethodStop:    act(func(s *server, ctx context.Context, p AgentParams) error { return s.changed(s.b.Stop(ctx, p.Agent)) }),
		MethodRestart: act(func(s *server, ctx context.Context, p AgentParams) error { return s.changed(s.b.Restart(ctx, p.Agent)) }),
		MethodRemove:  act(func(s *server, ctx context.Context, p RemoveParams) error { return s.changed(s.b.Remove(ctx, p)) }),
		MethodAdd: call(func(s *server, ctx context.Context, p AddParams) (Added, error) {
			a, err := s.b.Add(ctx, p)
			return a, s.changed(err)
		}),
		MethodFolders: call(func(s *server, ctx context.Context, p FoldersParams) (Folders, error) { return s.b.Folders(ctx, p) }),
		MethodOptions: call(func(s *server, ctx context.Context, p OptionsParams) (Options, error) { return s.b.Options(ctx, p) }),

		MethodTaskSend: call(func(s *server, ctx context.Context, p SendParams) (Task, error) {
			t, err := s.b.SendTask(ctx, p)
			return t, s.changed(err)
		}),
		MethodTaskGet:    call(func(s *server, ctx context.Context, p TaskParams) (Task, error) { return s.b.Task(ctx, p.Task) }),
		MethodTaskAccept: act(func(s *server, ctx context.Context, p TaskParams) error { return s.changed(s.b.Accept(ctx, p.Task)) }),
		MethodTaskDefer:  act(func(s *server, ctx context.Context, p TaskParams) error { return s.changed(s.b.Defer(ctx, p.Task)) }),
		MethodTaskSendNow: call(func(s *server, ctx context.Context, p TaskParams) (Sent, error) {
			r, err := s.b.SendNow(ctx, p.Task)
			return r, s.changed(err)
		}),
		MethodTaskApprove: act(func(s *server, ctx context.Context, p TaskParams) error { return s.changed(s.b.Approve(ctx, p.Task)) }),
		MethodTaskDeny:    act(func(s *server, ctx context.Context, p TaskParams) error { return s.changed(s.b.Deny(ctx, p.Task)) }),

		MethodTabs:     call(func(s *server, ctx context.Context, p AgentParams) (Tabs, error) { return s.b.Tabs(ctx, p.Agent) }),
		MethodTabOpen:  call(func(s *server, ctx context.Context, p OpenTabParams) (Tab, error) { return s.b.OpenTab(ctx, p) }),
		MethodTabClose: act(func(s *server, ctx context.Context, p TabParams) error { return s.b.CloseTab(ctx, p) }),

		MethodAttach: then(call((*server).attach), func(s *server, r any) { s.begin(r.(Attached).Terminal) }),
		MethodInput: ordered(act(func(s *server, _ context.Context, p InputParams) error {
			return s.on(p.Terminal, func(t *screen) error { return t.in.add(p.Data) })
		})),
		MethodAck: ordered(act(func(s *server, _ context.Context, p AckParams) error {
			return s.on(p.Terminal, func(t *screen) error { t.acked(p.Bytes); return nil })
		})),
		MethodResize: ordered(act(func(s *server, _ context.Context, p ResizeParams) error {
			if err := sizeOK(p.Cols, p.Rows); err != nil {
				return err
			}
			return s.on(p.Terminal, func(t *screen) error { t.resize(p.Cols, p.Rows); return nil })
		})),
		MethodFocus: ordered(act(func(s *server, _ context.Context, p FocusParams) error {
			return s.on(p.Terminal, func(t *screen) error { latest(t.focus, p.Focused); return nil })
		})),
		MethodDetach: ordered(act(func(s *server, _ context.Context, p DetachParams) error {
			return s.on(p.Terminal, func(t *screen) error { t.stop(); return nil })
		})),
	}
}

// endWait is how long what's under way gets to end with the connection. An app
// that's gone may have left output that nobody reads.
const endWait = 3 * time.Second

// Serve speaks with one app until its side closes or ctx ends.
func Serve(ctx context.Context, in io.Reader, out io.Writer, b Backend) error {
	ctx, cancel := context.WithCancel(ctx)
	s := &server{b: b, ctx: ctx, out: wire.NewWriter(out), calls: make(chan struct{}, maxCalls), wake: make(chan struct{}, 1), screens: map[string]*screen{}}
	defer cancel()
	ended := make(chan error, 1)
	crash.Go(func() {
		err := errors.New("agentyard failed") // unless it says otherwise
		defer func() { ended <- err }()
		err = s.read(in)
	})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-ended:
		cancel()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(endWait):
		}
		return err
	}
}

func (s *server) read(in io.Reader) error {
	r := wire.NewReaderSize(in, maxLine)
	said := false // hello
	for {
		m, err := r.Next()
		if bad, ok := errors.AsType[*wire.LineError](err); ok {
			e, ok := errors.AsType[*wire.Error](bad.Err)
			if !ok {
				e = &wire.Error{Code: wire.CodeInvalidRequest, Message: fmt.Sprintf("a message is longer than %d MB", maxLine>>20)}
			}
			id := bad.ID
			if len(id) == 0 {
				id = json.RawMessage("null")
			}
			if err := s.out.Send(&wire.Message{ID: id, Error: e}); err != nil {
				return err
			}
			continue
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if m.IsResponse() { // it's never asked anything
			continue
		}
		if m.Method == MethodHello {
			h, err := s.hello(m)
			s.answer(m, h, err)
			said = said || err == nil
			continue
		}
		if !said {
			s.answer(m, nil, &Failure{KindHello, "say hello first: its answer has the protocol version"})
			continue
		}
		s.handle(m)
	}
}

func (s *server) hello(m *wire.Message) (Hello, error) {
	var p HelloParams
	if err := m.DecodeParams(&p); err != nil {
		return Hello{}, err
	}
	v := min(p.Max, MaxVersion)
	if v < max(p.Min, MinVersion) {
		who := "this agentyard is too old for the app: update agentyard on this computer"
		if p.Max < MinVersion {
			who = "the app is too old for this agentyard: update the app"
		}
		return Hello{}, &Failure{KindVersion, who}
	}
	h := s.b.Hello()
	h.Protocol = v
	h.Methods = make([]string, 0, len(methods))
	for n := range methods {
		h.Methods = append(h.Methods, n)
	}
	slices.Sort(h.Methods)
	return h, nil
}

func (s *server) handle(m *wire.Message) {
	d, ok := methods[m.Method]
	if !ok {
		s.answer(m, nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "this agentyard has no " + m.Method})
		return
	}
	p := reflect.New(reflect.TypeOf(d.in)).Interface()
	if err := m.DecodeParams(p); err != nil {
		s.answer(m, nil, err)
		return
	}
	run := func() {
		var r any
		err := crash.Do(func() (err error) { r, err = d.do(s, s.ctx, p); return err })
		s.answer(m, r, err)
		if err == nil && d.then != nil {
			d.then(s, r)
		}
	}
	if d.inOrder {
		run()
		return
	}
	select {
	case s.calls <- struct{}{}:
	default:
		s.answer(m, nil, &Failure{KindBusy, "too much was asked at once"})
		return
	}
	s.wg.Go(func() {
		defer func() { <-s.calls }()
		run()
	})
}

// answer answers m, unless it's a notification, which wants none.
func (s *server) answer(m *wire.Message, r any, err error) {
	if !m.IsRequest() {
		return
	}
	a := &wire.Message{ID: m.ID}
	if err == nil {
		if a.Result, err = json.Marshal(r); err == nil {
			_ = s.out.Send(a)
			return
		}
	}
	a.Error, a.Result = asError(err), nil
	_ = s.out.Send(a)
}

func asError(err error) *wire.Error {
	if e, ok := errors.AsType[*wire.Error](err); ok && e.Code != wire.CodeInternal {
		return e
	}
	d := ErrorData{Kind: KindFailed}
	msg := err.Error()
	if e, ok := errors.AsType[*wire.Error](err); ok {
		msg = e.Message // the daemon's own words, without its code
	}
	if f, ok := errors.AsType[*Failure](err); ok {
		d.Kind = f.Kind
		if f.Kind == KindVersion {
			d.Min, d.Max = MinVersion, MaxVersion
		}
	}
	data, _ := json.Marshal(d)
	return &wire.Error{Code: CodeFailed, Message: msg, Data: data}
}

func (s *server) note(method string, v any) error {
	m, err := wire.NewNotification(method, v)
	if err != nil {
		return err
	}
	return s.out.Send(m)
}

// changed has the state read again soon, after something was done.
func (s *server) changed(err error) error {
	select {
	case s.wake <- struct{}{}:
	default:
	}
	return err
}

// watch sends the state whenever it's not what was sent last.
func (s *server) watch(sent State) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watched {
		return
	}
	s.watched = true
	s.follow()
	s.wg.Go(func() {
		was, _ := json.Marshal(sent)
		t := time.NewTicker(pollEvery)
		defer t.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-t.C:
			case <-s.wake:
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(settle):
				}
			}
			var now State
			if crash.Do(func() error { now = s.b.State(s.ctx); return nil }) != nil || s.ctx.Err() != nil {
				continue
			}
			is, _ := json.Marshal(now)
			if string(is) == string(was) {
				continue
			}
			if s.note(NoteState, now) != nil {
				return
			}
			was = is
		}
	})
}

// follow has the events followed, once: they're passed on if asked for, and
// say that the state may have changed.
func (s *server) follow() {
	s.follows.Do(func() { s.wg.Go(s.passOn) })
}

// passOn goes on over the daemon's restarts.
func (s *server) passOn() {
	for s.ctx.Err() == nil {
		ch, err := s.b.Events(s.ctx)
		if err == nil {
			for on := true; on; {
				var e Event
				select {
				case e, on = <-ch:
				case <-s.ctx.Done():
					return
				}
				_ = s.changed(nil)
				s.mu.Lock()
				wanted := s.events
				s.mu.Unlock()
				if on && wanted {
					_ = s.note(NoteEvent, e)
				}
			}
		}
		select {
		case <-s.ctx.Done():
		case <-time.After(pollEvery):
		}
	}
}

func sizeOK(cols, rows int) error {
	if cols < 1 || rows < 1 || cols > 2000 || rows > 2000 {
		return &wire.Error{Code: wire.CodeInvalidParams, Message: "a terminal needs cols and rows, from 1 to 2000"}
	}
	return nil
}

func (s *server) on(id string, do func(*screen) error) error {
	s.mu.Lock()
	t := s.screens[id]
	s.mu.Unlock()
	if t == nil {
		return &Failure{KindNoTerminal, "there's no terminal " + strconv.Quote(id) + ": it ended"}
	}
	return do(t)
}

func (s *server) attach(ctx context.Context, p AttachParams) (Attached, error) {
	if err := sizeOK(p.Cols, p.Rows); err != nil {
		return Attached{}, err
	}
	if p.Window < 0 || p.History < 0 {
		return Attached{}, &wire.Error{Code: wire.CodeInvalidParams, Message: "window and history can't be negative"}
	}
	at, err := s.b.Find(ctx, p.Agent, p.Tab)
	if err != nil {
		return Attached{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.screens) >= maxScreens {
		return Attached{}, &Failure{KindBusy, fmt.Sprintf("%d terminals are attached already: detach one", maxScreens)}
	}
	s.last++
	t := newScreen(s, strconv.Itoa(s.last), at, p)
	s.screens[t.id] = t
	return Attached{Terminal: t.id, Tab: at.Tab()}, nil
}

// begin starts a terminal's output, once the app has been told its name.
func (s *server) begin(id string) {
	s.mu.Lock()
	t := s.screens[id]
	s.mu.Unlock()
	if t == nil { // detached at once
		return
	}
	s.wg.Go(func() {
		e := Ended{Terminal: t.id, Reason: "agentyard failed"}
		if err := crash.Do(func() error { e.Reason, e.Closed = t.run(); return nil }); err != nil {
			e.Reason = err.Error()
		}
		t.stop()
		s.mu.Lock()
		delete(s.screens, t.id)
		s.mu.Unlock()
		_ = s.note(NoteEnded, e)
	})
}
