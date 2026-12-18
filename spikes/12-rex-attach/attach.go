package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"golang.org/x/term"
)

// apcFilter takes Rex's own messages (ESC _ rex1;<nonce>;<json> ESC \) out of
// the terminal stream and passes every other byte through, across chunk
// boundaries. An APC a program printed (other nonce, kitty graphics) passes.
type apcFilter struct {
	marker []byte
	pend   []byte
}

func newAPCFilter(nonce uint64) *apcFilter {
	return &apcFilter{marker: []byte("\x1b_rex1;" + strconv.FormatUint(nonce, 10) + ";")}
}

var st = []byte("\x1b\\")

func (f *apcFilter) feed(b []byte) (out []byte, msgs [][]byte) {
	buf := append(f.pend, b...)
	f.pend = nil
	for {
		i := bytes.Index(buf, f.marker)
		if i < 0 {
			k := partialSuffix(buf, f.marker)
			out = append(out, buf[:len(buf)-k]...)
			f.pend = append([]byte(nil), buf[len(buf)-k:]...)
			return
		}
		out = append(out, buf[:i]...)
		rest := buf[i+len(f.marker):]
		j := bytes.Index(rest, st)
		if j < 0 {
			f.pend = append([]byte(nil), buf[i:]...)
			return
		}
		msgs = append(msgs, append([]byte(nil), rest[:j]...))
		buf = rest[j+len(st):]
	}
}

// partialSuffix is the length of the longest proper prefix of m that b ends with.
func partialSuffix(b, m []byte) int {
	for k := min(len(m)-1, len(b)); k > 0; k-- {
		if bytes.HasSuffix(b, m[:k]) {
			return k
		}
	}
	return 0
}

// detachRe matches Ctrl-\ as kitty sends it with the kitty keyboard protocol
// on (CSI 92 ; 5 u, with optional alternate keys and press/repeat event type).
var detachRe = regexp.MustCompile(`\x1b\[92(?::\d*)*;5(?::[12])?(?:;[\d:]*)?u`)

// Terminal modes a program may have left on; turned off at detach.
const resetModes = "\x1b[<99u" + // pop kitty keyboard flags
	"\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1006l" + // mouse
	"\x1b[?2004l\x1b[?1004l" + // bracketed paste, focus events
	"\x1b[?25h\x1b[0m\x1b[>4;0m" // cursor, style, modifyOtherKeys

// altScreen tracks whether the program's output left the alternate screen
// on, so detach leaves it only then (?1049l also restores a saved cursor).
type altScreen struct{ on bool }

func (a *altScreen) see(b []byte) {
	h := max(bytes.LastIndex(b, []byte("\x1b[?1049h")), bytes.LastIndex(b, []byte("\x1b[?1047h")), bytes.LastIndex(b, []byte("\x1b[?47h")))
	l := max(bytes.LastIndex(b, []byte("\x1b[?1049l")), bytes.LastIndex(b, []byte("\x1b[?1047l")), bytes.LastIndex(b, []byte("\x1b[?47l")))
	if h > l {
		a.on = true
	} else if l > h {
		a.on = false
	}
}

func attach(ctx context.Context, sock string, ct *Control, sid, bid, detach string) error {
	in, out := int(os.Stdin.Fd()), os.Stdout
	if !term.IsTerminal(in) {
		return fmt.Errorf("stdin is not a terminal")
	}
	t0 := time.Now()
	// 1. Own the block and give it this terminal's size.
	if err := ct.Call(ctx, "session.own_block", map[string]any{"session_id": sid, "block_ids": []string{bid}, "mode": "take"}, nil); err != nil {
		return err
	}
	defer ct.Call(context.Background(), "session.disown_block", map[string]any{"session_id": sid, "block_ids": []string{bid}}, nil)
	resize := func() {
		if w, h, err := term.GetSize(int(out.Fd())); err == nil {
			ct.BlockCall(ctx, "com.superlogical.terminal.resize", sid, bid, map[string]int{"columns": w, "rows": h}, nil)
		}
	}
	resize()

	// 2. Open the stream and skip the Ghostty snapshot: it ends where the
	// first nonce-marked message (a resize) begins.
	s, err := OpenStream(ctx, sock, ct, sid, bid)
	if err != nil {
		return err
	}
	defer s.Close()
	f := newAPCFilter(s.Nonce)
	var pre, held []byte // pre: snapshot bytes so far; held: stream after it
	for {
		b, err := s.Read(ctx)
		if err != nil {
			return fmt.Errorf("stream before snapshot end: %w", err)
		}
		pre = append(pre, b...)
		if i := bytes.Index(pre, f.marker); i >= 0 {
			if j := bytes.Index(pre[i:], st); j >= 0 {
				held = append([]byte(nil), pre[i+j+len(st):]...)
				break
			}
		}
	}
	tSnap := time.Since(t0)

	// 3. Paint the current screen (VT with every extra), then the held bytes.
	var fm struct {
		Content string `json:"content"`
	}
	if err := ct.BlockCall(ctx, "com.superlogical.terminal.format", sid, bid, map[string]any{
		"format": "vt", "extra_charsets": true, "extra_cursor": true, "extra_hyperlink": true,
		"extra_keyboard": true, "extra_kitty_keyboard": true, "extra_modes": true, "extra_palette": true,
		"extra_protection": true, "extra_scrolling_region": true, "extra_style": true, "extra_tabstops": true,
	}, &fm); err != nil {
		return err
	}
	old, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	restored := false
	var alt altScreen
	restore := func(msg string) {
		if restored {
			return
		}
		restored = true
		out.WriteString(resetModes)
		if alt.on {
			out.WriteString("\x1b[?1049l")
		}
		term.Restore(in, old)
		fmt.Fprintf(out, "\r\n[p12: %s]\r\n", msg)
	}
	defer restore("detached")
	// Push what's on screen into the scrollback instead of erasing it.
	if _, h, err := term.GetSize(int(out.Fd())); err == nil {
		out.WriteString(fmt.Sprintf("\x1b[%d;1H", h) + strings.Repeat("\n", h) + "\x1b[H")
	}
	out.WriteString(fm.Content)
	alt.see([]byte(fm.Content))
	o, _ := f.feed(held)
	alt.see(o)
	out.Write(o)
	tPaint := time.Since(t0)
	if os.Getenv("P12_TIMING") != "" {
		fmt.Fprintf(os.Stderr, "\x1b]2;p12 snapshot %v paint %v (%d bytes vt)\x07", tSnap, tPaint, len(fm.Content))
	}

	// 4. Stream → stdout; stdin → terminal.write; SIGWINCH → resize.
	done := make(chan string, 3)
	go func() {
		for {
			b, err := s.Read(ctx)
			if err != nil {
				if code, reason, ok := CloseStatus(err); ok {
					done <- fmt.Sprintf("stream closed %d %s", code, reason)
				} else {
					done <- "stream: " + err.Error()
				}
				return
			}
			o, msgs := f.feed(b)
			alt.see(o) // racy read in restore is fine for a spike
			out.Write(o)
			for _, m := range msgs {
				var mm struct {
					Type     string `json:"type"`
					ExitCode int    `json:"exit_code"`
				}
				json.Unmarshal(m, &mm)
				if mm.Type == "child_exited" {
					done <- fmt.Sprintf("program exited %d", mm.ExitCode)
				}
			}
		}
	}()
	go func() {
		buf := make([]byte, 64<<10)
		var carry []byte
		for {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				done <- "stdin: " + err.Error()
				return
			}
			b := append(carry, buf[:n]...)
			carry = nil
			if i := bytes.IndexByte(b, 0x1c); i >= 0 {
				b = b[:i]
				sendInput(ctx, ct, sid, bid, b)
				done <- "detached"
				return
			}
			if loc := detachRe.FindIndex(b); loc != nil {
				sendInput(ctx, ct, sid, bid, b[:loc[0]])
				done <- "detached"
				return
			}
			// don't split a UTF-8 character across writes
			k := len(b)
			for k > 0 && k > len(b)-utf8.UTFMax && !utf8.RuneStart(b[k-1]) {
				k--
			}
			if k > 0 && !utf8.FullRune(b[k-1:]) {
				carry = append(carry, b[k-1:]...)
				b = b[:k-1]
			}
			sendInput(ctx, ct, sid, bid, b)
		}
	}()
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	for {
		select {
		case <-winch:
			resize()
		case msg := <-done:
			restore(msg)
			return nil
		}
	}
}

func sendInput(ctx context.Context, ct *Control, sid, bid string, b []byte) {
	if len(b) == 0 {
		return
	}
	ct.BlockCall(ctx, "com.superlogical.terminal.write", sid, bid, map[string]string{"data": string(b)}, nil)
}
