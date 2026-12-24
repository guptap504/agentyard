package rexattach

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// These need a real Rex: AGENTYARD_IT=1 go test ./internal/rexattach

type itRex struct {
	t    *testing.T
	addr string
}

func startRex(t *testing.T) *itRex {
	t.Helper()
	if os.Getenv("AGENTYARD_IT") != "1" {
		t.Skip("integration test: set AGENTYARD_IT=1 (needs rex)")
	}
	if _, err := exec.LookPath("rex"); err != nil {
		t.Skip("no rex on PATH")
	}
	dir, err := os.MkdirTemp("", "smtest-a-") // a unix socket path stays short
	if err != nil {
		t.Fatal(err)
	}
	r := &itRex{t: t, addr: "unix://" + filepath.Join(dir, "rx.sock")}
	os.WriteFile(filepath.Join(dir, "init.lua"), []byte("-- test server\n"), 0o600)
	log, _ := os.Create(filepath.Join(dir, "server.log"))
	cmd := exec.Command("rex", "server", "run", "--listen", r.addr, "--state-dir", filepath.Join(dir, "state"), "--config", filepath.Join(dir, "init.lua"))
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		cmd.Wait()
		log.Close()
		os.RemoveAll(dir)
	})
	for deadline := time.Now().Add(10 * time.Second); ; {
		if _, err := r.try("api", "call", "server.status"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("rex server didn't start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	return r
}

func (r *itRex) try(args ...string) (string, error) {
	out, err := exec.Command("rex", append([]string{"-S", r.addr, "--autostart=false"}, args...)...).CombinedOutput()
	return string(out), err
}

func (r *itRex) run(args ...string) string {
	r.t.Helper()
	out, err := r.try(args...)
	if err != nil {
		r.t.Fatalf("rex %v: %v\n%s", args, err, out)
	}
	return out
}

// owner is the owner of the session's first block ("" = none).
func (r *itRex) owner(session string) string {
	var v struct {
		Windows []struct {
			Layers []struct {
				Blocks []struct {
					Owner string `json:"owner"`
				} `json:"blocks"`
			} `json:"layers"`
		} `json:"windows"`
	}
	json.Unmarshal([]byte(r.run("api", "call", "-s", session, "session.view")), &v)
	return v.Windows[0].Layers[0].Blocks[0].Owner
}

// screen is the user's terminal: everything attach wrote.
type screen struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *screen) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(b)
}

func (s *screen) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func (s *screen) wait(t *testing.T, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(30 * time.Millisecond) {
		if strings.Contains(s.String(), want) {
			return
		}
	}
	t.Fatalf("never saw %q; screen:\n%q", want, s.String())
}

type session struct {
	in      *io.PipeWriter
	scr     *screen
	resized chan struct{}
	size    func() (int, int, error)
	setSize func(w, h int)
	done    chan Result
	err     error
}

func attachTo(t *testing.T, r *itRex, label string, mod func(*Options)) *session {
	t.Helper()
	pr, pw := io.Pipe()
	s := &session{in: pw, scr: &screen{}, resized: make(chan struct{}, 1), done: make(chan Result, 1)}
	var mu sync.Mutex
	w, h := 100, 30
	s.size = func() (int, int, error) { mu.Lock(); defer mu.Unlock(); return w, h, nil }
	s.setSize = func(nw, nh int) { mu.Lock(); w, h = nw, nh; mu.Unlock(); s.resized <- struct{}{} }
	o := Options{Addr: r.addr, Session: label, Version: "test", In: pr, Out: s.scr, Size: s.size, Resized: s.resized, Title: "agentyard: " + label}
	if mod != nil {
		mod(&o)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	go func() {
		res, err := Attach(ctx, o)
		s.err = err
		s.done <- res
	}()
	return s
}

func (s *session) type_(t *testing.T, text string) {
	t.Helper()
	if _, err := s.in.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
}

func (s *session) result(t *testing.T) Result {
	t.Helper()
	select {
	case res := <-s.done:
		if s.err != nil {
			t.Fatalf("attach: %v", s.err)
		}
		return res
	case <-time.After(15 * time.Second):
		t.Fatal("attach didn't end")
	}
	return Result{}
}

func TestITAttachShell(t *testing.T) {
	r := startRex(t)
	r.run("new", "sh", "--shell", "none", "--keep-open", "--", "/bin/sh", "-i")
	r.run("send", "-s", "sh", `PS1='sh$ '; printf '\033[1;32mgreen\033[0m before\n'`)
	r.run("send-key", "-s", "sh", "enter")
	time.Sleep(300 * time.Millisecond)

	s := attachTo(t, r, "sh", nil)
	s.scr.wait(t, "before")                   // the first paint has the screen
	s.scr.wait(t, "\x1b]2;agentyard: sh\x07") // and our title
	s.type_(t, "stty size; echo hi-$((6*7))\n")
	s.scr.wait(t, "30 100") // the block took our size
	s.scr.wait(t, "hi-42")
	if o := r.owner("sh"); o == "" {
		t.Error("attached, but the block has no owner")
	}
	if cl := r.run("api", "call", "-s", "sh", "session.list_clients"); !strings.Contains(cl, `"name":"`+ClientName+`"`) {
		t.Errorf("no %q client: %s", ClientName, cl)
	}

	s.setSize(120, 40) // SIGWINCH
	time.Sleep(200 * time.Millisecond)
	s.type_(t, "stty size\n")
	s.scr.wait(t, "40 120")

	s.type_(t, "echo é-ünïcode\n")
	s.scr.wait(t, "é-ünïcode")

	s.type_(t, "\x1c") // ctrl-\ detaches
	res := s.result(t)
	if !res.Detached {
		t.Fatalf("result %+v", res)
	}
	if o := r.owner("sh"); o != "" {
		t.Errorf("detached, but the block is still owned by %s", o)
	}
	if !strings.HasSuffix(s.scr.String(), "\x1b[23;0t\r\n") || !strings.Contains(s.scr.String(), ResetModes) {
		t.Errorf("terminal not restored: tail %q", tail(s.scr.String()))
	}
	// the program keeps running
	r.run("send", "-s", "sh", "echo still-here")
	r.run("send-key", "-s", "sh", "enter")
	time.Sleep(300 * time.Millisecond)
	if !strings.Contains(r.run("capture", "-s", "sh"), "still-here") {
		t.Error("the shell didn't survive the detach")
	}
}

func tail(s string) string { return s[max(0, len(s)-120):] }

func TestITAttachExit(t *testing.T) {
	r := startRex(t)
	r.run("new", "ex", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", "echo waiting; read x; exit 3")
	s := attachTo(t, r, "ex", nil)
	s.scr.wait(t, "waiting")
	s.type_(t, "go\n")
	if res := s.result(t); res.Detached || !strings.Contains(res.Reason, "code 3") {
		t.Fatalf("result %+v, want the program's exit (code 3)", res)
	}
}

func TestITAttachResume(t *testing.T) {
	r := startRex(t)
	r.run("new", "rs", "--shell", "none", "--keep-open", "--", "/bin/sh", "-i")
	time.Sleep(200 * time.Millisecond)
	var at *attacher
	testHookPainted = func(a *attacher) { a.s.c.CloseNow(); at = a } // the connection drops, no close frame
	t.Cleanup(func() { testHookPainted = nil })
	s := attachTo(t, r, "rs", nil)
	s.type_(t, "echo after-$((1+1))-drop\n")
	s.scr.wait(t, "after-2-drop")
	if n := strings.Count(s.scr.String(), "after-$((1+1))-drop"); n != 1 {
		t.Errorf("the echoed command shows %d times, want 1 (no gap, no repeat)", n)
	}
	if n := strings.Count(s.scr.String(), "after-2-drop"); n != 1 {
		t.Errorf("the output shows %d times, want 1", n)
	}
	s.type_(t, "\x1c")
	if res := s.result(t); !res.Detached {
		t.Fatalf("result %+v", res)
	}
	if at == nil || at.resumes != 1 || at.reopens != 0 {
		t.Fatalf("want one RESUME and no repaint; got %+v", at)
	}
}

func TestITAttachReadOnly(t *testing.T) {
	r := startRex(t)
	r.run("new", "ro", "--shell", "none", "--keep-open", "--", "/bin/sh", "-i")
	time.Sleep(200 * time.Millisecond)
	s := attachTo(t, r, "ro", func(o *Options) { o.ReadOnly = true })
	time.Sleep(500 * time.Millisecond)
	if o := r.owner("ro"); o != "" {
		t.Errorf("read-only took the block (owner %s)", o)
	}
	s.type_(t, "echo typed-$((2*3))\n")
	r.run("send", "-s", "ro", "echo other-$((3*3))") // someone else types: we see it
	r.run("send-key", "-s", "ro", "enter")
	s.scr.wait(t, "other-9")
	s.type_(t, "\x1c")
	if res := s.result(t); !res.Detached {
		t.Fatalf("result %+v", res)
	}
	if strings.Contains(r.run("capture", "-s", "ro"), "typed-6") {
		t.Error("read-only typed into the block")
	}
}

// With the kitty keyboard protocol on, kitty sends ctrl-\ as CSI 92;5u.
func TestITAttachKittyDetach(t *testing.T) {
	r := startRex(t)
	script := filepath.Join(t.TempDir(), "keys.py")
	os.WriteFile(script, []byte(`import os, tty
tty.setraw(0)
os.write(1, b"\x1b[>1u" + b"kitty-ready\r\n")
while True:
    b = os.read(0, 64)
    os.write(1, (repr(b) + "\r\n").encode())
`), 0o600)
	r.run("new", "kk", "--shell", "none", "--keep-open", "--", "python3", "-I", script)
	s := attachTo(t, r, "kk", nil)
	s.scr.wait(t, "kitty-ready")
	if !strings.Contains(s.scr.String(), "\x1b[>1u") && !strings.Contains(s.scr.String(), "\x1b[=1;1u") {
		t.Logf("note: the paint didn't carry the kitty flags as >1u or =1;1u: %q", tail(s.scr.String()))
	}
	s.type_(t, "\x1b[13;2u") // shift-enter, as kitty sends it, reaches the program as is
	s.scr.wait(t, `b'\x1b[13;2u'`)
	s.type_(t, "\x1b[92;5u")
	if res := s.result(t); !res.Detached {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(s.scr.String(), "\x1b[<99u") {
		t.Error("detach didn't pop the kitty keyboard flags")
	}
}

// Look lists the windows and reads the end of one, attaching to nothing;
// a bound key after the prefix ends an attach with its action.
func TestITLookAndPrefix(t *testing.T) {
	r := startRex(t)
	r.run("new", "lk", "--window", "agent", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", "for i in $(seq 1 400); do echo line-$i; done; sleep 600")
	r.run("window", "new", "-s", "lk", "shell", "--shell", "none", "--keep-open", "--", "/bin/sh", "-i")
	time.Sleep(500 * time.Millisecond)
	ctx := context.Background()
	p, err := Look(ctx, LookOptions{Addr: r.addr, Session: "lk", Window: "agent", Lines: 5})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Windows) != 2 || p.Windows[0].Label != "agent" || p.Windows[1].Label != "shell" || p.Windows[0].Block == "" {
		t.Fatalf("windows %+v", p.Windows)
	}
	if len(p.Lines) != 5 || p.Lines[4] != "line-400" {
		t.Fatalf("lines %q", p.Lines)
	}
	if cl := r.run("api", "call", "-s", "lk", "session.list_clients"); strings.Contains(cl, LookName) {
		t.Errorf("Look stayed attached: %s", cl)
	}

	prefix, _ := ParseDetachKey("ctrl-]")
	s := attachTo(t, r, "lk", func(o *Options) {
		o.Window, o.Prefix, o.Bind, o.PrefixTitle, o.Clear = p.Windows[1].ID, prefix, map[string]string{"n": "next-window"}, "waiting", true
	})
	s.type_(t, "echo shell-$((2+2))\n")
	s.scr.wait(t, "shell-4")
	s.type_(t, "\x1dn")
	res := s.result(t)
	if res.Action != "next-window" || res.Detached {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(s.scr.String(), "\x1b]2;waiting\x07") || !strings.Contains(s.scr.String(), "\x1b[2J") {
		t.Errorf("no prefix title or no clear: %q", tail(s.scr.String()))
	}
}

// blockOf is the ID of the session's first block.
func (r *itRex) blockOf(session string) string {
	var v struct {
		Blocks []struct {
			ID string `json:"block_id"`
		} `json:"blocks"`
	}
	json.Unmarshal([]byte(r.run("block", "ls", "-s", session, "--json")), &v)
	return v.Blocks[0].ID
}

// A history over Rex's 1 MiB reply still attaches, with its end; a small
// one paints exactly what one format call gives.
func TestITAttachLongHistory(t *testing.T) {
	r := startRex(t)
	r.run("new", "big", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", `seq 1 200000 | sed 's/^/line /'; echo end-of-it; sleep 600`)
	r.run("new", "small", "--shell", "none", "--keep-open", "--", "/bin/sh", "-c", `printf '\033[1;31mred\033[0m é😀 small\n'; sleep 600`)
	for deadline := time.Now().Add(20 * time.Second); !strings.Contains(r.run("capture", "-s", "big"), "end-of-it"); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the output never finished")
		}
	}

	s := attachTo(t, r, "big", func(o *Options) { o.ReadOnly, o.Replace = true, true })
	s.scr.wait(t, "end-of-it")
	got := s.scr.String()
	if !strings.Contains(got, "line 200000\r\n") || strings.Contains(got, "line 1\r\n") || strings.Contains(got, "line 180000\r\n") {
		t.Errorf("painted the wrong lines: %d bytes", len(got))
	}
	if n := strings.Count(got, "\r\nline "); n < History || n > History+30 {
		t.Errorf("painted %d lines, want about %d", n, History+30)
	}
	if !strings.Contains(got, "\x1b[?1049l\x1b[H\x1b[2J\x1b[3J") {
		t.Error("Replace didn't clear the scrollback first")
	}

	ctx := context.Background()
	ct, err := dialControl(ctx, mustAddr(t, r.addr), ClientName, "test")
	if err != nil {
		t.Fatal(err)
	}
	defer ct.close()
	ct.call(ctx, "session.attach", map[string]any{"session_id": r.sessionID("small")}, nil)
	b := r.blockOf("small")
	var whole struct {
		Content string `json:"content"`
	}
	if err := ct.blockCall(ctx, "com.superlogical.terminal.format", r.sessionID("small"), b, map[string]any{
		"format": "vt", "extra_charsets": true, "extra_cursor": true, "extra_hyperlink": true,
		"extra_keyboard": true, "extra_kitty_keyboard": true, "extra_modes": true, "extra_palette": true,
		"extra_protection": true, "extra_scrolling_region": true, "extra_style": true, "extra_tabstops": true,
	}, &whole); err != nil {
		t.Fatal(err)
	}
	vt, err := screenVT(ctx, blockVT(ct, r.sessionID("small"), b), History)
	if err != nil || vt != whole.Content || !strings.Contains(vt, "small") {
		t.Errorf("a small window's paint changed (err %v): %d bytes, was %d", err, len(vt), len(whole.Content))
	}
}

func mustAddr(t *testing.T, addr string) endpoint {
	t.Helper()
	ep, err := parseAddr(addr)
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

// sessionID is the session's Rex ID.
func (r *itRex) sessionID(label string) string {
	var v struct {
		Sessions []struct {
			ID    string `json:"session_id"`
			Label string `json:"label"`
		} `json:"sessions"`
	}
	json.Unmarshal([]byte(r.run("ls", "--json")), &v)
	for _, s := range v.Sessions {
		if s.Label == label {
			return s.ID
		}
	}
	r.t.Fatalf("no session %q", label)
	return ""
}

// With Options.Theme, Rex answers a program's color queries itself, from
// the attach's colors and before its answer to DA1 (where bat and the
// like stop waiting). It still passes the queries on to the user's
// terminal, which mustn't answer them again: its answers would reach the
// program as typed input (gui's terminal widget stays quiet).
func TestITAttachTheme(t *testing.T) {
	r := startRex(t)
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to ask for colors in raw mode")
	}
	probe := `import os, sys, termios, tty, select, time
fd = 0
print("ready", flush=True)
sys.stdin.readline()
old = termios.tcgetattr(fd); tty.setraw(fd)
os.write(1, b"\x1b]11;?\x1b\\\x1b]10;?\x1b\\\x1b]4;1;?\x1b\\\x1b[c")
got, t0 = b"", time.time()
while b"c" not in got.split(b"\x1b[?")[-1] and time.time() - t0 < 3:
    if select.select([fd], [], [], 0.1)[0]:
        got += os.read(fd, 4096)
termios.tcsetattr(fd, termios.TCSADRAIN, old)
print("got " + got.hex() + " end", flush=True)
time.sleep(30)
`
	r.run("new", "th", "--shell", "none", "--", py, "-c", probe)
	s := attachTo(t, r, "th", func(o *Options) {
		o.Theme = &Theme{Background: "#0b0b0e", Foreground: "#d8dae0", Cursor: "#e6e6e6", Scheme: "dark", Palette: []string{"1=#f2777a"}}
	})
	s.scr.wait(t, "ready")
	s.type_(t, "go\r")
	s.scr.wait(t, " end")
	scr := s.scr.String()
	hexed := scr[strings.Index(scr, "got ")+4 : strings.Index(scr, " end")]
	raw, err := hex.DecodeString(hexed)
	if err != nil {
		t.Fatal(err)
	}
	got := string(raw)
	da := strings.Index(got, "\x1b[?")
	for _, want := range []string{"\x1b]11;rgb:0b0b/0b0b/0e0e", "\x1b]10;rgb:d8d8/dada/e0e0", "\x1b]4;1;rgb:f2f2/7777/7a7a"} {
		if i := strings.Index(got, want); i < 0 || da < i {
			t.Errorf("answer %q missing or after DA1's in %q", want, got)
		}
	}
}

// With Options.Retheme, new colors reach Rex mid-attach (the app switching
// light and dark): a program that asks again gets the new ones.
func TestITAttachRetheme(t *testing.T) {
	r := startRex(t)
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3 to ask for colors in raw mode")
	}
	probe := `import os, sys, termios, tty, select, time
fd = 0
for n in range(2):
    print("ready%d" % n, flush=True)
    sys.stdin.readline()
    old = termios.tcgetattr(fd); tty.setraw(fd)
    os.write(1, b"\x1b]11;?\x1b\\\x1b[c")
    got, t0 = b"", time.time()
    while b"c" not in got.split(b"\x1b[?")[-1] and time.time() - t0 < 3:
        if select.select([fd], [], [], 0.1)[0]:
            got += os.read(fd, 4096)
    termios.tcsetattr(fd, termios.TCSADRAIN, old)
    print("got%d %s end%d" % (n, got.hex(), n), flush=True)
time.sleep(30)
`
	r.run("new", "rt", "--shell", "none", "--", py, "-c", probe)
	re := make(chan *Theme, 1)
	s := attachTo(t, r, "rt", func(o *Options) {
		o.Theme = &Theme{Background: "#0b0b0e", Foreground: "#d8dae0", Cursor: "#e6e6e6", Scheme: "dark"}
		o.Retheme = re
	})
	answer := func(n int) string {
		scr := s.scr.String()
		i, j := strings.Index(scr, fmt.Sprintf("got%d ", n)), strings.Index(scr, fmt.Sprintf(" end%d", n))
		raw, err := hex.DecodeString(scr[i+5 : j])
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	s.scr.wait(t, "ready0")
	s.type_(t, "go\r")
	s.scr.wait(t, " end0")
	if got := answer(0); !strings.Contains(got, "\x1b]11;rgb:0b0b/0b0b/0e0e") {
		t.Fatalf("first answer %q: want the dark background", got)
	}
	re <- &Theme{Background: "#ffffff", Foreground: "#24292f", Cursor: "#24292f", Scheme: "light"}
	s.scr.wait(t, "ready1")
	// The attach's loop takes the colors and gives them to Rex (one call):
	// once it has taken them, give that call a moment before asking.
	for deadline := time.Now().Add(5 * time.Second); len(re) > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the attach never took the new colors")
		}
	}
	time.Sleep(300 * time.Millisecond)
	s.type_(t, "go\r")
	s.scr.wait(t, " end1")
	if got := answer(1); !strings.Contains(got, "\x1b]11;rgb:ffff/ffff/ffff") {
		t.Errorf("answer after the change %q: want the light background", got)
	}
}
