package rexattach

import (
	"bytes"
	"strings"
	"testing"
)

const testNonce = 16884510659592646199

func msg(json string) string { return "\x1b_rex1;16884510659592646199;" + json + "\x1b\\" }

func TestFilterSplitsAcrossChunks(t *testing.T) {
	stream := "hello " + msg(`{"type":"resize","cols":80,"rows":24}`) + "world" +
		"\x1b_rex1;1;{\"type\":\"resize\"}\x1b\\" + // another nonce: the program printed it
		"\x1b_Gf=24;AAAA\x1b\\" + // kitty graphics: passes
		msg(`{"type":"child_exited","exit_code":3}`) + "!"
	want := "hello world\x1b_rex1;1;{\"type\":\"resize\"}\x1b\\\x1b_Gf=24;AAAA\x1b\\!"
	for size := 1; size <= len(stream); size++ {
		f := newMsgFilter(testNonce)
		var out bytes.Buffer
		var msgs []string
		for i := 0; i < len(stream); i += size {
			o, m := f.feed([]byte(stream[i:min(i+size, len(stream))]))
			out.Write(o)
			for _, x := range m {
				msgs = append(msgs, string(x.json))
			}
		}
		out.Write(f.pend)
		if out.String() != want {
			t.Fatalf("chunk %d: out %q, want %q", size, out.String(), want)
		}
		if len(msgs) != 2 || !strings.Contains(msgs[0], "resize") || !strings.Contains(msgs[1], "child_exited") {
			t.Fatalf("chunk %d: msgs %q", size, msgs)
		}
	}
}

func TestFilterGivesUpOnRunaway(t *testing.T) {
	f := newMsgFilter(testNonce)
	big := "\x1b_rex1;16884510659592646199;" + strings.Repeat("x", maxMsg+10)
	o, m := f.feed([]byte(big))
	if len(m) != 0 || string(o) != big || f.pend != nil {
		t.Fatalf("runaway message: out %d bytes, msgs %d, pend %d", len(o), len(m), len(f.pend))
	}
}

func TestSkipSnapshot(t *testing.T) {
	pre := "GHOSTSNP\x01\x00\x01\x00\x99\x03" + "\x1b_rex1;9" + // a look-alike with the wrong nonce
		msg(`{"type":"resize"}`) + "after"
	snap, first, rest, ok := splitSnapshot([]byte(pre), testNonce)
	if !ok || string(rest) != "after" || string(first) != `{"type":"resize"}` || !strings.HasSuffix(string(snap), "\x1b_rex1;9") {
		t.Fatalf("splitSnapshot = %q, %q, %q, %v", snap, first, rest, ok)
	}
	if _, _, _, ok := splitSnapshot([]byte("GHOSTSNP"+"\x1b_rex1;16884510659592646199;{\"ty"), testNonce); ok {
		t.Fatal("a message cut short ended the snapshot")
	}
}

func TestScreenModes(t *testing.T) {
	var m screenModes
	m.see([]byte("a\x1b[?1049hb"))
	if !m.alt {
		t.Fatal("1049h: want alt")
	}
	m.see([]byte("x"))
	if !m.alt {
		t.Fatal("unrelated bytes changed alt")
	}
	m.see([]byte("\x1b[?1049h..\x1b[?1049l"))
	if m.alt {
		t.Fatal("h then l: want main")
	}
	for in, want := range map[string]bool{
		"\x1b[?1049l\x1b[?47h": true, "\x1b[?1047h": true, "\x1b[?47h\x1b[?47l": false,
		"\x1b[?": false, "\x1b[?1049": false, "\x1b[?25h\x1b[?2026l\x1b[?10490h": false, "\x1b[?\x1b[?1049h": true,
	} {
		m = screenModes{}
		if m.see([]byte(in)); m.alt != want {
			t.Errorf("%q: alt %v", in, m.alt)
		}
	}
}

// Every output there is passes here.
func BenchmarkScreenModes(b *testing.B) {
	d := bytes.Repeat([]byte("\x1b[32mGet:\x1b[0m http://deb.debian.org/debian trixie/main arm64 libsomething\r\n"), 400)
	b.SetBytes(int64(len(d)))
	var m screenModes
	for b.Loop() {
		m.see(d)
	}
}

func TestDetachKey(t *testing.T) {
	k, err := ParseDetachKey(`ctrl-\`)
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]int{
		"abc\x1cdef":           3,
		"ab\x1b[92;5u":         2,  // kitty, disambiguate
		"\x1b[92;5:1u":         0,  // kitty, with event types: a press
		"\x1b[92;5:2u":         0,  // a repeat
		"\x1b[92;5:3u":         -1, // a release doesn't detach
		"\x1b[92::124;5u":      0,  // with alternate keys
		"x\x1b[92;6u":          -1, // ctrl-shift-\ isn't it
		"\x1b[93;5u":           -1, // ctrl-]
		"plain text, no chord": -1,
	} {
		if got := k.find([]byte(in)); got != want {
			t.Errorf("find(%q) = %d, want %d", in, got, want)
		}
	}
	k2, err := ParseDetachKey("^]")
	if err != nil || k2.Name != "ctrl-]" || k2.find([]byte("\x1d")) != 0 || k2.find([]byte("\x1b[93;5u")) != 0 {
		t.Fatalf("^]: %+v %v", k2, err)
	}
	if k3, err := ParseDetachKey("ctrl-q"); err != nil || k3.find([]byte("\x11")) != 0 || k3.find([]byte("\x1b[113;5u")) != 0 {
		t.Fatalf("ctrl-q: %v", err)
	}
	for _, bad := range []string{"alt-x", "ctrl-", "ctrl-ab", "ctrl-1", "x"} {
		if _, err := ParseDetachKey(bad); err == nil {
			t.Errorf("ParseDetachKey(%q): want an error", bad)
		}
	}
}

func TestSplitUTF8(t *testing.T) {
	e := []byte("é")    // c3 a9
	euro := []byte("€") // e2 82 ac
	for _, c := range []struct {
		in, whole, tail []byte
	}{
		{[]byte("abc"), []byte("abc"), nil},
		{append([]byte("a"), e[0]), []byte("a"), e[:1]},
		{append([]byte("a"), e...), append([]byte("a"), e...), nil},
		{append([]byte("a"), euro[:2]...), []byte("a"), euro[:2]},
		{[]byte{0x1b}, []byte{0x1b}, nil},
		{[]byte{0xff}, []byte{0xff}, nil}, // not UTF-8 at all: send as is
	} {
		w, tl := splitUTF8(c.in)
		if !bytes.Equal(w, c.whole) || !bytes.Equal(tl, c.tail) {
			t.Errorf("splitUTF8(% x) = % x | % x, want % x | % x", c.in, w, tl, c.whole, c.tail)
		}
	}
}

func TestParseAddr(t *testing.T) {
	for in, want := range map[string]endpoint{
		"unix:///Users/me/Library/Application%20Support/rex/server.sock": {unix: "/Users/me/Library/Application Support/rex/server.sock"},
		"/tmp/rx.sock":   {unix: "/tmp/rx.sock"},
		"devbox:7500":    {host: "devbox:7500"},
		"127.0.0.1:7500": {host: "127.0.0.1:7500"},
	} {
		got, err := parseAddr(in)
		if err != nil || got != want {
			t.Errorf("parseAddr(%q) = %+v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "devbox", "unix://"} {
		if _, err := parseAddr(bad); err == nil {
			t.Errorf("parseAddr(%q): want an error", bad)
		}
	}
}

func TestPickBlock(t *testing.T) {
	view := []byte(`{"view":{"active_window_id":"w2","windows":[
		{"window_id":"w1","label":"agent","focused_block_id":"b1"},
		{"window_id":"w2","label":"shell","focused_block_id":"b2"}]}}`)
	for w, want := range map[string]string{"": "b2", "agent": "b1", "w2": "b2"} {
		if got, err := pickBlock(view, w); err != nil || got != want {
			t.Errorf("pickBlock(%q) = %q, %v; want %q", w, got, err, want)
		}
	}
	if _, err := pickBlock(view, "nope"); err == nil || !strings.Contains(err.Error(), "agent") {
		t.Errorf("unknown window: %v", err)
	}
	// session.view's own shape (no "view" wrapper)
	if got, _ := pickBlock([]byte(`{"active_window_id":"w","windows":[{"window_id":"w","focused_block_id":"b"}]}`), ""); got != "b" {
		t.Errorf("top-level view: %q", got)
	}
}

// A stream that names files, as only an untrusted server's does (Rex sends
// a file's image as data), never has the user's terminal open them.
func TestStreamNamesNoFile(t *testing.T) {
	var out bytes.Buffer
	a := &attacher{o: Options{Out: &out}, f: newMsgFilter(7)}
	a.emit([]byte("a\x1b_Ga=T,i=1,"))
	a.emit([]byte("t=f;L3g=\x1b"))
	a.emit([]byte("\\b\x1b_Gi=2,s=1,v=1;AAAA\x1b\\c"))
	if got, want := out.String(), "a\x1b\\b\x1b_Gi=2,s=1,v=1;AAAA\x1b\\c"; got != want {
		t.Errorf("wrote %q, want %q", got, want)
	}
}
