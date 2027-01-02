package testkit

import (
	"runtime"
	"time"
)

// Patience is how long a test waits for what takes d on a computer with
// nothing else to do: more on Windows, where each write of GitHub's machines
// may take ten times as long as elsewhere. What comes in time isn't waited for
// any longer.
func Patience(d time.Duration) time.Duration {
	if runtime.GOOS == "windows" {
		return 4 * d
	}
	return d
}
