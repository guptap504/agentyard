package kit

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// Times are the computer's own, on a 24-hour clock.

// Minutes is the time now, and new each minute, for a text that says how
// long ago something was: nothing else may change while that grows old. Call
// it as a view is made.
func Minutes() func() time.Time {
	c, now := ui.Current(), ui.NewSignal(time.Now())
	var cancel func()
	var next func()
	next = func() {
		cancel = c.After(time.Minute, func() {
			now.Set(time.Now())
			next()
		})
	}
	next()
	ui.OnCleanup(func() { cancel() })
	return now.Get
}

// Clock is a time of today: 14:03:09.
func Clock(t time.Time) string { return t.Local().Format("15:04:05") }

// Stamp is Clock, with the day in its seconds' place for another day's.
func Stamp(t, now time.Time) string {
	if t.Local().Format(time.DateOnly) == now.Local().Format(time.DateOnly) {
		return Clock(t)
	}
	return t.Local().Format("Jan 2, 15:04")
}

// FullTime is a day and its time, to the second.
func FullTime(t time.Time) string { return t.Local().Format("Jan 2, 15:04:05") }

// Ago is "just now", "4 min ago", "3 h ago", or a day.
func Ago(t, now time.Time) string {
	switch d := now.Sub(t); {
	case t.IsZero():
		return ""
	case d < 45*time.Second:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%d min ago", max(1, int(d.Round(time.Minute)/time.Minute)))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Round(time.Hour)/time.Hour))
	}
	return t.Local().Format("Jan 2")
}

// Span is how long something took: 48 s, 9 min, 1.5 h.
func Span(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%d s", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Round(time.Minute)/time.Minute))
	}
	return fmt.Sprintf("%.1f h", d.Hours())
}
