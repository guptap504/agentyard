package rexattach

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"
)

func TestDecodeKey(t *testing.T) {
	for in, want := range map[string]string{
		"n": "n", "N": "N", "1": "1", "?": "?", "\t": "tab", " ": "space", "\r": "enter",
		"\x1b": "esc", "\x1b[A": "up", "\x1bOB": "down", "\x1b[C": "right", "\x1b[D": "left", "\x1b[Z": "shift+tab",
		"\x1d": "ctrl+]", "\x1c": "ctrl+\\", "\x03": "ctrl+c",
		// kitty: plain, shifted (with and without alternate keys), ctrl, functional
		"\x1b[110u": "n", "\x1b[110;2u": "N", "\x1b[47:63;2u": "?", "\x1b[47;2u": "?", "\x1b[49;2u": "!",
		"\x1b[93;5u": "ctrl+]", "\x1b[92;5u": "ctrl+\\", "\x1b[9u": "tab", "\x1b[27u": "esc", "\x1b[57399u": "",
		"\x1bn": "", // alt+n: not ours
		"é":     "é",
	} {
		k, n := decodeKey([]byte(in))
		if k.name != want || n != len(in) || k.release {
			t.Errorf("decodeKey(%q) = %+v, %d; want %q, %d", in, k, n, want, len(in))
		}
	}
	if k, n := decodeKey([]byte("\x1b[110;1:3u")); !k.release || n != 10 {
		t.Errorf("a kitty release: %+v %d", k, n)
	}
	for _, partial := range []string{"\x1b[", "\x1b[11", "\x1bO", "\xc3"} {
		if _, n := decodeKey([]byte(partial)); n != 0 {
			t.Errorf("decodeKey(%q) took %d bytes of a partial key", partial, n)
		}
	}
}

// chunks is a reader that hands out one string per Read.
type chunks struct{ parts []string }

func (c *chunks) Read(p []byte) (int, error) {
	if len(c.parts) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.parts[0])
	c.parts = c.parts[1:]
	return n, nil
}

func runInput(t *testing.T, parts ...string) (Result, string, string) {
	t.Helper()
	detach, _ := ParseDetachKey(`ctrl-\`)
	prefix, _ := ParseDetachKey("ctrl-]")
	var typed, out bytes.Buffer
	a := &attacher{o: Options{
		Detach: detach, Prefix: prefix, Title: "T", PrefixTitle: "P",
		Bind: map[string]string{"n": "next-window", "j": "next-agent", "g": "pick"},
		In:   &chunks{parts}, Out: &out,
	}}
	a.sent = func(b []byte) { typed.Write(b) }
	e := a.inputLoop(context.Background())
	if e.err != nil {
		t.Fatal(e.err)
	}
	return e.res, typed.String(), out.String()
}

func TestPrefixKeys(t *testing.T) {
	res, typed, title := runInput(t, "ls\r", "\x1dn")
	if res.Action != "next-window" || typed != "ls\r" || !strings.Contains(title, "\x1b]2;P\x07") {
		t.Errorf("prefix n: %+v, typed %q, titles %q", res, typed, title)
	}
	// split across reads, kitty-encoded, with the prefix's release between
	res, typed, _ = runInput(t, "a\x1b[93;5u", "\x1b[93;5:3u", "\x1b[106u")
	if res.Action != "next-agent" || typed != "a" {
		t.Errorf("kitty prefix j: %+v, typed %q", res, typed)
	}
	// the prefix twice types it; an unbound key or esc cancels; then more typing
	res, typed, title = runInput(t, "\x1d\x1d", "x\x1dz", "y\x1d\x1b", "q\x1c")
	if !res.Detached || typed != "\x1dxyq" || !strings.HasSuffix(title, "\x1b]2;T\x07") {
		t.Errorf("literal prefix and cancels: %+v, typed %q, titles %q", res, typed, title)
	}
	// the detach key after the prefix detaches
	if res, _, _ := runInput(t, "\x1d\x1c"); !res.Detached {
		t.Errorf("prefix then ctrl-\\: %+v", res)
	}
	// no prefix set: ctrl-] is typed
	detach, _ := ParseDetachKey(`ctrl-\`)
	var typedNo bytes.Buffer
	a := &attacher{o: Options{Detach: detach, In: &chunks{[]string{"\x1dn\x1c"}}, Out: io.Discard}}
	a.sent = func(b []byte) { typedNo.Write(b) }
	if e := a.inputLoop(context.Background()); !e.res.Detached || typedNo.String() != "\x1dn" {
		t.Errorf("no prefix: %+v, typed %q", e.res, typedNo.String())
	}
}

func TestNoDetach(t *testing.T) {
	// no detach key: ctrl-\ (legacy and kitty), NUL and everything else is typed
	in := "a\x1c\x00\x1b[92;5ub"
	var typed bytes.Buffer
	a := &attacher{o: Options{NoDetach: true, In: &chunks{[]string{in}}, Out: io.Discard}}
	a.sent = func(b []byte) { typed.Write(b) }
	e := a.inputLoop(context.Background())
	if e.err != nil || typed.String() != in || e.res.Reason != "input closed" {
		t.Errorf("no detach: %+v %v, typed %q", e.res, e.err, typed.String())
	}
}
