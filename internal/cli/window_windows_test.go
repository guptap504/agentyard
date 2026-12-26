package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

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
