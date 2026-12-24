package rexattach

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeRex is a Rex server of one block, "b1" of session "s1": enough of
// both protocols for an attach. Each stream begins with the next of starts
// (the last again once they ran out), then sends what more gives it.
type fakeRex struct {
	addr   string
	mu     sync.Mutex
	starts []string
	opened int
	calls  []string // the block methods called
	more   chan any // a []byte to send, or a websocket.StatusCode to close with
}

const fakeSnap = "GHOSTSNP\x01\x00the snapshot"

func startFakeRex(t *testing.T, starts ...string) *fakeRex {
	t.Helper()
	f := &fakeRex{starts: starts, more: make(chan any, 8)}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/control", f.control)
	mux.HandleFunc("/api/data", f.data)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	f.addr = strings.TrimPrefix(srv.URL, "http://")
	return f
}

func (f *fakeRex) control(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{controlProtocol}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	ctx := r.Context()
	c.Read(ctx) // hello
	c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","protocol":"`+controlProtocol+`"}`))
	for {
		_, b, err := c.Read(ctx)
		if err != nil {
			return
		}
		var e envelope
		json.Unmarshal(b, &e)
		f.mu.Lock()
		f.calls = append(f.calls, e.Method)
		f.mu.Unlock()
		p := `{}`
		switch e.Method {
		case "data.connect":
			p = `{"ticket":"` + base64.RawURLEncoding.EncodeToString(make([]byte, 16)) + `"}`
		case "com.superlogical.terminal.format":
			p = `{"content":"\u001b[?1049hpainted as VT"}`
		}
		out, _ := json.Marshal(envelope{Type: "response", ID: e.ID, Payload: json.RawMessage(p)})
		c.Write(ctx, websocket.MessageText, out)
	}
}

func (f *fakeRex) data(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{terminalProtocol}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.Read(r.Context()) // the ticket
	ctx := c.CloseRead(context.Background())
	welcome := make([]byte, 32)
	welcome[0] = 0x81
	binary.LittleEndian.PutUint64(welcome[24:], testNonce)
	c.Write(ctx, websocket.MessageBinary, welcome)
	f.mu.Lock()
	start := f.starts[min(f.opened, len(f.starts)-1)]
	f.opened++
	f.mu.Unlock()
	for b := []byte(start); len(b) > 0; { // in pieces, as it may come
		n := min(7, len(b))
		c.Write(ctx, websocket.MessageBinary, b[:n])
		b = b[n:]
	}
	for {
		select {
		case m := <-f.more:
			if code, ok := m.(websocket.StatusCode); ok {
				c.Close(code, "")
				return
			}
			c.Write(ctx, websocket.MessageBinary, m.([]byte))
		case <-ctx.Done():
			return
		}
	}
}

func (f *fakeRex) called(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, m := range f.calls {
		if m == method {
			n++
		}
	}
	return n
}

// attachFake attaches to f and returns the terminal's events in order:
// what was written, snap(…), size(…).
func attachFake(t *testing.T, f *fakeRex, snapshot func(n int, b []byte) (bool, error), mods ...func(*Options)) (*screen, chan Result) {
	t.Helper()
	scr := &screen{}
	in, inW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	o := Options{Addr: f.addr, SessionID: "s1", Block: "b1", NoDetach: true, Replace: true, In: in, Out: scr}
	if snapshot != nil {
		n := 0
		o.Snapshot = func(b []byte) (bool, error) {
			n++
			alt, err := snapshot(n, b)
			if err == nil {
				fmt.Fprintf(scr, "snap(%q)", b)
			}
			return alt, err
		}
		o.Resize = func(c, r int) { fmt.Fprintf(scr, "size(%d,%d)", c, r) }
	}
	for _, mod := range mods {
		mod(&o)
	}
	go func() {
		res, _ := Attach(ctx, o)
		done <- res
	}()
	t.Cleanup(func() { cancel(); inW.Close() })
	return scr, done
}

func sized(c, r int) string { return msg(fmt.Sprintf(`{"type":"resize","cols":%d,"rows":%d}`, c, r)) }

// The snapshot comes whole and alone, after the size it was taken at, and
// no screen is asked for as VT; sizes come in order with the output.
func TestSnapshotOption(t *testing.T) {
	f := startFakeRex(t, fakeSnap+sized(80, 24)+"held")
	scr, done := attachFake(t, f, func(int, []byte) (bool, error) { return true, nil })
	scr.wait(t, "held")
	f.more <- []byte("before" + sized(90, 30) + "after")
	f.more <- []byte(msg(`{"type":"child_exited","exit_code":3}`))
	select {
	case res := <-done:
		if !strings.Contains(res.Reason, "code 3") || !res.Closed {
			t.Errorf("ended with %+v", res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the attach didn't end")
	}
	got := scr.String()
	want := "size(80,24)" + fmt.Sprintf("snap(%q)", fakeSnap) + "heldbeforesize(90,30)after"
	if !strings.HasPrefix(got, want) {
		t.Errorf("got  %q\nwant %q…", got, want)
	}
	if !strings.HasSuffix(got, "\x1b[?1049l\r\n") {
		t.Errorf("the end didn't leave the alternate screen the snapshot said: %q", got)
	}
	if n := f.called("com.superlogical.terminal.format"); n != 0 {
		t.Errorf("the screen was asked for as VT %d times", n)
	}
}

// Keep: the end of the attach writes nothing.
func TestKeep(t *testing.T) {
	f := startFakeRex(t, fakeSnap+sized(80, 24)+"held")
	scr, done := attachFake(t, f, nil, func(o *Options) { o.Keep = true })
	scr.wait(t, "held")
	f.more <- websocket.StatusNormalClosure
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the attach didn't end")
	}
	if got := scr.String(); !strings.HasSuffix(got, "held") {
		t.Errorf("written at the end: %q", got)
	}
}

// Unheld: the block is left to whoever holds it until Own says so.
func TestUnheld(t *testing.T) {
	f := startFakeRex(t, fakeSnap+sized(80, 24)+"held")
	own := make(chan bool, 1)
	scr, _ := attachFake(t, f, nil, func(o *Options) {
		o.Unheld, o.Own = true, own
		o.Size = func() (int, int, error) { return 100, 30, nil }
	})
	scr.wait(t, "held")
	for _, m := range []string{"session.own_block", "com.superlogical.terminal.resize", "com.superlogical.terminal.set_theme"} {
		if f.called(m) != 0 {
			t.Errorf("%s was called", m)
		}
	}
	own <- true
	for deadline := time.Now().Add(5 * time.Second); f.called("com.superlogical.terminal.resize") == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("taken, the block didn't get the size")
		}
	}
}

// A snapshot the terminal can't take is painted as VT, that stream only.
func TestSnapshotRefusedPaintsVT(t *testing.T) {
	f := startFakeRex(t, fakeSnap+sized(80, 24)+"one", fakeSnap+sized(81, 25)+"two")
	scr, _ := attachFake(t, f, func(n int, _ []byte) (bool, error) {
		if n == 1 {
			return false, errors.New("another format")
		}
		return false, nil
	})
	scr.wait(t, "one")
	if got := scr.String(); !strings.Contains(got, "painted as VTone") || strings.Contains(got, "snap(") {
		t.Errorf("not painted as VT: %q", got)
	}
	f.more <- websocket.StatusCode(1013) // the stream starts over
	scr.wait(t, "two")
	if _, after, _ := strings.Cut(scr.String(), "one"); after != "size(81,25)"+fmt.Sprintf("snap(%q)", fakeSnap)+"two" {
		t.Errorf("after the restart: %q", after)
	}
}

// Without Snapshot the attach is the CLI's: the snapshot is skipped, and
// Rex's messages never show.
func TestNoSnapshotOption(t *testing.T) {
	f := startFakeRex(t, fakeSnap+sized(80, 24)+"held")
	scr, _ := attachFake(t, f, nil)
	scr.wait(t, "held")
	f.more <- []byte("before" + sized(90, 30) + "after")
	scr.wait(t, "after")
	if got, want := scr.String(), "\x1b[?1049h\x1b[H\x1b[2J\x1b[H\x1b[?1049hpainted as VTheldbeforeafter"; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

// Rex's own snapshot, its size and its bytes.
func TestITSnapshot(t *testing.T) {
	r := startRex(t)
	r.run("new", "sn", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", "echo hello; read x; echo got-$x; sleep 60")
	time.Sleep(300 * time.Millisecond)
	var mu sync.Mutex
	var snap []byte
	var sizes []string
	s := attachTo(t, r, "sn", func(o *Options) {
		o.NoDetach, o.Title = true, ""
		o.Snapshot = func(b []byte) (bool, error) {
			mu.Lock()
			defer mu.Unlock()
			snap = bytes.Clone(b)
			return false, nil
		}
		o.Resize = func(c, r int) {
			mu.Lock()
			defer mu.Unlock()
			sizes = append(sizes, fmt.Sprintf("%dx%d", c, r))
		}
	})
	s.type_(t, "it\n")
	s.scr.wait(t, "got-it")
	s.setSize(91, 27)
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		mu.Lock()
		done := len(sizes) > 1
		mu.Unlock()
		if done {
			break
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !bytes.HasPrefix(snap, []byte("GHOSTSNP")) || bytes.Contains(snap, []byte("\x1b_rex1;")) {
		t.Errorf("a snapshot of %d bytes: %.40q", len(snap), snap)
	}
	if got := strings.Join(sizes, " "); got != "100x30 91x27" {
		t.Errorf("sizes %q", got)
	}
	if got := s.scr.String(); strings.Contains(got, "hello") || strings.Contains(got, "rex1;") {
		t.Errorf("written beside the snapshot: %q", got)
	}
}

// With Snapshot and Resize too, what's written names no file: not in the
// bytes held with the snapshot, nor in a command cut by a resize. A stream
// that starts over in a refused command's payload shows from its start.
func TestSnapshotNamesNoFile(t *testing.T) {
	f := startFakeRex(t,
		fakeSnap+sized(80, 24)+"a\x1b_Gt=f,i=1;L3g=\x1b\\b",
		fakeSnap+sized(80, 24)+"again")
	scr, _ := attachFake(t, f, func(int, []byte) (bool, error) { return false, nil })
	scr.wait(t, "b")
	f.more <- []byte("c\x1b_Ga=T,t=" + sized(90, 30) + "t;L3g=\x1b\\d\x1b_Gt=d,i=2;AAAA\x1b\\e\x1b_Gt=s;L3g")
	scr.wait(t, "AAAA\x1b\\e")
	f.more <- websocket.StatusCode(1013)
	scr.wait(t, "again")
	got := scr.String()
	for _, bad := range []string{"L3g", "t=f", "t=t", "t=s"} {
		if strings.Contains(got, bad) {
			t.Errorf("wrote %q: %q", bad, got)
		}
	}
	for _, want := range []string{"a\x1b\\b", "c", "size(90,30)", "d\x1b_Gt=d,i=2;AAAA\x1b\\e", "again"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %q", want, got)
		}
	}
}
