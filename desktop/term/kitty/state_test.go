package kitty

import (
	"context"
	"fmt"
	"io"
	"net"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/desktop/term"
	"github.com/guptap504/agentyard/internal/rexattach"
)

// TestRexState: a program sets everything a terminal keeps, and a terminal
// attached afterwards, as after a lost connection, has it: what keys, the
// mouse and a paste send, the title, the picture.
func TestRexState(t *testing.T) {
	s := startRexServer(t)
	for _, alt := range []bool{false, true} {
		t.Run(map[bool]string{false: "main screen", true: "alternate screen"}[alt], func(t *testing.T) {
			h := &H{t: t, path: "rex", rex: s.session(t)}
			h.openRex()
			defer h.close()
			h.calibrate()
			if alt {
				h.Send("\x1b[?1049h")
			}
			h.Send("\x1b]4;1;rgb:12/34/56\x1b\\\x1b[2J\x1b[H\x1b[31mpalette \x1b]8;;https://example.com/\x1b\\link\x1b]8;;\x1b\\ \x1b[1;3;4;38;5;200mstyled\x1b[0m \x1b[48;2;40;80;120mblock\x1b[0m" +
				"\x1b[?1h\x1b[?2004h\x1b[?1002h\x1b[?1006h\x1b[?1004h\x1b[>1u\x1b[4 q\x1b[3;9r\x1b[6;4H")
			before := h.did()
			im := h.Shot()
			h.Reattach()
			h.img = nil
			after := h.did()
			if before != after {
				t.Errorf("keys, mouse and paste sent %q, after an attach %q", before, after)
			}
			for _, want := range []string{"\x1b[O", "\x1b[200~x\x1b[201~", "\x1b[<0;3;4M", "\x1b[13;2u"} {
				if !strings.Contains(before, want) {
					t.Errorf("%q isn't in %q: the check sees nothing", want, before)
				}
			}
			if now := h.Shot(); string(now.Pix) != string(im.Pix) {
				savePNG("state-before", im)
				savePNG("state-after", now)
				t.Error("the picture isn't the same")
			}
			h.Send("\x1b[9;1Hq\r\n") // scrolls the region's lines only
			if !strings.Contains(h.term.(*term.Terminal).Text(), "palette link styled block") {
				t.Error("the scroll region is lost")
			}
		})
	}
}

// did is what the program gets of a few keys, a click, a paste and the
// focus.
func (h *H) did() string {
	h.Raw()
	n := len(h.programIn())
	tm := h.term.(*term.Terminal)
	h.tt.Key(0, ui.KeyUp)
	h.tt.Key(0, ui.KeyEscape)
	h.tt.Key(ui.Ctrl, ui.KeyA)
	h.tt.Key(ui.Shift, ui.KeyEnter)
	p := ui.Point{X: float32(h.ox) + 2.5*float32(h.cw), Y: float32(h.oy) + 3.5*float32(h.ch)}
	h.tt.Press(p, 0)
	h.tt.Release(p)
	tm.Paste("x")
	h.tt.SetFocused(false)
	h.tt.Frame()
	h.tt.SetFocused(true)
	h.tt.Frame()
	time.Sleep(200 * time.Millisecond)
	out := string(h.programIn()[n:])
	h.programTake(len(h.programIn()))
	return out
}

// TestRexCopies: what a program may do with the clipboard through Rex.
func TestRexCopies(t *testing.T) {
	s := startRexServer(t)
	h := &H{t: t, path: "rex", rex: s.session(t)}
	h.openRex()
	defer h.close()
	h.Send("\x1b]52;c;aGVsbG8=\x07")
	h.tt.Frame()
	if got := h.tt.Clipboard(); got != "hello" {
		t.Errorf("OSC 52 copied %q", got)
	}
	h.Raw()
	h.tt.SetClipboard("secret")
	h.Send("\x1b]52;c;?\x07\x1b]5522;type=read;dGV4dC9wbGFpbg==\x1b\\\x1b[?5522h\x1b[?5522$p")
	if got := h.Raw(); strings.Contains(got, "secret") || strings.Contains(got, "c2VjcmV0") {
		t.Errorf("a program read the clipboard: %q", got)
	} else {
		t.Logf("answers: %q", got)
	}
}

// TestRexTakesTwo: two terminals on one window; the one last shown sizes it.
func TestRexTakesTwo(t *testing.T) {
	s := startRexServer(t)
	h := &H{t: t, path: "rex", rex: s.session(t)}
	h.openRex()
	defer h.close()
	other, err := term.New(term.Options{Dark: true, Target: func(context.Context) (term.Target, error) {
		return term.Target{Addr: h.rex.s.addr, Session: h.rex.label}, nil
	}, Attach: func(ctx context.Context, o rexattach.Options) (rexattach.Result, error) {
		return rexattach.Attach(ctx, o)
	}})
	if err != nil {
		t.Fatal(err)
	}
	shown := ui.NewSignal(true)
	tt := ui.NewTester(func() { shown = ui.NewSignal(true); ui.Show(shown, func() { other.View() }) }, 300, 200)
	defer tt.Close()
	defer other.Close()
	size := func(want string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); ; {
			tt.Frame()
			h.Raw()
			h.Send("\x1b[18t")
			got := h.Raw()
			if strings.Contains(got, want) {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("the program's screen is %q, want %q", got, want)
			}
		}
	}
	mine := fmt.Sprintf("\x1b[8;%d;%dt", h.wire.rows, h.wire.cols)
	size("\x1b[8;11;") // the smaller one, shown last
	shown.Set(false)
	size(mine)
	if other.State() != term.Live {
		t.Fatalf("the other is %v", other.State())
	}
	h.Send("both see this")
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(other.Text(), "both see this") {
		t.Errorf("a hidden terminal has %q", other.Text())
	}
}

// TestRexReconnects: the connection to Rex breaks; the terminal comes back
// by itself with what it missed, its scrollback and its image.
func TestRexReconnects(t *testing.T) {
	s := startRexServer(t)
	if runtime.GOOS == "windows" {
		t.Skip("the proxy is of Unix sockets")
	}
	sock := filepath.Join(s.dir, "p.sock")
	direct := *s
	var mu sync.Mutex
	var conns []net.Conn
	listen := func() net.Listener {
		ln, err := net.Listen("unix", sock)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				d, err := net.Dial("unix", strings.TrimPrefix(direct.addr, "unix://"))
				if err != nil {
					c.Close()
					return
				}
				mu.Lock()
				conns = append(conns, c, d)
				mu.Unlock()
				go func() { io.Copy(c, d); c.Close() }()
				go func() { io.Copy(d, c); d.Close() }()
			}
		}()
		return ln
	}
	ln := listen()
	s.addr = "unix://" + sock
	h := &H{t: t, path: "rex", rex: direct.session(t)}
	h.rex.s = s
	h.openRex()
	defer func() { h.rex.s = &direct; h.close() }()
	h.calibrate()
	h.Send(strings.Repeat("old\r\n", 100) + h.put(1, 2, 1, 2, 1, red, ""))
	h.mustBox(red, 2, 1, 2, 1, "before")
	ln.Close()
	mu.Lock()
	for _, c := range conns {
		c.Close()
	}
	mu.Unlock()
	tm := h.term.(*term.Terminal)
	state := func(want term.State) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); tm.State() != want; time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("state %v, want %v", tm.State(), want)
			}
			h.tt.Frame()
		}
	}
	state(term.Retrying)
	h.rex.program([]byte("\x1b[8;1Hmissed"))
	time.Sleep(600 * time.Millisecond)
	defer listen().Close()
	state(term.Live)
	h.settle()
	h.img = nil
	h.mustBox(red, 2, 1, 2, 1, "after")
	if s := tm.Text(); !strings.Contains(s, "missed") || strings.Count(s, "old") != 99 {
		t.Errorf("after: %q", s)
	}
}
