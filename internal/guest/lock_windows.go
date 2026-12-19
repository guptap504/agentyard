package guest

import (
	"errors"
	"os"
)

var errBusy = errors.New("locked")

// tryLock: the guest runs in Linux VMs; built on Windows, the spool goes
// on unlocked.
func tryLock(*os.File) error { return nil }
