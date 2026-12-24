package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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
	go c.close()
	c.exit(t)
}

// console is a process in a pseudo-console (no window), as Rex runs a tab.
type console struct {
	pc      windows.Handle
	in      *os.File
	process windows.Handle
	close   func()

	mu  sync.Mutex
	out strings.Builder
}

// startLaunch runs `agentyard guest launch -- <the helper program> kind`.
func startLaunch(t *testing.T, kind string) *console {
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
	const run = "-test.run=^TestLaunchHelper$"
	line := windows.ComposeCommandLine([]string{exe, run, "--", "guest", "launch", "--", exe, run, "--", kind})

	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c := &console{in: inW}
	err = windows.CreatePseudoConsole(windows.Coord{X: 120, Y: 30}, windows.Handle(inR.Fd()), windows.Handle(outW.Fd()), 0, &c.pc)
	inR.Close()
	outW.Close()
	if err != nil {
		t.Fatal(err)
	}
	c.close = sync.OnceFunc(func() { windows.ClosePseudoConsole(c.pc) })
	go func() { // drained to the end, or closing the console would wait
		buf := make([]byte, 4096)
		for {
			n, err := outR.Read(buf)
			c.mu.Lock()
			c.out.Write(buf[:n])
			c.mu.Unlock()
			if err != nil {
				outR.Close()
				return
			}
		}
	}()
	t.Cleanup(func() {
		if c.process != 0 {
			windows.TerminateProcess(c.process, 1) // if it still runs
			windows.CloseHandle(c.process)
		}
		c.close() // ends whatever is left in it
		inW.Close()
	})

	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		t.Fatal(err)
	}
	defer attrs.Delete()
	// The attribute's value is the handle itself, not a pointer to it.
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, *(*unsafe.Pointer)(unsafe.Pointer(&c.pc)), unsafe.Sizeof(c.pc)); err != nil {
		t.Fatal(err)
	}
	// Empty standard handles, or it would share this process's (go test's
	// pipes) and not the pseudo-console's.
	si := &windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	si.Cb = uint32(unsafe.Sizeof(*si))
	si.Flags = windows.STARTF_USESTDHANDLES
	line16, err := windows.UTF16PtrFromString(line)
	if err != nil {
		t.Fatal(err)
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, line16, nil, nil, false, windows.EXTENDED_STARTUPINFO_PRESENT, nil, nil, &si.StartupInfo, &pi); err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(pi.Thread)
	c.process = pi.Process
	return c
}

func (c *console) text() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.out.String()
}

func (c *console) typeIn(t *testing.T, s string) {
	t.Helper()
	if _, err := c.in.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

func (c *console) waitFor(t *testing.T, s string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !strings.Contains(c.text(), s); time.Sleep(20 * time.Millisecond) {
		if ev, _ := windows.WaitForSingleObject(c.process, 0); ev == windows.WAIT_OBJECT_0 && !strings.Contains(c.text(), s) {
			var code uint32
			windows.GetExitCodeProcess(c.process, &code)
			t.Fatalf("the launcher exited (%#x) before %q:\n%q", code, s, c.text())
		}
		if time.Now().After(end) {
			t.Fatalf("no %q:\n%q", s, c.text())
		}
	}
}

// running fails if the launcher exits within a second.
func (c *console) running(t *testing.T) {
	t.Helper()
	if ev, _ := windows.WaitForSingleObject(c.process, 1000); ev == windows.WAIT_OBJECT_0 {
		var code uint32
		windows.GetExitCodeProcess(c.process, &code)
		t.Fatalf("Ctrl+C ended the launcher (%#x), and the tab with it", code)
	}
}

func (c *console) exit(t *testing.T) uint32 {
	t.Helper()
	if ev, err := windows.WaitForSingleObject(c.process, 30_000); ev != windows.WAIT_OBJECT_0 {
		t.Fatalf("the launcher still runs (%v):\n%q", err, c.text())
	}
	var code uint32
	if err := windows.GetExitCodeProcess(c.process, &code); err != nil {
		t.Fatal(err)
	}
	return code
}
