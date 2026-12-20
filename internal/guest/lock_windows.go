package guest

import (
	"os"

	"github.com/guptap504/agentyard/internal/flock"
)

// errBusy: another hook holds the spool's lock.
var errBusy = flock.ErrBusy

// tryLock takes f's exclusive lock without waiting. Hooks run on Windows
// itself for an agent without isolation there, so the spool is locked as
// on Linux; closing f releases it.
func tryLock(f *os.File) error { return flock.TryLock(f) }
