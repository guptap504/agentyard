package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/guptap504/agentyard/internal/sys"
)

const launchHelper = "AGENTYARD_TEST_LAUNCH_HELPER"

// TestLaunchHelper isn't a test: it's the programs the tests below run in
// a pseudo-console, from this test binary.
func TestLaunchHelper(t *testing.T) {
	switch os.Getenv(launchHelper) {
	case "agentyard": // as cmd/agentyard's main
		os.Setenv(launchHelper, "program")
		exe, _ := os.Executable()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		os.Exit(Run(ctx, flag.Args(), HostEnv(exe, os.Stdin, os.Stdout, os.Stderr)))
	case "program":
		if flag.Arg(0) == "plain" { // Windows' default: Ctrl+C ends it
			fmt.Println("ready")
			time.Sleep(time.Minute)
			os.Exit(1)
		}
		if flag.Arg(0) == "leaves" { // a program that runs on after it
			exe, _ := os.Executable()
			exec.Command(exe, "-test.run=^TestLaunchHelper$", "--", "plain").Start()
			for n := range 60000 {
				fmt.Println(n)
			}
			fmt.Println("last")
			os.Exit(0)
		}
		if flag.Arg(0) == "raw" {
			os.Exit(rawProgram(flag.Args()[1:]))
		}
		c := make(chan os.Signal, 4)
		signal.Notify(c, os.Interrupt)
		fmt.Println("ready")
		for n := 1; ; n++ {
			select {
			case <-c:
			case <-time.After(time.Minute):
				os.Exit(1)
			}
			fmt.Printf("interrupt %d\n", n)
			switch n {
			case 2: // Ctrl+Break, to every process in this console
				if err := windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0); err != nil {
					fmt.Println(err)
					os.Exit(1)
				}
			case 3:
				time.Sleep(500 * time.Millisecond) // the launcher would be gone by now
				os.Exit(7)
			}
		}
	default:
		t.Skip("run by TestLaunchCtrlC")
	}
}

// Ctrl+C in a Windows tab is the program's: `guest launch` outlives it (a
// tab closes when it exits), the program gets it, and its exit code is the
// launcher's. Ctrl+Break is the same.
func TestLaunchCtrlC(t *testing.T) {
	c := startLaunch(t, "handles")
	c.waitFor(t, "ready")
	c.typeIn(t, "\x03")
	c.waitFor(t, "interrupt 1")
	c.running(t)
	c.typeIn(t, "\x03")
	c.waitFor(t, "interrupt 2")
	c.waitFor(t, "interrupt 3")
	if code := c.exit(t); code != 7 {
		t.Errorf("exit code %#x, want the program's 7", code)
	}
}

// A program that leaves Ctrl+C to Windows ends by it, so it hasn't
// inherited a launcher's ignoring it.
func TestLaunchCtrlCEndsProgram(t *testing.T) {
	c := startLaunch(t, "plain")
	c.waitFor(t, "ready")
	c.typeIn(t, "\x03")
	if code := c.exit(t); code != uint32(windows.STATUS_CONTROL_C_EXIT) {
		t.Errorf("exit code %#x, want STATUS_CONTROL_C_EXIT", code)
	}
}

// Closing the tab still ends the launcher.
func TestLaunchConsoleClosed(t *testing.T) {
	c := startLaunch(t, "handles")
	c.waitFor(t, "ready")
	go c.Close()
	c.exit(t)
}

// startLaunch runs `agentyard guest launch -- <the helper program> kind`.
func startLaunch(t *testing.T, kind string) *console {
	t.Helper()
	exe, run := helperExe(t)
	return startConsole(t, "", exe, run, "--", "guest", "launch", "--", exe, run, "--", kind)
}

// helperExe is this test binary, and its flag to run TestLaunchHelper: as
// agentyard first, then as the program that starts.
func helperExe(t *testing.T) (exe, run string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(launchHelper, "agentyard")
	// A parent that ignores Ctrl+C (some CI runners) hands that down.
	if r, _, err := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(0, 0); r == 0 {
		t.Fatal(err)
	}
	return exe, "-test.run=^TestLaunchHelper$"
}

// console is a process in a pseudo-console (no window), as Rex runs a tab.
type console struct {
	*sys.Console
	done chan struct{} // closed once it exited, with code
	code int

	mu  sync.Mutex
	out strings.Builder
}

// startConsole runs argv in a pseudo-console of 120 by 30 (host: as
// sys.StartConsole's).
func startConsole(t *testing.T, host string, argv ...string) *console {
	t.Helper()
	con, err := sys.StartConsole(host, argv, 120, 30)
	if err != nil {
		t.Fatal(err)
	}
	c := &console{Console: con, done: make(chan struct{})}
	go func() { // drained to the end, or closing the console would wait
		buf := make([]byte, 32<<10)
		for {
			n, err := con.Read(buf)
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
			if err != nil {
				return
			}
			// A terminal answers these; a console waits for it to.
			for q, a := range map[string]string{"\x1b[c": "\x1b[?62;22c", "\x1b[6n": "\x1b[5;9R"} {
				con.Write([]byte(strings.Repeat(a, strings.Count(string(buf[:n]), q))))
			}
		}
	}()
	go func() {
		c.code, _ = con.Wait()
		close(c.done)
	}()
	t.Cleanup(func() {
		con.Kill()  // if it still runs
		con.Close() // ends whatever is left in it
	})
	return c
}

func (c *console) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

func (c *console) typeIn(t *testing.T, s string) {
	t.Helper()
	if _, err := c.Write([]byte(s)); err != nil {
		t.Fatal(err)
	}
}

func (c *console) waitFor(t *testing.T, s string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !strings.Contains(c.text(), s); time.Sleep(20 * time.Millisecond) {
		select {
		case <-c.done:
			time.Sleep(100 * time.Millisecond) // the last of its output
			if !strings.Contains(c.text(), s) {
				t.Fatalf("it exited (%#x) before %q:\n%q", c.code, s, c.text())
			}
		default:
		}
		if time.Now().After(end) {
			t.Fatalf("no %q:\n%q", s, c.text())
		}
	}
}

// running fails if the process exits within a second.
func (c *console) running(t *testing.T) {
	t.Helper()
	select {
	case <-c.done:
		t.Fatalf("Ctrl+C ended the launcher (%#x), and the tab with it", c.code)
	case <-time.After(time.Second):
	}
}

func (c *console) exit(t *testing.T) uint32 {
	t.Helper()
	select {
	case <-c.done:
	case <-time.After(30 * time.Second):
		t.Fatalf("it still runs:\n%q", c.text())
	}
	return uint32(c.code)
}

// A line for cmd.exe (a project's check) keeps its own quotes, and its exit
// code comes back.
func TestLaunchShellLine(t *testing.T) {
	for line, want := range map[string]struct {
		out  string
		code int
	}{
		`echo "a b" && echo c`: {"\"a b\" \r\nc", 0},
		`echo x & exit /b 3`:   {"x", 3},
	} {
		cmd := sys.Command("cmd.exe", "/d", "/s", "/c", line)
		rawShellLine(cmd)
		out, _ := cmd.Output()
		if got := strings.TrimSpace(string(out)); got != want.out || cmd.ProcessState.ExitCode() != want.code {
			t.Errorf("%s: %q, exit %d", line, got, cmd.ProcessState.ExitCode())
		}
	}
}
