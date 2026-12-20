package rexattach

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// fakeVT is a Rex terminal's VT output as Rex serves it: one reply of at
// most maxReply bytes, reads that may come back short and never end inside
// a character, and a read from inside one starting with U+FFFD.
type fakeVT struct {
	out          string
	short        int // the most a read returns (0: maxReply)
	formats      int
	reads, bytes int
}

func (f *fakeVT) src() vtSource {
	return vtSource{
		format: func(_ context.Context, maxBytes int) (string, int, int, error) {
			f.formats++
			if len(f.out) <= maxBytes {
				return f.out, 0, len(f.out), nil
			}
			return f.out[:charEnd(f.out, maxBytes)], 7, len(f.out), nil
		},
		read: func(_ context.Context, id, off, maxBytes int) (string, error) {
			if id != 7 {
				return "", fmt.Errorf("not_found: result %d", id)
			}
			f.reads++
			n := maxBytes
			if f.short > 0 {
				n = min(n, f.short)
			}
			lead := ""
			for off < len(f.out) && !utf8.RuneStart(f.out[off]) {
				lead, off = "\uFFFD", off+1
			}
			d := lead + f.out[off:charEnd(f.out, min(len(f.out), off+n))]
			f.bytes += len(d)
			return d, nil
		},
	}
}

// charEnd is n, or less so that s[:n] doesn't end inside a character.
func charEnd(s string, n int) int {
	for n < len(s) && n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

const testSettings = "\x1b]4;1;rgb:ff/00/00\x1b\\\x1b[?2004h\x1b[3g\x1b[9G\x1bH\x1b[H"

// testVT is VT output as Rex writes it: settings, then n lines (styled,
// with multibyte characters), then the cursor and style.
func testVT(n int) string {
	var b strings.Builder
	b.WriteString(testSettings)
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "\x1b[0m\x1b[1m\x1b[38;5;%dmé€😀 line %d\x1b[0m plain\r\n", i%8, i)
	}
	b.WriteString("\x1b[0m$ \x1b[5;10H\x1b[0m")
	return b.String()
}

func TestScreenVTSmallIsWhole(t *testing.T) {
	f := &fakeVT{out: testVT(300)}
	got, err := screenVT(context.Background(), f.src(), History+40)
	if err != nil || got != f.out {
		t.Fatalf("err %v; got %d bytes, want the whole %d", err, len(got), len(f.out))
	}
	if f.formats != 1 || f.reads != 0 {
		t.Errorf("%d formats, %d reads: want one format", f.formats, f.reads)
	}
}

func TestScreenVTLongKeepsTheEnd(t *testing.T) {
	const keep = History + 40
	for _, c := range []struct{ n, short int }{
		{200000, 0}, {200000, 300 << 10}, {200000, 4093}, // read back from the end
		{40000, 0}, {25000, 4093}, // back to the first reply
	} {
		n, short := c.n, c.short
		t.Run(fmt.Sprint(n, " lines, short=", short), func(t *testing.T) {
			f := &fakeVT{out: testVT(n), short: short}
			got, err := screenVT(context.Background(), f.src(), keep)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(got, testSettings+"\x1b[0m\x1b]8;;\x1b\\") {
				t.Errorf("doesn't start with the settings: %q", got[:80])
			}
			body := got[len(testSettings):]
			if c := strings.Count(body, "\r\n"); c != keep {
				t.Errorf("%d lines, want %d", c, keep)
			}
			first := fmt.Sprintf("\x1b[0m\x1b[1m\x1b[38;5;%dmé€😀 line %d\x1b", (n-keep+1)%8, n-keep+1)
			if !strings.Contains(body, "\x1b]8;;\x1b\\"+first) {
				t.Errorf("the first line kept isn't line %d whole: %q", n-keep+1, body[:120])
			}
			if !strings.HasSuffix(got, f.out[len(f.out)-2000:]) {
				t.Error("the end isn't Rex's end")
			}
			if strings.Contains(got, "\uFFFD") || !utf8.ValidString(got) {
				t.Error("a character was broken")
			}
			if f.bytes > 4*len(got)+4*maxReply { // it read back from the end, not all of it
				t.Errorf("read %d bytes for %d", f.bytes, len(got))
			}
		})
	}
}

func TestScreenVTJustOverOneReply(t *testing.T) {
	// Longer than one reply, fewer lines than kept: all of it, in parts.
	f := &fakeVT{out: testVT(1)}
	f.out = testSettings + strings.Repeat("\x1b[0m"+strings.Repeat("é", 400)+"\r\n", 1500) + "$ "
	got, err := screenVT(context.Background(), f.src(), History)
	if err != nil || got != f.out {
		t.Fatalf("err %v; got %d bytes, want the whole %d", err, len(got), len(f.out))
	}
}

func TestVTSettings(t *testing.T) {
	for in, want := range map[string]string{
		testSettings + "\x1b[0mtext":      testSettings,
		testSettings + "\x1b]8;;u\x1b\\a": testSettings,
		testSettings + "\r\nblank first":  testSettings,
		"plain":                           "",
		"\x1b(B\x1b7\x1b]2;title\x07x":    "\x1b(B\x1b7\x1b]2;title\x07",
		"\x1b[1;2":                        "", // cut off
	} {
		if got := vtSettings(in); got != want {
			t.Errorf("vtSettings(%q) = %q, want %q", in, got, want)
		}
	}
}
