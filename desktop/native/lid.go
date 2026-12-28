package native

import (
	"context"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

// Staying awake with the lid closed is a switch of the whole computer's, not
// of the process that asked (on macOS it stays on after that one died). So a
// process of its own holds it, this program started with HoldLidArg: it lets
// go as soon as the app has gone, however that ended.

// HoldLidArg starts this program as that process: main then calls HoldLid
// and nothing else.
const HoldLidArg = "--hold-lid"

const (
	lidAgain = 15 * time.Second // how often it's asked for again: another app may have let go of it
	lidLow   = 20               // percent: on battery, at or below it, the computer may sleep
	lidFine  = 25               // and above it, it's kept awake again
)

// battery is the charge in percent, and whether the computer runs on it.
type battery struct {
	percent int
	used    bool
}

// HoldLid keeps the computer awake with its lid closed until stdin ends.
func HoldLid() error {
	gone := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		close(gone)
	}()
	end := make(chan os.Signal, 1)
	signal.Notify(end, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		select {
		case <-gone:
		case <-end:
		}
		stop()
	}()
	set, err := lidSwitch()
	if err != nil {
		return err
	}
	return holdLid(ctx, set, readBattery)
}

// holdLid holds it until ctx ends, but not while the battery is low. It
// always ends with it let go.
func holdLid(ctx context.Context, set func(on bool) error, charge func() (battery, bool)) error {
	low := false
	defer func() { _ = set(false) }()
	for {
		if b, ok := charge(); !ok || !b.used || b.percent > lidFine {
			low = false
		} else if b.percent <= lidLow {
			low = true
		}
		if err := set(!low); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(lidAgain):
		}
	}
}

// lidTurn has one such process at a time: the next starts once the last has
// let go.
var lidTurn sync.Mutex

func (system) KeepAwakeClosed() (release func()) {
	exe, err := os.Executable()
	if err != nil {
		return func() {}
	}
	return keepLid(func() *exec.Cmd { return sys.Command(exe, HoldLidArg) }, 10*time.Second)
}

// keepLid runs the process until release, and again if it ends before.
func keepLid(command func() *exec.Cmd, again time.Duration) (release func()) {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		lidTurn.Lock()
		defer lidTurn.Unlock()
		for ctx.Err() == nil {
			runLid(ctx, command())
			select {
			case <-ctx.Done():
			case <-time.After(again):
			}
		}
	}()
	return cancel
}

func runLid(ctx context.Context, cmd *exec.Cmd) {
	in, err := cmd.StdinPipe()
	if err != nil || cmd.Start() != nil {
		return
	}
	defer context.AfterFunc(ctx, func() { _ = in.Close() })() // what it waits for
	_ = cmd.Wait()
}
