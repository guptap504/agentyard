package ttyfilter

import (
	"bytes"
	"math/rand/v2"
	"strings"
	"testing"
)

const st = "\x1b\\"

func run(f *Filter, s string, size int) string {
	var out []byte
	for b := []byte(s); len(b) > 0; {
		n := min(size, len(b))
		out = f.Append(out, b[:n])
		b = b[n:]
	}
	return string(out)
}

// Everything else passes byte for byte, at any split.
func TestPasses(t *testing.T) {
	for _, s := range []string{
		"plain text\r\n\ttabs\x07\x08",
		"\x1b[38;2;1;2;3mred\x1b[0m\x1b[?1049h\x1b[2J\x1b[1:2:3m\x1b(B\x1b=\x1b7\x1b8\x1bM",
		"\x1b]0;title ßG\x07\x1b]8;;https://a.b/?q=1\x1b\\x\x1b]8;;\x1b\\\x1b]52;c;aGk=\x07",
		"ßG \u071f \u07dfG 🟟G 😀G \U0001f7df ퟿ 中文 \u201f",
		"\x1bP+q544e\x1b\\\x1bPq#0;2;0;0;0#0~~@@vv\x1b\\",
		"\x1b_rex1;12;{}\x1b\\\x1b_x;t=f\x1b\\\x1bXsos\x1b\\\x1b^pm\x1b\\",
		"\x1b_G;AAAA\x1b\\",
		"\x1b_Ga=T,f=24,s=1,v=1,i=5,q=2;AAAA\x1b\\",
		"\x1b_Ga=T,t=d,f=100,m=1,z=-5;AAAA\x1b\\\x1b_Gm=1;AAAA\x1b\\\x1b_Gm=0;AAAA\x1b\\",
		"\x1b_Ga=d,d=A\x1b\\\x1b_Ga=p,i=1,p=2,U=1,c=3,r=4\x1b\\",
		"\x1bPtmux;\x1b\x1b_Ga=q,i=1,s=1,v=1;AAAA\x1b\x1b\\\x1b\\after",
		"\x1b_Ga=T,f=24;AAAA\x18text \xff\xfe\xa0 binary",
	} {
		for size := 1; size < 9; size++ {
			if got := run(&Filter{Answer: true}, s, size); got != s {
				t.Errorf("size %d:\n got %q\nwant %q", size, got, s)
			}
		}
	}
}

func TestRefuses(t *testing.T) {
	q := func(ids string) string { return "\x1b_Ga=q,t=d,f=24,s=1,v=1," + ids + ";" + st }
	for _, c := range []struct{ name, in, want, quiet string }{
		{"file", "a\x1b_Ga=T,f=100,t=f,i=1;L3g=" + st + "b", "a" + q("i=1") + "b", "a" + st + "b"},
		{"temp file, quiet", "\x1b_Ga=q,t=t,i=1,p=3,q=2;L3g=" + st, q("i=1,p=3,q=2"), st},
		{"shared memory", "\x1b_Gt=s,i=4294967295;L3g=" + st, q("i=4294967295"), st},
		{"number", "\x1b_Gt=f,I=7;L3g=" + st, "\x1b_Ga=t,t=d,f=24,s=1,v=1,I=7;" + st, st},
		{"no id", "\x1b_Gt=f;L3g=" + st, st, st},
		{"no payload", "\x1b_Gt=f,i=1" + st, q("i=1"), st},
		{"chunks", "\x1b_Gt=f,i=1,m=1;L3" + st + "\x1b_Gm=1;g" + st + "\x1b_Gm=0;=" + st + "\x1b_Gm=0;AA" + st, q("i=1") + "\x1b_Gm=0;AA" + st, st + "\x1b_Gm=0;AA" + st},
		{"chunks left off", "\x1b_Gt=f,i=1,m=1;L3" + st + "\x1b_Ga=d" + st + "\x1b_Gm=0;AA" + st, q("i=1") + "\x1b_Ga=d" + st + "\x1b_Gm=0;AA" + st, st + "\x1b_Ga=d" + st + "\x1b_Gm=0;AA" + st},
		{"a later chunk names it", "\x1b_Gi=1,m=1;" + st + "\x1b_Gt=t,m=0;L3g=" + st, "\x1b_Gi=1,m=1;" + st + st, "\x1b_Gi=1,m=1;" + st + st},
		{"two media", "\x1b_Gt=d,t=f;L3g=" + st, st, st},
		{"two media, d last", "\x1b_Gt=f,t=d;L3g=" + st, st, st},
		{"medium as a number", "\x1b_Gt=102;L3g=" + st, st, st},
		{"trailing comma", "\x1b_Gt=f,;L3g=" + st, st, st},
		{"skipped bytes", "\x1b_\xc3G\xc3t=\xff" + "f;L3g=" + st, st, st},
		{"8-bit terminator", "\x1b_Gt=f;L3g=\x9cx", st + "x", st + "x"},
		{"cut by CAN", "\x1b_Gt=f;L3g=\x18x", st + "x", st + "x"},
		{"cut by a sequence", "\x1b_Gt=f;L3g=\x1b[mx", st + "\x1b[mx", st + "\x1b[mx"},
		{"cut by another", "\x1b_Gt=f;L3g=\x1b_Gt=s;L3g=" + st, st + st, st + st},
		{"controls inside", "\x1b\n\x7f\x1b_Gt=f;L3g=" + st, "\n\x1b" + st, "\n\x1b" + st},
		{"tmux", "\x1bPtmux;\x1b\x1b_Gt=f,i=1;L3g=\x1b\x1b\\" + st, "\x1bPtmux;\x1b\x1b_Ga=q,t=d,f=24,s=1,v=1,i=1;\x1b\x1b\\" + st, "\x1bPtmux;\x1b\x1b\\" + st},
		{"ESC and a high byte", "\x1b\xc3_Gt=f;L3g=" + st + "x", "\x1b\xc3\\x", "\x1b\xc3\\x"},
		{"8-bit APC in text", "\x9fGt=f;L3g=" + st, "\uFFFDGt=f;L3g=" + st, "\uFFFDGt=f;L3g=" + st},
		{"U+009F in text", "\u009fGt=f;" + st, "\xc2\uFFFDGt=f;" + st, "\xc2\uFFFDGt=f;" + st},
		{"8-bit APC after ESC", "\x1b\x9fGt=f;" + st, "\x1bGt=f;" + st, "\x1bGt=f;" + st},
		{"in a CSI", "\x1b[\xc3\x9fGt=f;" + st, "\x1b[\xc3Gt=f;" + st, "\x1b[\xc3Gt=f;" + st},
		{"in a DCS's header", "\x1bP1$\x9fGt=f;" + st, "\x1bP1$Gt=f;" + st, "\x1bP1$Gt=f;" + st},
		{"after an intermediate", "\x1b(\x9fGt=f;" + st, "\x1b(Gt=f;" + st, "\x1b(Gt=f;" + st},
		{"endless control data", "\x1b_G" + strings.Repeat("z=1,", 9000) + "t=f;L3g=" + st + "x", st + "x", st + "x"},
	} {
		for size := 1; size < 40; size++ {
			if got := run(&Filter{Answer: true}, c.in, size); got != c.want {
				t.Errorf("%s, size %d:\n got %q\nwant %q", c.name, size, got, c.want)
				break
			}
			if got := run(&Filter{}, c.in, size); got != c.quiet {
				t.Errorf("%s, no answer, size %d:\n got %q\nwant %q", c.name, size, got, c.quiet)
				break
			}
		}
	}
}

// Only an unfinished sequence is held back.
func TestNoDelay(t *testing.T) {
	for _, s := range []string{"a", "ß", "\xf0\x9f", "\x1b[", "\x1b[1", "\x1b]0;x", "\x1b_Ga=T;AA", "x\x1b7"} {
		if got := string((&Filter{}).Append(nil, []byte(s))); got != s {
			t.Errorf("%q came out as %q", s, got)
		}
	}
}

// opens is a terminal's own reading of b, as lenient as Rex's was seen to
// be, and more: the graphics commands in it that name a file. It takes
// 0x9f as an APC wherever utf8Text is false, or outside characters.
func opens(b []byte) (cmds []string) {
	const (
		text = iota
		escape
		header
		charset // ESC and an intermediate byte
		str
	)
	st, need := text, 0
	var apc []byte
	inAPC := false
	end := func() {
		if inAPC && len(apc) > 0 && apc[0] == 'G' {
			ctl, _, _ := bytes.Cut(apc[1:], []byte{';'})
			for kv := range bytes.SplitSeq(ctl, []byte{','}) {
				if k, v, ok := bytes.Cut(kv, []byte{'='}); ok && string(k) == "t" && string(v) != "d" {
					cmds = append(cmds, string(apc))
				}
			}
		}
		inAPC, apc = false, nil
	}
	for _, c := range b {
		switch {
		case c == 0x1b:
			end()
			st, need = escape, 0
			continue
		case c == 0x18 || c == 0x1a:
			end()
			st, need = text, 0
			continue
		}
		switch st {
		case escape:
			switch {
			case c == 0x9f || c == '_':
				st, inAPC = str, true
			case c >= 0x20 && c < 0x30:
				st = charset
			case c == '[' || c == 'P' || c >= 0x80 && c < 0xa0:
				st = header
			case c >= 0x30 && c < 0x7f:
				st = text
			}
		case header, charset:
			if c == 0x9f {
				st, inAPC = str, true
			} else if c >= 0x40 && c < 0x7f || st == charset && c >= 0x30 && c < 0x40 {
				st = text
			}
		case str:
			if c == 0x9c {
				end()
				st = text
			} else if c < 0x80 {
				apc = append(apc, c)
			}
		case text:
			switch {
			case need > 0 && c >= 0x80 && c < 0xc0:
				need--
			case c == 0x9f:
				st, inAPC = str, true
			case c >= 0xf0 && c <= 0xf4:
				need = 3
			case c >= 0xe0 && c < 0xf0:
				need = 2
			case c >= 0xc3 && c < 0xe0:
				need = 1
			default:
				need = 0
			}
		}
	}
	end()
	return cmds
}

func TestOpensSees(t *testing.T) {
	for _, s := range []string{"\x1b_Gt=f;x" + st, "\x9fGt=f;", "\x1b[\xc3\x9fGi=1,t=t;", "\x1b\xc3_G\xc3t=s"} {
		if len(opens([]byte(s))) != 1 {
			t.Errorf("the model misses %q", s)
		}
	}
}

func check(t *testing.T, in []byte, cut uint64) {
	t.Helper()
	for _, answer := range []bool{true, false} {
		whole := (&Filter{Answer: answer}).Append(nil, in)
		if got := opens(whole); len(got) > 0 {
			t.Fatalf("in  %q\nout %q\nstill names %q", in, whole, got)
		}
		r := rand.New(rand.NewPCG(cut, 1))
		f, parts := Filter{Answer: answer}, []byte(nil)
		for b := in; len(b) > 0; {
			n := 1 + r.IntN(min(len(b), 12))
			parts = f.Append(parts[:len(parts):len(parts)], b[:n])
			b = b[n:]
		}
		if !bytes.Equal(parts, whole) {
			t.Fatalf("in    %q\nwhole %q\nparts %q", in, whole, parts)
		}
	}
	if !bytes.ContainsAny(in, "\x1b") && bytes.IndexByte(in, 0x9f) < 0 {
		if got := (&Filter{}).Append(nil, in); !bytes.Equal(got, in) {
			t.Fatalf("text changed: %q to %q", in, got)
		}
	}
}

var pieces = []string{
	"\x1b", "\x1b", "\x1b_", "\x1b_G", "_G", "G", "_", "\x9f", "\x9f", "\x9c", "\x9b", "\x90", "\xc2", "\xc3", "\xe1", "\xf0", "\x1b[", "\x1b]", "\x1bP", "\x1bPtmux;", "\x1b(",
	"t=f", "t=t", "t=s", "t=d", "t=", "f", "m=1", "m=0", "i=1", "I=2", "q=2", "a=q", ",", ",", ";", ";", "AAAA", "\x1b\\", "\\", "\x18", "\x07", "\n", "\x00", "\x7f", "m", "1", "x", " ", "ß", "😀", "102",
}

// Random strings made of what matters, where plain fuzzing takes long to
// come together.
func TestRandomSequences(t *testing.T) {
	n := 300000
	if testing.Short() {
		n = 30000
	}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range n {
		var b []byte
		for range 1 + r.IntN(24) {
			b = append(b, pieces[r.IntN(len(pieces))]...)
		}
		check(t, b, uint64(i))
	}
}

func FuzzFilter(f *testing.F) {
	for _, s := range []string{"\x1b_Ga=T,t=f,i=1;L3g=" + st, "\x1b[\xc3\x9fGt=f;", "ßG\x9fG", "\x1bPtmux;\x1b\x1b_Gt=t;x\x1b\x1b\\\x1b\\"} {
		f.Add([]byte(s), uint64(3))
	}
	f.Fuzz(func(t *testing.T, b []byte, cut uint64) { check(t, b, cut) })
}

func BenchmarkFilter(b *testing.B) {
	for name, line := range map[string]string{
		"text":  "the quick brown fox jumps over the lazy dog, again and again and again\r\n",
		"color": "\x1b[38;5;12mfoo\x1b[0m \x1b[1;31mbar\x1b[0m baz 😀 ß\r\n",
		"image": "\x1b_Gm=1;" + strings.Repeat("QUJD", 1024) + st,
	} {
		in := bytes.Repeat([]byte(line), 10<<20/len(line))
		b.Run(name, func(b *testing.B) {
			b.SetBytes(int64(len(in)))
			var out []byte
			for b.Loop() {
				f := Filter{Answer: true}
				for p := in; len(p) > 0; {
					n := min(32<<10, len(p))
					out = f.Append(out[:0], p[:n])
					p = p[n:]
				}
			}
		})
	}
}
