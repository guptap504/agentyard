package browser

import (
	"time"

	"github.com/guptap504/agentyard/desktop/ui/app"
)

// NewAt is New by another clock.
func NewAt(a *app.App, now func() time.Time, after func(time.Duration, func()) func()) app.Feature {
	return with(a, clock{now, after})
}

var Address = address

const (
	KeepLast, KeepFor = keepLast, keepFor
	SaveAfter         = saveAfter
)
