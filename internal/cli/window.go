package cli

import (
	"fmt"
	"io"
	"os"
	"time"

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
		fmt.Fprint(env.Stderr, guestUsage())
		return exitUsage
	}
	code, err := filterWindow(os.Stdin, os.Stdout, args[1:])
	if err != nil {
		fmt.Fprintln(env.Stderr, "agentyard guest window:", err)
	}
	return code
}

// windowFailed is guest window's exit code when argv didn't run.
const windowFailed = 127

// drainQuiet is how long after argv's end its terminal may stay silent
// before the window ends, when something it started still holds it.
const drainQuiet = 200 * time.Millisecond

// windowBufs is how many reads of a program's output may wait for the
// window to take them (up to 32 KiB each, so 1 MiB at most).
const windowBufs = 32

// passFiltered copies src, argv's terminal, to out, the window's, through
// the filter, until either ends: drained closes then. wrote gets a value
// after a write.
//
// Reading goes on while the window takes what came before: smolvm's exec
// slows down a lot when its terminal's small buffer is full.
func passFiltered(out io.Writer, src io.Reader) (wrote, drained chan struct{}) {
	wrote, drained = make(chan struct{}, 1), make(chan struct{})
	free, full := make(chan []byte, windowBufs), make(chan []byte, windowBufs)
	for range windowBufs {
		free <- make([]byte, 32<<10)
	}
	go func() {
		defer close(full)
		for buf := range free {
			n, err := src.Read(buf[:cap(buf)])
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
	return wrote, drained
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
