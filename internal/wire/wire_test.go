package wire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// oneByte returns one byte per Read, the worst case for partial reads.
type oneByte struct{ r io.Reader }

func (o oneByte) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return o.r.Read(p[:1])
}

// chunked returns the given chunks one per Read, so lines split anywhere.
type chunked struct{ chunks []string }

func (c *chunked) Read(p []byte) (int, error) {
	if len(c.chunks) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.chunks[0])
	c.chunks[0] = c.chunks[0][n:]
	if c.chunks[0] == "" {
		c.chunks = c.chunks[1:]
	}
	return n, nil
}

func readAll(t *testing.T, r *Reader) (msgs []*Message, errs []error) {
	t.Helper()
	for {
		m, err := r.Next()
		if errors.Is(err, io.EOF) {
			return
		}
		var le *LineError
		if errors.As(err, &le) {
			errs = append(errs, err)
			continue
		}
		if err != nil {
			errs = append(errs, err)
			return
		}
		msgs = append(msgs, m)
	}
}

const (
	hello = `{"jsonrpc":"2.0","id":1,"method":"hello","params":{"proto":1,"role":"hook"}}`
	hook  = `{"jsonrpc":"2.0","id":2,"method":"hook","params":{"event":"Stop","input":{"background_tasks":[]}}}`
	note  = `{"jsonrpc":"2.0","method":"cancel","params":{"id":7}}`
)

func TestReaderPartialReads(t *testing.T) {
	stream := hello + "\n" + hook + "\n" + note + "\n"
	cases := map[string]io.Reader{
		"one byte at a time": oneByte{strings.NewReader(stream)},
		"split mid-line":     &chunked{chunks: []string{hello[:10], hello[10:] + "\n" + hook[:40], hook[40:], "\n", note + "\n"}},
		"split at newline":   &chunked{chunks: []string{hello, "\n", hook + "\n" + note, "\n"}},
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			msgs, errs := readAll(t, NewReader(src))
			if len(errs) != 0 {
				t.Fatalf("errors: %v", errs)
			}
			var got []string
			for _, m := range msgs {
				got = append(got, m.Method)
			}
			if want := []string{"hello", "hook", "cancel"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("methods = %v, want %v", got, want)
			}
		})
	}
}

func TestReaderBlankLinesAndCRLF(t *testing.T) {
	r := NewReader(strings.NewReader("\n  \r\n" + hello + "\r\n\n" + note + "\n"))
	msgs, errs := readAll(t, r)
	if len(errs) != 0 || len(msgs) != 2 {
		t.Fatalf("msgs=%d errs=%v", len(msgs), errs)
	}
}

func TestReaderOversizedLineResyncs(t *testing.T) {
	big := `{"jsonrpc":"2.0","method":"hook","params":{"input":"` + strings.Repeat("x", 5000) + `"}}`
	for _, src := range []io.Reader{
		strings.NewReader(hello + "\n" + big + "\n" + note + "\n"),
		oneByte{strings.NewReader(hello + "\n" + big + "\n" + note + "\n")},
	} {
		r := NewReaderSize(src, 1024)
		m, err := r.Next()
		if err != nil || m.Method != "hello" {
			t.Fatalf("first: %v %v", m, err)
		}
		_, err = r.Next()
		var le *LineError
		if !errors.Is(err, ErrLineTooLong) || !errors.As(err, &le) || le.Line != 2 {
			t.Fatalf("second: err=%v, want ErrLineTooLong on line 2", err)
		}
		m, err = r.Next()
		if err != nil || m.Method != "cancel" {
			t.Fatalf("after oversized line: %v %v", m, err)
		}
		if _, err := r.Next(); err != io.EOF {
			t.Fatalf("end: %v", err)
		}
	}
}

func TestReaderLimitIsExact(t *testing.T) {
	line := note // exactly len(note) bytes
	r := NewReaderSize(strings.NewReader(line+"\n"), len(line))
	if _, err := r.Next(); err != nil {
		t.Fatalf("line of exactly max bytes: %v", err)
	}
	r = NewReaderSize(strings.NewReader(line+"\n"), len(line)-1)
	if _, err := r.Next(); !errors.Is(err, ErrLineTooLong) {
		t.Fatalf("line of max+1 bytes: %v", err)
	}
}

func TestReaderBadLinesAreRecoverable(t *testing.T) {
	cases := []struct {
		name, line string
		code       int
		id         string
	}{
		{"invalid json", `{"jsonrpc":"2.0","id":1,"method":`, CodeParseError, ""},
		{"not an object", `[1,2,3]`, CodeParseError, ""},
		{"missing jsonrpc", `{"id":4,"method":"hook"}`, CodeInvalidRequest, "4"},
		{"wrong version", `{"jsonrpc":"1.0","id":"a","method":"hook"}`, CodeInvalidRequest, `"a"`},
		{"method and result", `{"jsonrpc":"2.0","id":5,"method":"hook","result":{}}`, CodeInvalidRequest, "5"},
		{"empty message", `{"jsonrpc":"2.0","id":6}`, CodeInvalidRequest, "6"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := NewReader(strings.NewReader(hello + "\n" + c.line + "\n" + note + "\n"))
			if _, err := r.Next(); err != nil {
				t.Fatal(err)
			}
			_, err := r.Next()
			var le *LineError
			var we *Error
			if !errors.As(err, &le) || !errors.As(err, &we) {
				t.Fatalf("err = %v, want *LineError wrapping *Error", err)
			}
			if we.Code != c.code || le.Line != 2 || string(le.ID) != c.id {
				t.Fatalf("code=%d line=%d id=%s, want %d 2 %s", we.Code, le.Line, le.ID, c.code, c.id)
			}
			m, err := r.Next()
			if err != nil || m.Method != "cancel" {
				t.Fatalf("next line after a bad one: %v %v", m, err)
			}
		})
	}
}

func TestReaderEOF(t *testing.T) {
	r := NewReader(strings.NewReader(hello + "\n" + note)) // no trailing newline
	if m, err := r.Next(); err != nil || m.Method != "hello" {
		t.Fatalf("first: %v %v", m, err)
	}
	if _, err := r.Next(); err != io.ErrUnexpectedEOF {
		t.Fatalf("partial last line: err = %v, want io.ErrUnexpectedEOF", err)
	}
	if _, err := NewReader(strings.NewReader("")).Next(); err != io.EOF {
		t.Fatalf("empty stream: %v", err)
	}
	if _, err := NewReader(strings.NewReader(hello + "\n")).Next(); err != nil {
		t.Fatal(err)
	}
}

func TestReaderReadError(t *testing.T) {
	boom := errors.New("boom")
	r := NewReader(io.MultiReader(strings.NewReader(hello[:5]), errReader{boom}))
	if _, err := r.Next(); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func TestMessageKinds(t *testing.T) {
	cases := []struct {
		line             string
		req, notif, resp bool
	}{
		{hello, true, false, false},
		{note, false, true, false},
		{`{"jsonrpc":"2.0","id":null,"method":"hook"}`, false, true, false},
		{`{"jsonrpc":"2.0","id":1,"result":{}}`, false, false, true},
		{`{"jsonrpc":"2.0","id":1,"result":null}`, false, false, true},
		{`{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"x"}}`, false, false, true},
	}
	for _, c := range cases {
		m, err := NewReader(strings.NewReader(c.line + "\n")).Next()
		if err != nil {
			t.Fatalf("%s: %v", c.line, err)
		}
		if m.IsRequest() != c.req || m.IsNotification() != c.notif || m.IsResponse() != c.resp {
			t.Errorf("%s: req=%v notif=%v resp=%v", c.line, m.IsRequest(), m.IsNotification(), m.IsResponse())
		}
	}
}

func TestWriterNoRawNewlines(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	m, err := NewRequest(1, MethodSendTask, map[string]string{"message": "line one\nline two\r\n\x1b[200~"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Send(m); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("want exactly one trailing newline, got %q", out)
	}
	got, err := NewReader(&buf).Next()
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]string
	if err := got.DecodeParams(&p); err != nil || p["message"] != "line one\nline two\r\n\x1b[200~" {
		t.Fatalf("round trip: %q %v", p["message"], err)
	}
}

// countingWriter records each Write call separately.
type countingWriter struct {
	mu     sync.Mutex
	writes [][]byte
}

func (c *countingWriter) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, append([]byte(nil), p...))
	return len(p), nil
}

func TestWriterConcurrentIntactLines(t *testing.T) {
	cw := &countingWriter{}
	w := NewWriter(cw)
	const n = 200
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			m, _ := NewNotification(MethodProgress, ProgressParams{ID: json.RawMessage(fmt.Sprint(i)), Progress: float64(i), Message: strings.Repeat("p", i*10)})
			if err := w.Send(m); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if len(cw.writes) != n {
		t.Fatalf("%d writes, want %d (one per message)", len(cw.writes), n)
	}
	var all bytes.Buffer
	for _, b := range cw.writes {
		all.Write(b)
	}
	msgs, errs := readAll(t, NewReader(&all))
	if len(errs) != 0 || len(msgs) != n {
		t.Fatalf("msgs=%d errs=%v", len(msgs), errs)
	}
	seen := map[float64]bool{}
	for _, m := range msgs {
		var p ProgressParams
		if err := m.DecodeParams(&p); err != nil {
			t.Fatal(err)
		}
		if len(p.Message) != int(p.Progress)*10 {
			t.Fatalf("message %v corrupted", p.Progress)
		}
		seen[p.Progress] = true
	}
	if len(seen) != n {
		t.Fatalf("saw %d distinct messages", len(seen))
	}
}

func TestRoundTripParams(t *testing.T) {
	cases := []struct {
		method string
		params any
		into   any
	}{
		{MethodHello, &HelloParams{Proto: Proto, Role: RoleHook, AgentHint: "backend"}, &HelloParams{}},
		{MethodHook, &HookParams{AgentHint: "x", Event: "Stop", SentNs: 1797509872755071106, Input: json.RawMessage(`{"background_tasks":[]}`), Replayed: true}, &HookParams{}},
		{MethodProgress, &ProgressParams{ID: json.RawMessage(`7`), Progress: 30, Total: 1800, Message: "backend: working", TaskID: "t-1"}, &ProgressParams{}},
		{MethodCancel, &CancelParams{ID: json.RawMessage(`"abc"`)}, &CancelParams{}},
		{MethodPing, &PingParams{SentNs: 42}, &PingParams{}},
	}
	for _, c := range cases {
		t.Run(c.method, func(t *testing.T) {
			var buf bytes.Buffer
			m, err := NewRequest(9, c.method, c.params)
			if err != nil {
				t.Fatal(err)
			}
			if err := NewWriter(&buf).Send(m); err != nil {
				t.Fatal(err)
			}
			got, err := NewReader(&buf).Next()
			if err != nil {
				t.Fatal(err)
			}
			if got.Method != c.method || string(got.ID) != "9" {
				t.Fatalf("method=%s id=%s", got.Method, got.ID)
			}
			if err := got.DecodeParams(c.into); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.into, c.params) {
				t.Fatalf("got %+v, want %+v", c.into, c.params)
			}
		})
	}

	results := []struct{ v, into any }{
		{&HelloResult{Agent: "backend", Proto: Proto}, &HelloResult{}},
		{&HookResult{Stdout: "You are `backend`…"}, &HookResult{}},
		{&PingResult{Agent: "backend", HostRecvNs: 7}, &PingResult{}},
	}
	for _, c := range results {
		var buf bytes.Buffer
		m, err := NewResult(json.RawMessage(`3`), c.v)
		if err != nil {
			t.Fatal(err)
		}
		if err := NewWriter(&buf).Send(m); err != nil {
			t.Fatal(err)
		}
		got, err := NewReader(&buf).Next()
		if err != nil {
			t.Fatal(err)
		}
		if err := got.DecodeResult(c.into); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(c.into, c.v) {
			t.Fatalf("got %+v, want %+v", c.into, c.v)
		}
	}
}

func TestErrorResponses(t *testing.T) {
	var buf bytes.Buffer
	if err := NewWriter(&buf).Send(NewError(nil, &Error{Code: CodeParseError, Message: "bad"})); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"id":null`) {
		t.Fatalf("parse error response must carry id null: %s", buf.String())
	}
	m, err := NewReader(&buf).Next()
	if err != nil {
		t.Fatal(err)
	}
	var we *Error
	if err := m.DecodeResult(&struct{}{}); !errors.As(err, &we) || we.Code != CodeParseError {
		t.Fatalf("DecodeResult = %v", err)
	}

	// nil result is still a response
	r, _ := NewResult(json.RawMessage(`1`), nil)
	if !r.IsResponse() {
		t.Fatal("nil result must still be a response")
	}

	// bad params give InvalidParams
	bad := &Message{Method: MethodHook, Params: json.RawMessage(`{"event":5}`)}
	if err := bad.DecodeParams(&HookParams{}); !errors.As(err, &we) || we.Code != CodeInvalidParams {
		t.Fatalf("DecodeParams = %v", err)
	}
}
