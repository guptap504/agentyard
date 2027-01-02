//go:build clockoff

package linktest

import (
	"time"
	_ "unsafe" // for go:linkname
)

// As TestClockJumps builds it: clockOff is in its Go's runtime.
//
//go:linkname clockOff runtime.clockOff
var clockOff int64

func init() { putClock = func(d time.Duration) { clockOff = int64(d / time.Second) } }
