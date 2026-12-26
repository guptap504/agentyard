package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/sys/windows"
	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/sys"
)

// rawProgram is a program in a sandbox's terminal, as smolvm's exec hands
// it on: its console raw and in VT mode. It writes the file args[0], then
// logs what it reads and each new size to args[1], until it reads "~end".
func rawProgram(args []string) int {
	in, out := windows.Handle(os.Stdin.Fd()), windows.Handle(os.Stdout.Fd())
	if _, err := term.MakeRaw(int(in)); err != nil {
		fmt.Println(err)
		return 1
	}
	var m uint32
	windows.GetConsoleMode(out, &m)
	windows.SetConsoleMode(out, m|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	log, _ := os.Create(args[1])
	brk := make(chan os.Signal, 4)
	signal.Notify(brk, os.Interrupt)
	go func() {
		for range brk {
			fmt.Fprintln(log, "break")
		}
	}()
	size := func() string { w, h, _ := term.GetSize(int(out)); return fmt.Sprintf("size %dx%d", w, h) }
	last := size()
	fmt.Fprintln(log, "pid", os.Getpid())
	fmt.Fprintln(log, last)
	go func() {
		for ; ; time.Sleep(50 * time.Millisecond) {
			if s := size(); s != last {
				last = s
				fmt.Fprintln(log, s)
			}
		}
	}()
	b, _ := os.ReadFile(args[0])
	os.Stdout.Write(b)
	os.Stdout.WriteString("[ready]")
	var got []byte
	units := make([]uint16, 512)
	for {
		var n uint32
		if err := windows.ReadConsole(in, &units[0], uint32(len(units)), &n, nil); err != nil {
			return 1
		}
		s := string(utf16.Decode(units[:n])) // NULs too, wherever they are
		got = append(got, s...)
		fmt.Fprintf(log, "read %q\n", s)
		if bytes.Contains(got, []byte("~end")) {
			return 9
		}
	}
}

// probeOutput sets the console up for openProbe, and writes to it with no
// conversion on the way.
func probeOutput() func(string) {
	term.MakeRaw(int(os.Stdin.Fd()))
	out := windows.Handle(os.Stdout.Fd())
	var m uint32
	windows.GetConsoleMode(out, &m)
	windows.SetConsoleMode(out, m|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING|windows.DISABLE_NEWLINE_AUTO_RETURN)
	windows.SetConsoleOutputCP(65001)
	return func(s string) {
		var n uint32
		windows.WriteFile(out, []byte(s), &n, nil)
	}
}

// eachHost runs f with a window in each console it can be in, as Rex would
// put it there, and guest window finds the same for its program:
// Windows' own, and OpenConsole.exe where there's a Rex on the PATH.
func eachHost(t *testing.T, f func(t *testing.T, host string)) {
	oc, err := sys.OpenConsoleBesideRex()
	t.Run("system", func(t *testing.T) {
		t.Setenv("PATH", os.Getenv("SystemRoot")+`\System32`)
		f(t, "")
	})
	t.Run("OpenConsole", func(t *testing.T) {
		if err != nil {
			t.Skip(err)
		}
		f(t, oc)
	})
}

// startRaw runs rawProgram in a console, through guest window or not, with
// out for it to write.
func startRaw(t *testing.T, host string, window bool, out string) (c *console, log string) {
	t.Helper()
	exe, run := helperExe(t)
	d := t.TempDir()
	log = filepath.Join(d, "log")
	os.WriteFile(filepath.Join(d, "out"), []byte(out), 0o600)
	argv := []string{exe, run, "--", "raw", filepath.Join(d, "out"), log}
	if window {
		argv = append([]string{exe, run, "--", "guest", "window", "--"}, argv...)
	} else {
		t.Setenv(launchHelper, "program")
	}
	c = startConsole(t, host, argv...)
	c.waitFor(t, "[ready]")
	return c, log
}

func waitLog(t *testing.T, log, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		b, _ := os.ReadFile(log)
		if strings.Contains(string(b), want) {
			return
		}
		if time.Now().After(end) {
			t.Fatalf("no %q in the program's log:\n%s", want, b)
		}
	}
}

// Sizes, the exit code and images sent as data pass; an image that names a
// file doesn't.
func TestWindow(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		c, log := startRaw(t, host, true, "a\x1b_Gt=f,i=1;L3g=\x1b\\b\x1b_Gi=2,s=1,v=1;AAAA\x1b\\c")
		c.Resize(97, 31)
		waitLog(t, log, "size 97x31")
		c.typeIn(t, "~end")
		if code := c.exit(t); code != 9 {
			t.Errorf("exit code %d, want the program's 9", code)
		}
		s := c.text()
		if strings.Contains(s, "t=f") {
			t.Errorf("output = %q", s)
		}
		// Windows' own console shows no images, with or without a filter.
		if host != "" && !strings.Contains(s, "a\x1b_Ga=q,t=d,f=24,s=1,v=1,i=1;\x1b\\b\x1b_Gi=2,s=1,v=1;AAAA\x1b\\c") {
			t.Errorf("output = %q", s)
		}
	})
}

// programRead is what the program has read so far, from its log.
func programRead(log string) string {
	b, _ := os.ReadFile(log)
	got := ""
	for l := range strings.Lines(string(b)) {
		if q, ok := strings.CutPrefix(strings.TrimSpace(l), "read "); ok {
			s, _ := strconv.Unquote(q)
			got += s
		}
	}
	return got
}

// What is typed reaches the program as it does without guest window.
func TestWindowKeys(t *testing.T) {
	keys := []string{"abc é日😀", "\x03", "\x1a", "\x1b[A", "\x1b[1;5C", "\x1bOP", "\x1b[15;2~", "\x1bx", "\t\x1b[Z", "\x7f", "\b", "\r", "\n", "\x1b",
		"\x1b[200~pasted\r\ntwo\x1b[201~", "\x1b[<0;10;5M\x1b[<0;10;5m", "\x1b[I\x1b[O", "\x1b[97;5u", "\x1b_Gi=32;OK\x1b\\"}
	eachHost(t, func(t *testing.T, host string) {
		var got [2]string
		for i := range got {
			c, log := startRaw(t, host, i == 1, "\x1b[?2004h\x1b[?1000;1006h\x1b[?1004h")
			time.Sleep(300 * time.Millisecond)
			for _, k := range keys {
				c.typeIn(t, k)
				time.Sleep(40 * time.Millisecond)
			}
			// Ctrl+Break only once the program has read the rest. Windows
			// drops what a console's program hasn't read yet when it's
			// pressed, in any console; on a busy machine that was what was
			// still on its way, through two consoles with guest window.
			last := keys[len(keys)-1]
			for end := time.Now().Add(10 * time.Second); !strings.HasSuffix(programRead(log), last); time.Sleep(20 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("guest window %v: the program read %q, and never %q", i == 1, programRead(log), last)
				}
			}
			c.typeIn(t, ctrlBreak)
			waitLog(t, log, "break")
			c.typeIn(t, "~end")
			c.exit(t)
			got[i] = programRead(log)
		}
		if _, rest, ok := strings.Cut(got[0], "abc"); !ok || !strings.HasSuffix(got[1], "abc"+rest) {
			t.Errorf("without guest window %q\nwith it %q", got[0], got[1])
		}
	})
}

// Every character typed is passed on, in its order, whatever the pieces the
// console gives it in; an ESC with what follows it soon in one piece, and by
// itself when nothing does.
func TestPassKeys(t *testing.T) {
	down := func(s string) (recs []inputRecord) {
		for _, u := range utf16.Encode([]rune(s)) {
			recs = append(recs, inputRecord{kind: windows.KEY_EVENT, down: 1, char: u})
		}
		return recs
	}
	// pass gives passKeys the pieces: after a piece that ends in ESC, the
	// next comes soon or doesn't, as soon says of it.
	pass := func(pieces [][]inputRecord, soon func(next int) bool) (writes []string, sizes int) {
		next, waited := 0, false
		passKeys(writerFunc(func(b []byte) (int, error) { writes = append(writes, string(b)); return len(b), nil }),
			func(wait bool) ([]inputRecord, bool) {
				if wait && !waited && (next == len(pieces) || !soon(next)) {
					waited = true
					return nil, true
				}
				waited = false
				if next == len(pieces) {
					return nil, false
				}
				next++
				return pieces[next-1], true
			}, func() { sizes++ })
		return writes, sizes
	}
	always, never := func(int) bool { return true }, func(int) bool { return false }
	const esc, paste = "\x1b", "\x1b[200~pasted\r\ntwo\x1b[201~"

	for _, c := range []struct {
		name   string
		pieces []string
		soon   func(int) bool
		want   []string
	}{
		{"Escape and a paste in one piece", []string{esc + paste}, never, []string{esc + paste}},
		{"Escape, and a paste at once", []string{esc, paste}, always, []string{esc + paste}},
		{"Escape, and a paste later", []string{esc, paste}, never, []string{esc, paste}},
		{"Escape", []string{"a" + esc}, never, []string{"a", esc}},
		{"a sequence in two pieces", []string{"a\x1b", "[A"}, always, []string{"a", "\x1b[A"}},
	} {
		var pieces [][]inputRecord
		for _, p := range c.pieces {
			pieces = append(pieces, down(p))
		}
		if got, _ := pass(pieces, c.soon); !slices.Equal(got, c.want) {
			t.Errorf("%s: wrote %q, want %q", c.name, got, c.want)
		}
	}

	// What isn't typed: releases, keys with no character, a new size, which
	// is told. And what is: the release of Alt after a character's number,
	// a NUL, a key held down.
	recs := []inputRecord{
		{kind: windows.KEY_EVENT, down: 1, key: windows.VK_SHIFT},
		{kind: windows.KEY_EVENT, down: 1, key: 'A', char: 'A'},
		{kind: windows.KEY_EVENT, down: 0, key: 'A', char: 'A'},
		{kind: windows.WINDOW_BUFFER_SIZE_EVENT},
		{kind: windows.KEY_EVENT, down: 0, key: windows.VK_MENU, char: 0xe9},
		{kind: windows.KEY_EVENT, down: 1},
		{kind: windows.KEY_EVENT, down: 1, char: 'x', repeat: 3},
	}
	if got, sizes := pass([][]inputRecord{recs}, never); !slices.Equal(got, []string{"A\u00e9\x00xxx"}) || sizes != 1 {
		t.Errorf("wrote %q and told of %d new sizes", got, sizes)
	}

	// All of it cut in two at every place, and in single characters, with
	// the rest of an ESC coming soon or not: the same characters, and never
	// half of one.
	all := "abc é日😀\x03\x1b[A\x1bOP\x1bx\x1b" + paste + "\x1b[<0;10;5M\x1b[I\x1b[97;5u\x1b_Gi=32;OK\x1b\\" + esc
	units := down(all)
	check := func(what string, pieces [][]inputRecord, soon func(int) bool) {
		writes, _ := pass(pieces, soon)
		for _, w := range writes {
			if strings.ContainsRune(w, utf8.RuneError) {
				t.Errorf("%s: wrote half a character, %q", what, w)
			}
		}
		if got := strings.Join(writes, ""); got != all {
			t.Errorf("%s: wrote %q, want %q", what, got, all)
		}
	}
	var single [][]inputRecord
	for i := range units {
		single = append(single, units[i:i+1])
	}
	for name, soon := range map[string]func(int) bool{"soon": always, "later": never, "every other": func(n int) bool { return n%2 == 0 }} {
		for cut := range len(units) + 1 {
			check(fmt.Sprintf("cut at %d, the rest %s", cut, name), [][]inputRecord{units[:cut], units[cut:]}, soon)
		}
		check("in single characters, the rest "+name, single, soon)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// Ctrl+C and Ctrl+Break are the program's, and the window outlives them.
func TestWindowCtrlC(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		exe, run := helperExe(t)
		c := startConsole(t, host, exe, run, "--", "guest", "window", "--", exe, run, "--", "handles")
		c.waitFor(t, "ready")
		c.typeIn(t, "\x03")
		c.waitFor(t, "interrupt 1")
		c.running(t)
		c.typeIn(t, ctrlBreak)
		c.waitFor(t, "interrupt 2")
		c.waitFor(t, "interrupt 3")
		if code := c.exit(t); code != 7 {
			t.Errorf("exit code %#x, want the program's 7", code)
		}
	})
}

// All of a program's last output comes, and the window ends with it even
// when something it started runs on.
func TestWindowEnd(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		exe, run := helperExe(t)
		c := startConsole(t, host, exe, run, "--", "guest", "window", "--", exe, run, "--", "leaves")
		start := time.Now()
		c.exit(t)
		if d := time.Since(start); d > 20*time.Second {
			t.Errorf("ended after %s", d)
		}
		c.waitFor(t, "last")
	})
}

// A closed window ends its program.
func TestWindowCloses(t *testing.T) {
	eachHost(t, func(t *testing.T, host string) {
		c, log := startRaw(t, host, true, "")
		b, _ := os.ReadFile(log)
		var pid uint32
		fmt.Sscanf(string(b), "pid %d", &pid)
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
		if err != nil {
			t.Fatalf("pid %d: %v", pid, err)
		}
		defer windows.CloseHandle(h)
		go c.Close()
		c.exit(t)
		if ev, _ := windows.WaitForSingleObject(h, 10_000); ev != windows.WAIT_OBJECT_0 {
			t.Errorf("process %d still runs", pid)
		}
	})
}

// With no console to give it, or none of its own, the program doesn't run.
func TestWindowNeedsATerminal(t *testing.T) {
	exe, run := helperExe(t)
	mark := filepath.Join(t.TempDir(), "log")
	out, err := exec.Command(exe, run, "--", "guest", "window", "--", exe, run, "--", "raw", mark, mark).CombinedOutput()
	if _, serr := os.Stat(mark); err == nil || serr == nil {
		t.Errorf("ran unfiltered: %v %q", err, out)
	}
}
