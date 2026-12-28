package clientapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/wire"
)

func init() { pollEvery, settle = 50*time.Millisecond, time.Millisecond }

type fake struct {
	Backend // nil: a test calls none of the rest
	mu      sync.Mutex
	state   State
	calls   []string
	hold    chan struct{}
	run     func(context.Context, Screen) (string, bool)
	events  chan Event
}

func (f *fake) Hello() Hello { return Hello{Agentyard: "test", ID: "x"} }
func (f *fake) State(context.Context) State {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state
}
func (f *fake) set(s State) { f.mu.Lock(); f.state = s; f.mu.Unlock() }
func (f *fake) Events(context.Context) (<-chan Event, error) {
	if f.events == nil {
		return nil, errors.New("none")
	}
	return f.events, nil
}
func (f *fake) Start(ctx context.Context, a string) error {
	f.mu.Lock()
	f.calls = append(f.calls, "start "+a)
	f.mu.Unlock()
	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
		}
	}
	if a == "bad" {
		return &wire.Error{Code: wire.CodeInternal, Message: "no agent bad"}
	}
	return nil
}
func (f *fake) Find(_ context.Context, agent, tab string) (Terminal, error) {
	if agent == "off" {
		return nil, &Failure{KindNotRunning, "off isn't running"}
	}
	return fakeTerm{f}, nil
}

type fakeTerm struct{ f *fake }

func (fakeTerm) Tab() string                                        { return "w1" }
func (t fakeTerm) Run(ctx context.Context, s Screen) (string, bool) { return t.f.run(ctx, s) }

// app is an app's side.
type app struct {
	t    *testing.T
	in   io.WriteCloser
	msgs chan *wire.Message
	kept []*wire.Message
	done chan error
	n    int
}

func connect(t *testing.T, b Backend) *app {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	a := &app{t: t, in: inW, msgs: make(chan *wire.Message, 10000), done: make(chan error, 1)}
	go func() {
		a.done <- Serve(context.Background(), inR, outW, b)
		outW.Close()
	}()
	go func() {
		r := bufio.NewReader(outR)
		for {
			l, err := r.ReadBytes('\n')
			if err != nil {
				close(a.msgs)
				return
			}
			m := &wire.Message{}
			if err := json.Unmarshal(l, m); err != nil {
				t.Errorf("not JSON: %q", l)
			}
			a.msgs <- m
		}
	}()
	t.Cleanup(func() { a.close() })
	return a
}

func (a *app) close() {
	a.in.Close()
	select {
	case <-a.done:
		a.done <- nil
	case <-time.After(5 * time.Second):
		a.t.Error("it didn't end with its input")
	}
}

func (a *app) raw(s string) { io.WriteString(a.in, s+"\n") }

func (a *app) send(method string, params any) string {
	a.n++
	id := fmt.Sprint(a.n)
	p, _ := json.Marshal(params)
	a.raw(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"method":%q,"params":%s}`, id, method, p))
	return id
}

// want is the first message that fits, the others kept for later.
func (a *app) want(what string, fits func(*wire.Message) bool) *wire.Message {
	a.t.Helper()
	for i, m := range a.kept {
		if fits(m) {
			a.kept = append(a.kept[:i:i], a.kept[i+1:]...)
			return m
		}
	}
	for late := time.After(5 * time.Second); ; {
		select {
		case m, ok := <-a.msgs:
			if !ok {
				a.t.Fatalf("the connection ended: no %s", what)
			}
			if fits(m) {
				return m
			}
			a.kept = append(a.kept, m)
		case <-late:
			a.t.Fatalf("no %s", what)
		}
	}
}

func (a *app) answer(id string) *wire.Message {
	a.t.Helper()
	return a.want("answer "+id, func(m *wire.Message) bool { return m.Method == "" && string(m.ID) == id })
}

func (a *app) call(method string, params any) *wire.Message {
	a.t.Helper()
	return a.answer(a.send(method, params))
}

func (a *app) note(method string) *wire.Message {
	a.t.Helper()
	return a.want(method, func(m *wire.Message) bool { return m.Method == method })
}

func (a *app) hello() *app {
	a.t.Helper()
	if m := a.call(MethodHello, HelloParams{Min: 1, Max: 1}); m.Error != nil {
		a.t.Fatal(m.Error)
	}
	return a
}

func kind(m *wire.Message) string {
	if m.Error == nil {
		return ""
	}
	var d ErrorData
	json.Unmarshal(m.Error.Data, &d)
	return d.Kind
}

func TestHello(t *testing.T) {
	a := connect(t, &fake{})
	if k := kind(a.call(MethodState, nil)); k != KindHello {
		t.Errorf("before hello: %q", k)
	}
	for _, p := range []HelloParams{{Min: 0, Max: 0}, {Min: MaxVersion + 1, Max: MaxVersion + 3}} {
		m := a.call(MethodHello, p)
		var d ErrorData
		if m.Error != nil {
			json.Unmarshal(m.Error.Data, &d)
		}
		if d != (ErrorData{KindVersion, MinVersion, MaxVersion}) {
			t.Errorf("%+v: %+v", p, d)
		}
	}
	if k := kind(a.call(MethodState, nil)); k != KindHello {
		t.Errorf("after a refused hello: %q", k)
	}
	// An app of later versions too, that says more than this knows.
	id := a.send(MethodHello, map[string]any{"min": 1, "max": 99, "color": []int{1}})
	var h Hello
	if err := a.answer(id).DecodeResult(&h); err != nil || h.Protocol != MaxVersion || h.Agentyard != "test" || len(h.Methods) != len(methods) {
		t.Errorf("%v %+v", err, h)
	}
}

// Whatever comes, it's answered in its turn and the connection lives.
func TestHostileInput(t *testing.T) {
	a := connect(t, &fake{}).hello()
	for _, l := range []string{"", "   ", "{", "null", "[]", `"x"`, `{"jsonrpc":"1.0","id":901,"method":"state.get"}`, `{"jsonrpc":"2.0","id":907}`,
		strings.Repeat("[", 100000), "\x00\xff\xfe", `{"jsonrpc":"2.0","id":900,"result":{}}`, `{"jsonrpc":"2.0","method":"state.get"}`,
		`{"jsonrpc":"2.0","method":"nope"}`, `{"jsonrpc":"2.0","id":null,"method":"state.get"}`,
		`{"jsonrpc":"2.0","method":"terminal.input","params":{"terminal":"9","data":"eA=="}}`, strings.Repeat("x", maxLine+10)} {
		a.raw(l)
	}
	for m, p := range map[string]any{
		"agent.start": 5, "agent.stop": []string{"x"}, "terminal.input": map[string]any{"terminal": "1", "data": "not base64!"},
		"terminal.resize": map[string]any{"terminal": "1", "cols": -1, "rows": 1 << 40}, "terminal.attach": AttachParams{Agent: "a", Cols: 0, Rows: 5}} {
		if r := a.call(m, p); r.Error == nil || r.Error.Code != wire.CodeInvalidParams {
			t.Errorf("%s: %+v", m, r.Error)
		}
	}
	if r := a.call("agent.fly", nil); r.Error == nil || r.Error.Code != wire.CodeMethodNotFound {
		t.Errorf("unknown method: %+v", r.Error)
	}
	if k := kind(a.call(MethodInput, InputParams{Terminal: "9"})); k != KindNoTerminal {
		t.Errorf("no such terminal: %q", k)
	}
	if r := a.call(MethodStart, AgentParams{"bad"}); r.Error == nil || r.Error.Message != "no agent bad" || kind(r) != KindFailed {
		t.Errorf("the daemon's error: %+v", r.Error)
	}
	if r := a.call(MethodStart, AgentParams{"good"}); r.Error != nil || string(r.Result) != "{}" {
		t.Errorf("start: %+v", r)
	}
}

// Slow calls hold up nothing else, up to a limit that's said.
func TestManyAtOnce(t *testing.T) {
	f := &fake{hold: make(chan struct{})}
	a := connect(t, f).hello()
	for range maxCalls {
		a.send(MethodStart, AgentParams{"a"})
	}
	if k := kind(a.call(MethodStart, AgentParams{"a"})); k != KindBusy {
		t.Errorf("one too many: %q", k)
	}
	if k := kind(a.call(MethodAck, AckParams{Terminal: "1"})); k != KindNoTerminal {
		t.Errorf("a terminal's while it's busy: %q", k)
	}
	close(f.hold)
	if r := a.answer(fmt.Sprint(1 + maxCalls)); r.Error != nil {
		t.Error(r.Error)
	}
	// A call is over just after its answer, so the next may still be too many.
	r := a.call(MethodState, nil)
	for end := time.Now().Add(10 * time.Second); r.Error != nil && kind(r) == KindBusy && time.Now().Before(end); r = a.call(MethodState, nil) {
		time.Sleep(time.Millisecond)
	}
	if r.Error != nil {
		t.Error(r.Error)
	}
}

// It ends with its input though a call never does.
func TestEndsWithInput(t *testing.T) {
	a := connect(t, &fake{hold: make(chan struct{})}).hello()
	a.send(MethodStart, AgentParams{"a"})
	a.call(MethodState, nil)
	a.close()
}

// It ends when it's told to, and with its input, though nobody reads what it
// says.
func TestEndsUnread(t *testing.T) {
	in, inW := io.Pipe()
	out, outW := io.Pipe()
	defer out.Close()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, in, outW, &fake{}) }()
	go io.WriteString(inW, `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"min":1,"max":1}}`+"\n")
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("it goes on")
	}
}

func TestWatch(t *testing.T) {
	f := &fake{state: State{Agents: []Agent{{Address: "a", State: "idle"}}}, events: make(chan Event, 1)}
	a := connect(t, f).hello()
	read := func(m *wire.Message) string {
		var s State
		b := m.Result
		if b == nil {
			b = m.Params
		}
		json.Unmarshal(b, &s)
		out := ""
		for _, x := range s.Agents {
			out += x.Address + " " + x.State + ";"
		}
		return out
	}
	if s := read(a.call(MethodWatch, nil)); s != "a idle;" {
		t.Fatal(s)
	}
	a.call(MethodWatch, nil) // twice is once
	time.Sleep(4 * pollEvery)
	f.set(State{Agents: []Agent{{Address: "a", State: "working"}, {Address: "b", State: "idle"}}})
	if s := read(a.note(NoteState)); s != "a working;b idle;" {
		t.Error(s)
	}
	f.events <- Event{Agent: "a", Step: "quiet"} // not asked for
	time.Sleep(4 * pollEvery)
	a.call(MethodEvents, nil)
	f.events <- Event{Agent: "a", Step: "download", Done: 5, Total: 10}
	var e Event
	json.Unmarshal(a.note(NoteEvent).Params, &e)
	if e.Step != "download" || e.Total != 10 {
		t.Errorf("%+v", e)
	}
	for _, m := range a.kept {
		if m.Method != "" {
			t.Errorf("sent for nothing: %s %s", m.Method, m.Params)
		}
	}
}

func TestTerminal(t *testing.T) {
	f := &fake{run: func(ctx context.Context, s Screen) (string, bool) {
		s.Grid(80, 24)
		io.WriteString(s.Out, "hello\xff")
		buf := make([]byte, 100)
		for {
			n, err := s.In.Read(buf)
			if err != nil {
				return "in ended", false
			}
			if string(buf[:n]) == "exit" {
				return "the program exited (code 0)", true
			}
			select {
			case <-s.Resized:
				c, r, _ := s.Size()
				fmt.Fprintf(s.Out, "[%dx%d]", c, r)
			default:
			}
			select {
			case on := <-s.Focus:
				fmt.Fprintf(s.Out, "[focus %v]", on)
			default:
			}
			s.Out.Write(buf[:n])
		}
	}}
	a := connect(t, f).hello()
	if k := kind(a.call(MethodAttach, AttachParams{Agent: "off", Cols: 80, Rows: 24})); k != KindNotRunning {
		t.Errorf("a stopped agent's: %q", k)
	}
	var at Attached
	a.call(MethodAttach, AttachParams{Agent: "a", Cols: 80, Rows: 24}).DecodeResult(&at)
	if at != (Attached{"1", "w1"}) {
		t.Fatalf("%+v", at)
	}
	got := ""
	until := func(s string) {
		t.Helper()
		for !strings.Contains(got, s) {
			var o Output
			json.Unmarshal(a.note(NoteOutput).Params, &o)
			got += string(o.Data)
		}
	}
	a.note(NoteResized)
	until("hello\xff")
	a.call(MethodResize, ResizeParams{at.Terminal, 100, 30})
	a.call(MethodResize, ResizeParams{at.Terminal, 120, 40}) // the last counts
	a.call(MethodFocus, FocusParams{at.Terminal, true})
	a.call(MethodFocus, FocusParams{at.Terminal, false})
	a.call(MethodInput, InputParams{at.Terminal, []byte("é\x1b[A")})
	until("[120x40][focus false]é\x1b[A")
	a.call(MethodInput, InputParams{at.Terminal, []byte("exit")})
	var e Ended
	json.Unmarshal(a.note(NoteEnded).Params, &e)
	if e != (Ended{"1", "the program exited (code 0)", true}) {
		t.Errorf("%+v", e)
	}
	if k := kind(a.call(MethodInput, InputParams{at.Terminal, []byte("x")})); k != KindNoTerminal {
		t.Errorf("after its end: %q", k)
	}
	a.call(MethodAttach, AttachParams{Agent: "a", Cols: 80, Rows: 24}).DecodeResult(&at)
	a.call(MethodDetach, DetachParams{at.Terminal})
	json.Unmarshal(a.note(NoteEnded).Params, &e)
	if e != (Ended{"2", "detached", false}) {
		t.Errorf("%+v", e)
	}
}

// With a window, a flood waits for the app, and everything else doesn't.
func TestWindow(t *testing.T) {
	sent := bytes.Repeat([]byte("0123456789"), 50_000)
	f := &fake{run: func(ctx context.Context, s Screen) (string, bool) {
		_, err := s.Out.Write(sent)
		return fmt.Sprint(err), true
	}}
	a := connect(t, f).hello()
	var at Attached
	a.call(MethodAttach, AttachParams{Agent: "a", Cols: 80, Rows: 24, Window: 1000}).DecodeResult(&at)
	time.Sleep(50 * time.Millisecond)
	a.call(MethodState, nil)
	var got []byte
	take := func() {
		for i := 0; i < len(a.kept); i++ {
			if m := a.kept[i]; m.Method == NoteOutput {
				var o Output
				json.Unmarshal(m.Params, &o)
				got = append(got, o.Data...)
				a.kept = append(a.kept[:i], a.kept[i+1:]...)
				i--
			}
		}
	}
	if take(); len(got) != 1000 {
		t.Fatalf("%d bytes with a window of 1000 and no ack", len(got))
	}
	for had := 0; len(got) < len(sent); {
		a.call(MethodAck, AckParams{at.Terminal, len(got) - had})
		had = len(got)
		var o Output
		json.Unmarshal(a.note(NoteOutput).Params, &o)
		got = append(got, o.Data...)
		take()
	}
	if !bytes.Equal(got, sent) {
		t.Error("it came out of order")
	}
	// Detaching ends one that waits.
	a.call(MethodAttach, AttachParams{Agent: "a", Cols: 80, Rows: 24, Window: 1}).DecodeResult(&at)
	a.call(MethodDetach, DetachParams{at.Terminal})
	a.want("its end", func(m *wire.Message) bool { return m.Method == NoteEnded && strings.Contains(string(m.Params), `"2"`) })
}
