//go:build darwin || windows || linux

package main

import "math"

// scrolled is how many points CEF on Windows makes of a wheel's turn, 120 a
// notch, of so many lines each (GetUiWheelEventOffset). It counts so too what
// it's told is a touchpad's, and forgets what's less than a point.
func scrolled(turn float64, lines uint32) float64 {
	const line = float32(100) / 3
	by := float32(turn) / 120
	by = float32(by * float32(float32(lines)*line))
	return math.Trunc(float64(by))
}

// notches is the turn that scrolls by d points and the rest of before, or by
// what comes next below. The new rest is what's left of them.
func notches(rest *float64, d int, lines uint32) int {
	*rest += float64(d)
	want := math.Abs(*rest)
	if lines == 0 { // the user has the wheel scroll nothing
		*rest = 0
		return 0
	}
	n := math.Floor(want*120*3/100/float64(lines)) + 2
	for n > 0 && scrolled(n, lines) > want {
		n--
	}
	by := *rest
	*rest -= math.Copysign(scrolled(n, lines), by)
	return int(math.Copysign(n, by))
}
