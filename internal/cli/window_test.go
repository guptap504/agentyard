//go:build !windows

package cli

import (
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// startWindow runs `agentyard guest window -- sh -c script` (this test
// binary: TestMain) in a terminal, as Rex does.
func startWindow(t *testing.T, script string) (*exec.Cmd, *os.File, *windowOut) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "guest", "window", "--", "sh", "-c", script)
	cmd.Env = append(os.Environ(), "AGENTYARD_TEST_WINDOW=1")
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 31, Cols: 97, X: 970, Y: 620})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); f.Close() })
	out := &windowOut{}
	go io.Copy(out, f)
	return cmd, f, out
}

type windowOut struct{ syncBuf }

func (s *windowOut) wait(t *testing.T, want string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(s.String(), want) {
			return
		}
	}
	t.Fatalf("no %q in %q", want, s.String())
}

// probeOutput sets the terminal up for openProbe, and writes to it.
func probeOutput() func(string) {
	term.MakeRaw(0)
	return func(s string) { os.Stdout.WriteString(s) }
}

func TestWindow(t *testing.T) {
	cmd, f, out := startWindow(t, `trap 'echo resized $(stty size)' WINCH; stty size
printf 'a\033_Gt=f,i=1;L3g=\033\\b\033_Gi=2,s=1,v=1;AAAA\033\\c\n'
read x; echo "got $x"; n=0; while [ $n -lt 15 ]; do sleep 0.1; n=$((n+1)); done; exit 7`)
	out.wait(t, "31 97")
	out.wait(t, "c\r\n")
	if s := out.String(); !strings.Contains(s, "a\x1b_Ga=q,t=d,f=24,s=1,v=1,i=1;\x1b\\b\x1b_Gi=2,s=1,v=1;AAAA\x1b\\c") || strings.Contains(s, "t=f") {
		t.Errorf("output = %q", s)
	}
	f.Write([]byte("héllo\r"))
	out.wait(t, "got héllo")
	pty.Setsize(f, &pty.Winsize{Rows: 40, Cols: 120})
	out.wait(t, "resized 40 120")
	cmd.Wait()
	if c := cmd.ProcessState.ExitCode(); c != 7 {
		t.Errorf("exit code %d", c)
	}
}

// All of a program's last output comes, and the window ends with it even
// when something it started holds the terminal.
func TestWindowEnd(t *testing.T) {
	cmd, _, out := startWindow(t, `sleep 60 & seq 1 60000; echo last`)
	start := time.Now()
	cmd.Wait()
	if d := time.Since(start); d > 20*time.Second {
		t.Errorf("ended after %s", d)
	}
	out.wait(t, "60000\r\nlast\r\n")
}

// A closed window hangs up on its program.
func TestWindowCloses(t *testing.T) {
	cmd, f, out := startWindow(t, `echo pid $$.; exec sleep 60`)
	out.wait(t, ".\r\n")
	var pid int
	for _, w := range strings.Fields(out.String()) {
		if n := strings.TrimSuffix(w, "."); n != w {
			for _, c := range n {
				pid = pid*10 + int(c-'0')
			}
		}
	}
	f.Close()
	cmd.Process.Signal(syscall.SIGHUP) // as the kernel does for a session leader
	cmd.Wait()
	for end := time.Now().Add(5 * time.Second); syscall.Kill(pid, 0) == nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("process %d still runs", pid)
		}
	}
}

func TestWindowNeedsATerminal(t *testing.T) {
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "guest", "window", "--", "echo", "ran")
	cmd.Env = append(os.Environ(), "AGENTYARD_TEST_WINDOW=1")
	out, err := cmd.CombinedOutput()
	if err == nil || strings.Contains(string(out), "ran\n") {
		t.Errorf("ran unfiltered: %v %q", err, out)
	}
}
