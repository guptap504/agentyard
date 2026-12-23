package rexattach

import (
	"sync"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	for _, c := range []struct {
		in           string
		typed, ended bool
	}{
		{"h", true, false},
		{"hello", true, false},
		{"\r", true, true},
		{"fix it\r", true, true},
		{"\x03", true, true},
		{"\x7f", true, false},    // Backspace
		{"\x1b", true, false},    // Esc
		{"\x1b[A", true, false},  // an arrow
		{"\x1bOP", true, false},  // F1 (SS3)
		{"\x1b[3~", true, false}, // Delete
		{"\x1bb", true, false},   // Alt-b
		{"\x1b[200~pasted\x1b[201~", true, false},
		{"\x1b[13u", true, true},        // kitty: Enter
		{"\x1b[13;2u", true, true},      // kitty: Shift-Enter still sends
		{"\x1b[99;5u", true, true},      // kitty: Ctrl-C
		{"\x1b[99u", true, false},       // kitty: c
		{"\x1b[97;1:3u", false, false},  // kitty: a key's release
		{"\x1b[I", false, false},        // focus in
		{"\x1b[O", false, false},        // focus out
		{"\x1b[<0;10;5M", false, false}, // SGR mouse
		{"\x1b[M !!", false, false},     // X10 mouse
		{"\x1b[?62;22c", false, false},  // DA1 answer
		{"\x1b[12;40R", false, false},   // cursor position
		{"\x1b[?1u", false, false},      // kitty's flags
		{"\x1b]11;rgb:0000/0000/0000\x1b\\", false, false},
		{"\x1b]10;rgb:ffff/ffff/ffff\x07", false, false},
		{"\x1bP>|ghostty 1.3\x1b\\", false, false},
		{"\x1b[Ihi", true, false}, // focus, then keys
		{"\r\x1b[O", true, true},  // Enter, then focus out: Enter is the last key
		{"", false, false},
	} {
		typed, ended := Classify([]byte(c.in))
		if typed != c.typed || ended != c.ended {
			t.Errorf("Classify(%q) = %v %v, want %v %v", c.in, typed, ended, c.typed, c.ended)
		}
	}
}

func TestTypingReportsInOrderAndTheLatest(t *testing.T) {
	var mu sync.Mutex
	var got []bool
	ty := NewTyping(func(ended bool) {
		mu.Lock()
		got = append(got, ended)
		mu.Unlock()
	}, 50*time.Millisecond)
	defer ty.Close()
	wait := func(n int) []bool {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for {
			mu.Lock()
			g := append([]bool(nil), got...)
			mu.Unlock()
			if len(g) >= n {
				return g
			}
			if time.Now().After(deadline) {
				t.Fatalf("reports %v, want %d", g, n)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	ty.Keys([]byte("\x1b[I")) // focus: not typing
	ty.Keys([]byte("h"))
	if g := wait(1); g[0] {
		t.Fatalf("first report %v", g)
	}
	ty.Keys([]byte("i")) // within the interval: folded into the next report
	ty.Keys([]byte("\r"))
	g := wait(2)
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || !g[1] {
		t.Errorf("reports %v, want [false true]: one per interval, the latest last", got)
	}
}
