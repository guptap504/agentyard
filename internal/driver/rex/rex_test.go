package rex

// Hermetic tests: a scripted rex. The event lines are copies of what Rex
// 1.0.1 printed in the integration runs.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/guptap504/agentyard/internal/driver"
)

func osc7501(st, msg string) string {
	return "\x1b]7501;state=" + st + ":id=agentyard:app=agentyard:msg=" + base64.StdEncoding.EncodeToString([]byte(msg)) + "\x1b\\"
}

// script is a fake rex: API calls answered by method, spawns by
// subcommand, and event streams fed from channels.
type script struct {
	mu      sync.Mutex
	calls   [][]string
	stdins  map[string][]byte // method → last stdin
	api     map[string]func(in []byte) (string, error)
	spawn   map[string]string // "new" / "window" → stdout
	streams chan *fakeStream  // handed to Stream calls in order
	silent  bool              // a session's stream doesn't begin with its own client_connected
	down    func() bool       // the server is down: Stream fails
}

type fakeStream struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func newFakeStream() *fakeStream {
	r, w := io.Pipe()
	return &fakeStream{r: r, w: w}
}

func (f *fakeStream) send(lines ...string) {
	for _, l := range lines {
		fmt.Fprintln(f.w, l)
	}
}

func newScript() *script {
	return &script{stdins: map[string][]byte{}, api: map[string]func([]byte) (string, error){}, spawn: map[string]string{}, streams: make(chan *fakeStream, 8)}
}

func (s *script) Run(_ context.Context, args []string, stdin []byte) ([]byte, error) {
	s.mu.Lock()
	s.calls = append(s.calls, args)
	s.mu.Unlock()
	i := slices.Index(args, "api")
	if i >= 0 && i+2 < len(args) && args[i+1] == "call" {
		method := args[i+2]
		s.mu.Lock()
		s.stdins[method] = stdin
		fn := s.api[method]
		s.mu.Unlock()
		if fn == nil {
			return nil, fmt.Errorf("script: no answer for %s", method)
		}
		out, err := fn(stdin)
		return []byte(out), err
	}
	for _, sub := range []string{"window", "new"} {
		if slices.Contains(args, sub) {
			return []byte(s.spawn[sub]), nil
		}
	}
	return nil, fmt.Errorf("script: unexpected %q", args)
}

func (s *script) Stream(ctx context.Context, args []string) (io.ReadCloser, func() error, error) {
	s.mu.Lock()
	s.calls = append(s.calls, args)
	down := s.down
	s.mu.Unlock()
	if down != nil && down() {
		return nil, nil, &Error{Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running"}
	}
	select {
	case f := <-s.streams:
		go func() { <-ctx.Done(); f.w.Close() }()
		if slices.Contains(args, "-s") && !s.silent {
			own := `{"type":"session_event","payload":{"session_id":"x","event":{"type":"client_connected","payload":{}}}}` + "\n"
			return struct {
				io.Reader
				io.Closer
			}{io.MultiReader(strings.NewReader(own), f.r), f.r}, func() error { return nil }, nil
		}
		return f.r, func() error { return nil }, nil
	case <-time.After(2 * time.Second):
		return nil, nil, errors.New("script: no stream")
	}
}

func (s *script) answer(method, out string) {
	s.mu.Lock()
	s.api[method] = func([]byte) (string, error) { return out, nil }
	s.mu.Unlock()
}

func (s *script) answerFn(method string, fn func(in []byte) (string, error)) {
	s.mu.Lock()
	s.api[method] = fn
	s.mu.Unlock()
}

func notFound() error { return &Error{Code: "not_found", Err: errors.New("exit status 3")} }

const (
	sid   = "session:01a2849c-5c4f-77fa-ba58-646b02cfc791"
	blkA  = "block:01a2849c-6dbb-72d6-8c29-1296ae256fce"
	blkB  = "block:01a2849c-df38-7e9a-9bb5-354e33387ae4"
	winA  = "window:01a2849c-6dc7-7213-9cd7-8428cf66f1e9"
	inst1 = "f108abb7-9d5b-46e4-bb8b-63a7756d8255"
	inst2 = "70bbcdcd-a0a5-4b0e-b132-f758032506ed"
)

func sessEv(inner string) string {
	return `{"type":"session_event","payload":{"session_id":"` + sid + `","event":` + inner + `}}`
}

func blockEv(block, name, payload string) string {
	return sessEv(`{"type":"block_event","payload":{"block_id":"` + block + `","creator_name":"com.superlogical.terminal","name":"` + name + `","payload":` + payload + `}}`)
}

func TestTranslateCloseVersusExit(t *testing.T) {
	d := New(WithRunner(newScript()))
	tr := &sessionTrack{exited: map[string]bool{}}
	var got []driver.Event
	for _, l := range []string{
		// A person closes A's window while it runs (Rex 1.0.1 sends no reason).
		sessEv(`{"type":"client_connected","payload":{"client_id":"client:x"}}`),
		sessEv(`{"type":"window_closed","payload":{"window_id":"` + winA + `"}}`),
		sessEv(`{"type":"session_view_changed","payload":{"revision":4}}`),
		sessEv(`{"type":"block_closed","payload":{"block_id":"` + blkA + `"}}`),
		// B's program exits 3.
		blockEv(blkB, "process_changed", `{"generation":2,"foreground":null}`),
		blockEv(blkB, "child_exited", `{"exit_code":3,"error":"exit status 3"}`),
		sessEv(`{"type":"window_closed","payload":{"window_id":"window:b"}}`),
		sessEv(`{"type":"block_closed","payload":{"block_id":"` + blkB + `"}}`),
	} {
		evs, done := d.translate([]byte(l), tr)
		if done {
			t.Fatal("done early")
		}
		got = append(got, evs...)
	}
	want := []driver.Event{
		{Kind: driver.EventWindowClosed, SessionID: sid, Window: winA},
		{Kind: driver.EventBlockClosed, SessionID: sid, Block: blkA, ByUser: true},
		{Kind: driver.EventProcess, SessionID: sid, Block: blkB}, // nothing in front
		{Kind: driver.EventChildExited, SessionID: sid, Block: blkB, ExitCode: 3},
		{Kind: driver.EventWindowClosed, SessionID: sid, Window: "window:b"},
		{Kind: driver.EventBlockClosed, SessionID: sid, Block: blkB, ByUser: false},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	// A newer server's reason wins.
	evs, _ := d.translate([]byte(sessEv(`{"type":"block_closed","payload":{"block_id":"block:c","reason":"exit"}}`)), tr)
	if len(evs) != 1 || evs[0].ByUser {
		t.Fatalf("reason=exit: %+v", evs)
	}
	if _, done := d.translate([]byte(`{"type":"session_destroyed","payload":{"session_id":"`+sid+`"}}`), tr); !done {
		t.Fatal("session_destroyed doesn't end the stream")
	}
}

func TestTranslateProgramStatus(t *testing.T) {
	d := New(WithRunner(newScript()))
	tr := &sessionTrack{exited: map[string]bool{}}
	var got []driver.Event
	for _, l := range []string{
		blockEv(blkA, "program_status_changed", `{"id":"","record":{"state":"working","app":"claude-code","effective_app":"claude-code","msg":"hello badge","updated_at":"2026-12-17T20:59:27.028772+05:30","owner":{"pid":39020,"name":"bash"}},"reason":"report"}`),
		blockEv(blkA, "program_status_changed", `{"id":"agentyard","record":{"id":"agentyard","state":"blocked","kind":"question","app":"agentyard","effective_app":"agentyard","msg":"hello badge","owner":{"pid":40225,"name":"smolvm-bin"}},"reason":"report"}`),
		blockEv(blkA, "program_status_removed", `{"ids":["agentyard"],"reason":"clear"}`),
		blockEv(blkA, "title_changed", `{"title":"Claude Code"}`),
		`not json`,
	} {
		evs, _ := d.translate([]byte(l), tr)
		got = append(got, evs...)
	}
	want := []driver.Event{
		{Kind: driver.EventProgramStatus, SessionID: sid, Block: blkA, Status: driver.ProgramStatus{App: "claude-code", State: "working", Msg: "hello badge"}},
		{Kind: driver.EventProgramStatus, SessionID: sid, Block: blkA, Status: driver.ProgramStatus{ID: "agentyard", App: "agentyard", State: "blocked", Kind: "question", Msg: "hello badge"}},
		{Kind: driver.EventProgramStatus, SessionID: sid, Block: blkA, Status: driver.ProgramStatus{ID: "agentyard", State: "clear"}},
		{Kind: driver.EventTitle, SessionID: sid, Block: blkA, Title: "Claude Code"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestSpawnArgv(t *testing.T) {
	s := newScript()
	s.spawn["new"] = `{"session_id":"` + sid + `","initial_windows":[{"window_id":"` + winA + `","block_ids":["` + blkA + `"],"revision":1}]}`
	s.answer("server.status", `{"instance_id":"`+inst1+`"}`)
	d := New(WithRunner(s), WithServer("unix:///tmp/x.sock"))
	b, err := d.NewSession(context.Background(), []string{"rex", "new", "backend", "--window", "agent", "--json", "--", "smolvm", "machine", "exec", "-it", "--", "claude", "--json"})
	if err != nil || b != (driver.Block{SessionID: sid, ID: blkA, Instance: inst1, Window: winA}) {
		t.Fatalf("NewSession = %+v, %v", b, err)
	}
	want := []string{"-S", "unix:///tmp/x.sock", "--autostart=false", "new", "backend", "--window", "agent", "--json", "--", "smolvm", "machine", "exec", "-it", "--", "claude", "--json"}
	if !slices.Equal(s.calls[0], want) {
		t.Fatalf("argv %q\nwant %q", s.calls[0], want)
	}
	// --json after -- is the harness's, not rex's.
	if _, err := d.NewSession(context.Background(), []string{"rex", "new", "backend", "--", "claude", "--json"}); err == nil {
		t.Fatal("no error without rex's --json")
	}
	if _, err := d.NewWindow(context.Background(), []string{"rex", "new", "backend", "--json"}); err == nil {
		t.Fatal("NewWindow took a rex new argv")
	}
}

func TestNewWindowFindsSession(t *testing.T) {
	s := newScript()
	s.spawn["window"] = `{"window_id":"` + winA + `","block_ids":["` + blkA + `"],"revision":2}`
	s.answer("server.status", `{"instance_id":"`+inst1+`"}`)
	s.answer("session.list", `{"sessions":[{"session_id":"session:other","label":"backend"},{"session_id":"`+sid+`","label":"backend"}]}`)
	s.answerFn("session.view", func(in []byte) (string, error) {
		if bytes.Contains(in, []byte(sid)) {
			return `{"active_window_id":"w0","windows":[{"window_id":"w0"},{"window_id":"` + winA + `","focused_block_id":"` + blkA + `"}]}`, nil
		}
		return `{"windows":[{"window_id":"w9"}]}`, nil
	})
	d := New(WithRunner(s))
	b, err := d.NewWindow(context.Background(), []string{"rex", "window", "new", "-s", "backend", "agent", "--json", "--", "claude"})
	if err != nil || b != (driver.Block{SessionID: sid, ID: blkA, Instance: inst1, Window: winA}) {
		t.Fatalf("NewWindow = %+v, %v", b, err)
	}
}

func TestFindSession(t *testing.T) {
	s := newScript()
	s.answer("session.list", `{"sessions":[{"session_id":"s1","label":"a"},{"session_id":"s2","label":"b"},{"session_id":"s3","label":"b"}]}`)
	d := New(WithRunner(s))
	if id, ok, err := d.FindSession(context.Background(), "a"); id != "s1" || !ok || err != nil {
		t.Fatal(id, ok, err)
	}
	if _, ok, err := d.FindSession(context.Background(), "c"); ok || err != nil {
		t.Fatal(ok, err)
	}
	if _, _, err := d.FindSession(context.Background(), "b"); err == nil {
		t.Fatal("two sessions labelled b: no error")
	}
}

func TestWrite(t *testing.T) {
	s := newScript()
	s.answer("session.list", `{"sessions":[{"session_id":"`+sid+`","label":"a"}]}`)
	s.answer("session.list_blocks", `{"blocks":[{"block_id":"`+blkA+`"}]}`)
	s.answerFn("block.method", func(in []byte) (string, error) {
		var req struct {
			Args struct{ Data string } `json:"args"`
		}
		json.Unmarshal(in, &req)
		return fmt.Sprintf(`{"bytes_written":%d}`, len(req.Args.Data)), nil
	})
	d := New(WithRunner(s))
	data := "\x1b[200~[a2a · from f · task t-1] héllo\nline 2\x1b[201~\r"
	if err := d.Write(context.Background(), blkA, data); err != nil {
		t.Fatal(err)
	}
	var req struct {
		Session string `json:"session_id"`
		Block   string `json:"block_id"`
		Method  string `json:"method"`
		Args    struct {
			Data string `json:"data"`
		} `json:"args"`
	}
	json.Unmarshal(s.stdins["block.method"], &req)
	if req.Session != sid || req.Block != blkA || req.Method != "write" || req.Args.Data != data {
		t.Fatalf("request %+v", req)
	}
	// A missing block is ErrNoBlock, not an exit.
	s.answer("session.list_blocks", `{"blocks":[]}`)
	if err := New(WithRunner(s)).Write(context.Background(), blkB, "x"); !errors.Is(err, ErrNoBlock) {
		t.Fatalf("missing block: %v", err)
	}
	if !errors.Is(notFound(), ErrNoBlock) {
		t.Fatal("not_found isn't ErrNoBlock")
	}
}

func TestCapture(t *testing.T) {
	screenVT := strings.Repeat("old line\r\n", 3) + "───\r\n❯ \r\n───\r\n\x1b[5;3H"
	for _, tc := range []struct {
		name     string
		format   func(args map[string]any) string
		blob     func(args map[string]any) string
		process  string
		instance string
		wantVT   string
		exited   bool
	}{
		{name: "whole", format: func(map[string]any) string { return jsonContent(screenVT, 0, 0) }, process: `{"last_exit":null,"child":{"pid":1}}`, instance: inst1, wantVT: strings.TrimSuffix(screenVT, "\x1b[5;3H")},
		{name: "exited", format: func(map[string]any) string { return jsonContent(screenVT, 0, 0) }, process: `{"last_exit":{"exit_code":1,"error":"exit status 1"}}`, instance: inst1, wantVT: strings.TrimSuffix(screenVT, "\x1b[5;3H"), exited: true},
		{name: "after a server restart", format: func(map[string]any) string { return jsonContent(screenVT, 0, 0) }, process: `{"last_exit":null}`, instance: inst2, wantVT: strings.TrimSuffix(screenVT, "\x1b[5;3H"), exited: true},
		{
			name: "tail of a large scrollback",
			format: func(map[string]any) string {
				return jsonContent("first part", 7, 2_000_000)
			},
			blob: func(args map[string]any) string {
				off := int(args["offset"].(float64))
				if off != 2_000_000-captureTail {
					return `{"id":7,"data":"wrong offset","total":2000000,"eof":true}`
				}
				return `{"id":7,"data":"rtial line\r\n` + jsonEsc(screenVT) + `","total":2000000,"eof":true}`
			},
			process: `{"last_exit":null}`, instance: inst1, wantVT: strings.TrimSuffix(screenVT, "\x1b[5;3H"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newScript()
			s.answer("server.status", `{"instance_id":"`+tc.instance+`"}`)
			s.answerFn("block.method", func(in []byte) (string, error) {
				var req struct {
					Method string         `json:"method"`
					Args   map[string]any `json:"args"`
				}
				json.Unmarshal(in, &req)
				switch req.Method {
				case "size":
					return `{"columns":80,"rows":3}`, nil
				case "format":
					if req.Args["format"] != "vt" || req.Args["extra_cursor"] != true {
						return "", fmt.Errorf("format args %v", req.Args)
					}
					return tc.format(req.Args), nil
				case "blob_read":
					return tc.blob(req.Args), nil
				case "process":
					return tc.process, nil
				}
				return "", fmt.Errorf("method %s", req.Method)
			})
			d := New(WithRunner(s))
			d.blocks[blkA] = blockInfo{session: sid, instance: inst1}
			c, err := d.Capture(context.Background(), blkA)
			if err != nil {
				t.Fatal(err)
			}
			if c.VT != tc.wantVT || c.Rows != 3 || c.CursorRow != 5 || c.CursorCol != 3 || c.Exited != tc.exited {
				t.Fatalf("capture %+v", c)
			}
		})
	}
}

func jsonEsc(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

func jsonContent(content string, id, total int) string {
	m := map[string]any{"content": content}
	if id != 0 {
		m["id"], m["total"] = id, total
	}
	b, _ := json.Marshal(m)
	return string(b)
}

func TestView(t *testing.T) {
	s := newScript()
	s.answer("session.view", `{"active_window_id":"w2","windows":[{"window_id":"w1","focused_block_id":"b1"},{"window_id":"w2","focused_block_id":"b2"}]}`)
	for _, tc := range []struct {
		clients string
		app     bool
	}{
		{`{"clients":[{"info":{"kind":"cli","name":"rex"},"connection_state":"connected"}]}`, false},
		{`{"clients":[{"info":{"kind":"app","name":"Rex"},"connection_state":"connected"}]}`, true},
		{`{"clients":[{"info":{"kind":"app","name":"Rex"}}]}`, true},
		{`{"clients":[{"info":{"kind":"app","name":"Rex"},"connection_state":"lost"}]}`, false},
		{`{"clients":null}`, false},
	} {
		s.answer("session.list_clients", tc.clients)
		v, err := New(WithRunner(s)).View(context.Background(), sid)
		if err != nil || v.AppAttached != tc.app || v.FocusedBlock != "b2" {
			t.Fatalf("%s: %+v %v", tc.clients, v, err)
		}
	}
}

func TestWatchServerRestart(t *testing.T) {
	old := reconnectBackoff
	reconnectBackoff = []time.Duration{time.Millisecond}
	defer func() { reconnectBackoff = old }()

	s := newScript()
	var mu sync.Mutex
	current, up := inst1, true
	s.answer("session.list", `{"sessions":[{"session_id":"`+sid+`","label":"backend"}]}`)
	s.answerFn("server.status", func([]byte) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if !up {
			return "", &Error{Err: errors.New("exit status 4"), Stderr: "Error: no Rex server is running"}
		}
		return `{"instance_id":"` + current + `"}`, nil
	})
	s.down = func() bool { mu.Lock(); defer mu.Unlock(); return !up }
	st1 := newFakeStream()
	s.streams <- st1
	d := New(WithRunner(s))
	var evs events
	stop, err := d.WatchServer(context.Background(), evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	st1.send(
		`{"type":"session_created","payload":{"session":{"session_id":"session:new","label":"frontend"}}}`,
		sessEv(`{"type":"block_closed","payload":{"block_id":"`+blkA+`"}}`),
		`{"type":"session_destroyed","payload":{"session_id":"`+sid+`"}}`,
	)
	evs.wait(t, time.Second, "removed", func(ev driver.Event) bool { return ev.Kind == driver.EventSessionRemoved })

	// The server goes away and comes back with a new instance.
	mu.Lock()
	up = false
	mu.Unlock()
	st2 := newFakeStream()
	s.streams <- st2
	st1.w.Close()
	time.Sleep(20 * time.Millisecond)
	mu.Lock()
	up, current = true, inst2
	mu.Unlock()
	evs.wait(t, 2*time.Second, "server_restarted", func(ev driver.Event) bool { return ev.Kind == driver.EventServerRestarted })

	// A dropped stream with the same instance is not a restart.
	st3 := newFakeStream()
	s.streams <- st3
	st2.w.Close()
	time.Sleep(50 * time.Millisecond)
	st3.send(`{"type":"session_created","payload":{"session":{"session_id":"session:n2","label":"x"}}}`)
	evs.wait(t, time.Second, "created after reconnect", func(ev driver.Event) bool { return ev.SessionID == "session:n2" })

	want := []driver.Event{
		{Kind: driver.EventSessionCreated, SessionID: "session:new", Label: "frontend"},
		{Kind: driver.EventSessionRemoved, SessionID: sid, Label: "backend"},
		{Kind: driver.EventServerGone}, // once per outage, however many reconnects fail
		{Kind: driver.EventServerRestarted},
		{Kind: driver.EventSessionCreated, SessionID: "session:n2", Label: "x"},
	}
	if got := evs.all(); !slices.Equal(got, want) {
		t.Fatalf("got %s", fmtEvents(got))
	}
	stop()
	st3.send(`{"type":"session_created","payload":{"session":{"session_id":"session:late","label":"x"}}}`)
	time.Sleep(20 * time.Millisecond)
	evs.none(t, "event after stop", func(ev driver.Event) bool { return ev.SessionID == "session:late" })
}

func TestWatchEndsOnSessionDestroyed(t *testing.T) {
	s := newScript()
	s.answer("session.view", `{"windows":[]}`)
	st := newFakeStream()
	s.streams <- st
	d := New(WithRunner(s))
	var evs events
	stop, err := d.Watch(context.Background(), sid, evs.add)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	st.send(
		blockEv(blkA, "child_exited", `{"exit_code":-1,"error":"signal: killed"}`),
		`{"type":"session_destroyed","payload":{"session_id":"`+sid+`"}}`,
	)
	evs.wait(t, time.Second, "child_exited", blockIs(driver.EventChildExited, blkA))
	// The driver ends the stream itself: Rex keeps it open forever.
	deadline := time.Now().Add(time.Second)
	for {
		_, err := st.w.Write([]byte("x\n"))
		if err != nil {
			break // reader closed
		}
		if time.Now().After(deadline) {
			t.Fatal("stream still read after session_destroyed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if s.calls[len(s.calls)-1][len(s.calls[len(s.calls)-1])-1] != "--json" || !slices.Contains(s.calls[len(s.calls)-1], sid) {
		t.Fatalf("stream argv %q", s.calls[len(s.calls)-1])
	}
}

// Watch returns once the server sends events, so what a caller finds out
// after it, and what the events say, leaves no gap between them.
func TestWatchReturnsSubscribed(t *testing.T) {
	s := newScript()
	s.silent = true
	s.answer("session.view", `{"windows":[]}`)
	st := newFakeStream()
	s.streams <- st
	back := make(chan func(), 1)
	go func() {
		stop, err := New(WithRunner(s)).Watch(context.Background(), sid, func(driver.Event) {})
		if err != nil {
			t.Error(err)
		}
		back <- stop
	}()
	select {
	case <-back:
		t.Fatal("back before the stream began")
	case <-time.After(100 * time.Millisecond):
	}
	st.send(`{"type":"session_event","payload":{"session_id":"` + sid + `","event":{"type":"client_connected","payload":{}}}}`)
	select {
	case stop := <-back:
		stop()
	case <-time.After(time.Second):
		t.Fatal("not back once it began")
	}
}

func TestWatchMissingSession(t *testing.T) {
	s := newScript()
	s.answerFn("session.view", func([]byte) (string, error) { return "", notFound() })
	if _, err := New(WithRunner(s)).Watch(context.Background(), sid, func(driver.Event) {}); !errors.Is(err, ErrNoBlock) {
		t.Fatalf("err = %v", err)
	}
}

func TestCloseBlockInstanceAdopt(t *testing.T) {
	s := newScript()
	var closed []byte
	s.answerFn("block.close", func(in []byte) (string, error) {
		if closed != nil {
			return "", notFound()
		}
		closed = in
		return `{"block_id":"` + blkA + `"}`, nil
	})
	current := inst2
	s.answerFn("server.status", func([]byte) (string, error) { return `{"instance_id":"` + current + `"}`, nil })
	d := New(WithRunner(s))
	ctx := context.Background()
	if err := d.CloseBlock(ctx, sid, blkA); err != nil {
		t.Fatal(err)
	}
	var in map[string]any
	if json.Unmarshal(closed, &in); in["session_id"] != sid || in["block_id"] != blkA || in["undoable"] != nil {
		t.Errorf("block.close args = %s", closed)
	}
	if err := d.CloseBlock(ctx, sid, blkA); err != nil {
		t.Errorf("closing a gone block: %v", err)
	}
	if got, err := d.Instance(ctx); err != nil || got != inst2 {
		t.Errorf("Instance = %q, %v", got, err)
	}
	// A block adopted from an earlier instance captures as exited.
	d.Adopt(driver.Block{SessionID: sid, ID: blkA, Instance: inst1})
	s.answerFn("block.method", func(in []byte) (string, error) {
		switch {
		case bytes.Contains(in, []byte(`"size"`)):
			return `{"columns":80,"rows":5}`, nil
		case bytes.Contains(in, []byte(`"format"`)):
			return jsonContent("x\n", 0, 0), nil
		default:
			return `{"last_exit":null}`, nil
		}
	})
	if c, err := d.Capture(ctx, blkA); err != nil || !c.Exited {
		t.Errorf("stale adopted block: %+v %v", c, err)
	}
}

// Windows counts session.view's windows (Rex keeps a session with none);
// DestroySession is session.destroy, and a gone session isn't an error.
// Checked against a throwaway Rex 1.0.1 server: closing a session's last
// block leaves it listed with no "windows" key in its view.
func TestWindowsDestroySession(t *testing.T) {
	s := newScript()
	views := []string{`{"windows":[{"window_id":"` + winA + `"}]}`, `{"revision":2,"session_id":"` + sid + `","label":"backend"}`}
	s.answerFn("session.view", func([]byte) (string, error) {
		if len(views) == 0 {
			return "", notFound()
		}
		v := views[0]
		views = views[1:]
		return v, nil
	})
	var destroyed []byte
	s.answerFn("session.destroy", func(in []byte) (string, error) {
		if destroyed != nil {
			return "", &Error{Code: "session_not_found", Err: errors.New("exit status 3")}
		}
		destroyed = in
		return `{}`, nil
	})
	d := New(WithRunner(s))
	ctx := context.Background()
	for _, want := range []int{1, 0} {
		if n, err := d.Windows(ctx, sid); err != nil || n != want {
			t.Errorf("Windows = %d, %v; want %d", n, err, want)
		}
	}
	if _, err := d.Windows(ctx, sid); !errors.Is(err, ErrNoBlock) {
		t.Errorf("Windows of a gone session: %v", err)
	}
	if err := d.DestroySession(ctx, sid); err != nil {
		t.Fatal(err)
	}
	var in map[string]any
	if json.Unmarshal(destroyed, &in); in["session_id"] != sid || in["undoable"] != nil {
		t.Errorf("session.destroy args = %s", destroyed)
	}
	if err := d.DestroySession(ctx, sid); err != nil {
		t.Errorf("destroying a gone session: %v", err)
	}
}

// The tab-state events, as Rex 1.0.1 printed them (testdata/tab-events.jsonl,
// recorded from `rex events --all --json` on a private server): OSC 9;4
// progress in each state, the bell, vi and a Python server in front, and
// the server's port opening and closing.
func TestTranslateTabState(t *testing.T) {
	raw, err := os.ReadFile("testdata/tab-events.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	d := New(WithRunner(newScript()))
	tr := &sessionTrack{exited: map[string]bool{}}
	var got []driver.Event
	for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		evs, _ := d.translate([]byte(l), tr)
		got = append(got, evs...)
	}
	const s, b = "session:01a29947-86ee-7f2a-8052-20c8eaa6b656", "block:01a29947-86ef-70ab-90a5-0260165bc2a9"
	prog := func(st string, pc int) driver.Event {
		return driver.Event{Kind: driver.EventProgress, SessionID: s, Block: b, Progress: driver.Progress{State: st, Percent: pc}}
	}
	fg := func(name string, self bool) driver.Event {
		return driver.Event{Kind: driver.EventProcess, SessionID: s, Block: b, Foreground: name, ForegroundSelf: self}
	}
	bell := driver.Event{Kind: driver.EventBell, SessionID: s, Block: b}
	want := []driver.Event{
		prog("set", 40), prog("error", 70), prog("indeterminate", -1), prog("pause", 10), prog("remove", -1),
		bell,
		fg("vi", false), bell, fg("zsh", true), fg("python3.15", false),
		{Kind: driver.EventPorts, SessionID: s, Block: b},
		fg("zsh", true),
		{Kind: driver.EventPorts, SessionID: s, Block: b},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d: %+v", len(got), len(want), got)
	}
	ports := [][]driver.ListenPort{{{Port: 18765, Address: "127.0.0.1", PID: 98251, Process: "python3.15"}}, {}}
	for i := range want {
		g := got[i]
		if g.Kind == driver.EventPorts {
			if g.Ports == nil || g.Ports.Status != "ok" || !slices.Equal(g.Ports.Ports, ports[0]) {
				t.Errorf("event %d: ports %+v, want %+v", i, g.Ports, ports[0])
			}
			ports = ports[1:]
			g.Ports = nil
		}
		if g != want[i] {
			t.Errorf("event %d: got %+v, want %+v", i, g, want[i])
		}
	}
}

// A ports reply cut short is read whole from its blob.
func TestPortsTruncated(t *testing.T) {
	s := newScript()
	s.api["block.method"] = func(in []byte) (string, error) {
		switch {
		case bytes.Contains(in, []byte(`"ports"`)):
			return `{"status":"partial","truncated":true,"id":7,"ports":[{"port":80,"address":"::","protocol":"tcp","first_seen_at":"x"}],"processes":[]}`, nil
		case bytes.Contains(in, []byte(`"blob_read"`)):
			return `{"data":"{\"status\":\"partial\",\"ports\":[{\"port\":80,\"address\":\"::\",\"protocol\":\"tcp\",\"first_seen_at\":\"x\",\"pid\":4},{\"port\":81,\"address\":\"::\",\"protocol\":\"udp\",\"first_seen_at\":\"x\"},{\"port\":82,\"address\":\"0.0.0.0\",\"protocol\":\"tcp\",\"first_seen_at\":\"x\",\"pid\":4}],\"processes\":[{\"pid\":4,\"user_id\":0,\"name\":\"node\",\"script\":\"/w/node_modules/vite/bin/vite.js\"}]}","eof":true}`, nil
		}
		return "", fmt.Errorf("unexpected %s", in)
	}
	d := New(WithRunner(s))
	got, err := d.Ports(context.Background(), sid, blkA)
	if err != nil {
		t.Fatal(err)
	}
	want := []driver.ListenPort{{Port: 80, Address: "::", PID: 4, Process: "vite"}, {Port: 82, Address: "0.0.0.0", PID: 4, Process: "vite"}}
	if got.Status != "partial" || !slices.Equal(got.Ports, want) {
		t.Fatalf("ports = %+v", got)
	}
}

// What an error quotes of an argument or an answer is cut between
// characters, not inside one.
func TestCutsWholeCharacters(t *testing.T) {
	arg := strings.Repeat("x", 119) + strings.Repeat("é", 10) // an é over bytes 119 and 120
	got := redact([]string{"short", arg})
	if got[0] != "short" || got[1] != strings.Repeat("x", 119)+"…" {
		t.Errorf("redact = %q", got)
	}
	out := strings.Repeat("y", 198) + strings.Repeat("界", 10) // a 界 over bytes 198 to 200
	if got := clip([]byte(out)); got != strings.Repeat("y", 198)+"…" {
		t.Errorf("clip = %q", got)
	}
	for _, s := range []string{got[1], clip([]byte(out))} {
		if !utf8.ValidString(s) {
			t.Errorf("cut inside a character: %q", s)
		}
	}
	if got := clip([]byte(strings.Repeat("é", 100))); got != strings.Repeat("é", 100) {
		t.Errorf("200 bytes were cut: %q", got)
	}
}
