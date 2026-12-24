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

	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/ttyfilter"
)

// runWindow is `agentyard guest window -- argv…`: a sandboxed agent's Rex
// window, on the host. argv (the sandbox's exec) gets a terminal of its own,
// and what it writes there passes ttyfilter on its way to the window's: Rex
// opens the files an image command names on this machine, not in the
// sandbox. Keys, sizes and the exit code pass as they are. It never runs
// argv without the filter: with no terminal to give it, it fails.
func runWindow(args []string, env Env) int {
	if len(args) < 2 || args[0] != "--" {
		fmt.Fprint(env.Stderr, guestUsage)
		return exitUsage
	}
	code, err := filterWindow(os.Stdin, os.Stdout, args[1:])
	if err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest window:", err)
	}
	return code
}

// drainQuiet is how long after argv's end its terminal may stay silent
// before the window ends, when something it started still holds it.
const drainQuiet = 200 * time.Millisecond

// windowBufs is how many reads of a program's output may wait for the
// window to take them (up to 32 KiB each, so 1 MiB at most).
const windowBufs = 32

func filterWindow(in, out *os.File, argv []string) (int, error) {
	const failed = 127
	winch := make(chan os.Signal, 1)
	signal.Notify(winch, syscall.SIGWINCH)
	defer signal.Stop(winch)
	// The window closed, or someone ends it: argv's terminal hangs up too.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(hup)

	size, err := pty.GetsizeFull(in)
	if err != nil {
		return failed, fmt.Errorf("not in a terminal: %w", err)
	}
	old, err := term.MakeRaw(int(in.Fd()))
	if err != nil {
		return failed, err
	}
	defer term.Restore(int(in.Fd()), old)
	cmd := proc.Command(argv[0], argv[1:]...)
	ptmx, err := pty.StartWithSize(cmd, size) // in a session of its own
	if err != nil {
		return failed, err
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
	wrote, drained := make(chan struct{}, 1), make(chan struct{})
	// Reading goes on while the window takes what came before: smolvm's
	// exec slows down a lot when its terminal's small buffer is full.
	free, full := make(chan []byte, windowBufs), make(chan []byte, windowBufs)
	for range windowBufs {
		free <- make([]byte, 32<<10)
	}
	go func() {
		defer close(full)
		for buf := range free {
			n, err := ptmx.Read(buf[:cap(buf)])
			if n > 0 {
				full <- buf[:n]
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer close(drained)
		f := ttyfilter.Filter{Answer: true}
		var pass []byte
		for buf := range full {
			pass = f.Append(pass[:0], buf)
			free <- buf
			for more := true; more && len(pass) < 64<<10; { // what else has come, in one write
				select {
				case buf, more = <-full:
					if more {
						pass = f.Append(pass, buf)
						free <- buf
					}
				default:
					more = false
				}
			}
			if _, err := out.Write(pass); err != nil {
				return
			}
			select {
			case wrote <- struct{}{}:
			default:
			}
		}
	}()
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
			most := time.After(10 * drainQuiet)
			for quiet := time.NewTimer(drainQuiet); ; quiet.Reset(drainQuiet) {
				select {
				case <-wrote:
					continue
				case <-drained:
				case <-quiet.C:
				case <-most:
				}
				return exitCode(err), nil
			}
		}
	}
}

// exitCode is a command's exit code from its Wait, as a shell gives it.
func exitCode(err error) int {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		if err != nil {
			return 127
		}
		return 0
	}
	if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ee.ExitCode()
}
