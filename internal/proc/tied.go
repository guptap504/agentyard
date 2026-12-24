package proc

import (
	"errors"
	"os/exec"
	"sync"
)

// tied are the children StartTied started that Wait hasn't returned for.
var tied struct {
	sync.Mutex
	ended bool
	cmds  map[*exec.Cmd]bool
}

// StartTied starts a child that only serves this process, as rex events does
// the daemon: EndTied ends it, and on Windows so does this process's end,
// whatever that is. Elsewhere one whose parent was killed ends when it next
// writes. Wait for it with WaitTied.
func StartTied(cmd *exec.Cmd) error {
	tied.Lock()
	defer tied.Unlock()
	if tied.ended {
		return errors.New("this process is ending")
	}
	if err := startTied(cmd); err != nil {
		return err
	}
	if tied.cmds == nil {
		tied.cmds = map[*exec.Cmd]bool{}
	}
	tied.cmds[cmd] = true
	return nil
}

// WaitTied is cmd.Wait for a child of StartTied's.
func WaitTied(cmd *exec.Cmd) error {
	err := cmd.Wait()
	tied.Lock()
	delete(tied.cmds, cmd)
	tied.Unlock()
	return err
}

// EndTied kills the children that still run, and has StartTied start no
// more: for just before this process exits. (Cancelling their context isn't
// enough: a goroutine then kills them, and the process may be gone first.)
func EndTied() {
	tied.Lock()
	defer tied.Unlock()
	tied.ended = true
	for cmd := range tied.cmds {
		_ = cmd.Process.Kill()
	}
}
