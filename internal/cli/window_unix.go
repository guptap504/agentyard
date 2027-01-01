//go:build !windows

package cli

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/guptap504/agentyard/internal/sys"
)

// filterWindow runs argv in a pseudo-terminal, in a session of its own.
func filterWindow(in, out *os.File, argv []string) (int, error) {
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	// The window closed, or someone ends it: argv's terminal hangs up too.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hup)

	size, err := pty.GetsizeFull(in)
	if err != nil {
		return windowFailed, fmt.Errorf("not in a terminal: %w", err)
	}
	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return windowFailed, err
	}
	defer term.Restore(int(in.Fd()), old)
	cmd := sys.Command(argv[0], argv[1:]...)
	ptmx, err := pty.StartWithSize(cmd, size) // in a session of its own
	if err != nil {
		return windowFailed, err
	}
	defer ptmx.Close()

	closed := make(chan struct{}) // the window's gone
	go func() {
		defer close(closed)
		buf := make([]byte, 32<<10)
		for {
			n, err := in.Read(buf)
			if n > 0 {
				if _, werr := ptmx.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	wrote, drained := passFiltered(out, ptmx)
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	hangup, kill := (<-chan struct{})(closed), (<-chan time.Time)(nil)
	end := func() {
		hangup = nil
		syscall.Kill(-cmd.Process.Pid, syscall.SIGHUP) // its session's first process group
		kill = time.After(3 * time.Second)
	}
	for {
		select {
		case <-winch:
			_ = pty.InheritSize(in, ptmx)
		case <-hangup:
			end()
		case <-hup:
			end()
		case <-kill:
			cmd.Process.Kill()
		case err := <-exited:
			untilQuiet(wrote, drained)
			return exitCode(err), nil
		}
	}
}

// exitCode is a command's exit code from its Wait, as a shell gives it.
func exitCode(err error) int {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		if err != nil {
			return windowFailed
		}
		return 0
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}

// untilQuiet waits, once argv ended, for the rest of its output.
func untilQuiet(wrote, drained <-chan struct{}) {
	most := time.After(10 * drainQuiet)
	for quiet := time.NewTimer(drainQuiet); ; quiet.Reset(drainQuiet) {
		select {
		case <-wrote:
			continue
		case <-drained:
		case <-quiet.C:
		case <-most:
		}
		return
	}
}
