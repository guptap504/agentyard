package system

import (
	"testing"
	"time"
)

// The line says how long the daemon has run, to the minute.
func TestRunningTime(t *testing.T) {
	now := time.Now()
	for d, want := range map[time.Duration]string{0: "just started", 89 * time.Second: "just started", 2 * time.Minute: "up 2 min", 3 * time.Hour: "up 3 h"} {
		if got := running(now.Add(-d), now); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
}
