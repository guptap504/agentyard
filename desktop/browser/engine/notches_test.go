//go:build darwin || windows || linux

package main

import (
	"math"
	"math/rand/v2"
	"testing"
)

// What a touchpad scrolls arrives, whatever the wheel's settings are.
func TestNotches(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for _, lines := range []uint32{1, 2, 3, 4, 5, 7, 10, 18, 36, 100} {
		rest, asked, got := 0., 0, 0.
		most := math.Max(1, scrolled(1, lines)+1) // what a turn of 1 makes
		for i := range 5000 {
			d := r.IntN(41) - 20
			if i%50 < 25 {
				d = 10 // steadily one way, as a swipe
			}
			asked += d
			n := notches(&rest, d, lines)
			got += math.Copysign(scrolled(math.Abs(float64(n)), lines), float64(n))
			if off := math.Abs(float64(asked) - got); off >= most+1 {
				t.Fatalf("%d lines, step %d: %v points off after %d", lines, i, off, asked)
			}
		}
	}
	// The settings that Windows comes with: to the point, each time.
	rest := 0.
	for d := -300; d <= 300; d++ {
		if n := notches(&rest, d, 3); scrolled(math.Abs(float64(n)), 3) != math.Abs(float64(d)) || rest != 0 {
			t.Fatalf("%d points: a turn of %d, %v left", d, n, rest)
		}
	}
	// A wheel that scrolls nothing, and one that scrolls a screen.
	if n := notches(&rest, 10, 0); n != 0 || rest != 0 {
		t.Error(n, rest)
	}
	if n := notches(&rest, 10, math.MaxUint32); n != 0 {
		t.Error(n)
	}
}
