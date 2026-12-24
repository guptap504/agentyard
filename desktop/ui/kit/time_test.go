package kit

import (
	"testing"
	"time"
)

func TestTimes(t *testing.T) {
	now := time.Date(2026, 3, 9, 14, 3, 9, 0, time.Local)
	for _, c := range [][2]string{
		{Stamp(now, now), "14:03:09"},
		{Stamp(now.AddDate(0, 0, -1), now), "Mar 8, 14:03"},
		{Ago(now.Add(-10*time.Second), now), "just now"},
		{Ago(now.Add(-50*time.Second), now), "1 min ago"},
		{Ago(now.Add(-4*time.Minute), now), "4 min ago"},
		{Ago(now.Add(-3*time.Hour), now), "3 h ago"},
		{Ago(now.AddDate(0, 0, -3), now), "Mar 6"},
		{Ago(time.Time{}, now), ""},
		{Span(48 * time.Second), "48 s"},
		{Span(9 * time.Minute), "9 min"},
		{Span(90 * time.Minute), "1.5 h"},
	} {
		if c[0] != c[1] {
			t.Errorf("%q, want %q", c[0], c[1])
		}
	}
}
