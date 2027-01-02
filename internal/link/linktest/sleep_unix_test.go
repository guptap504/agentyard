//go:build unix

package linktest

import (
	"math/rand/v2"
	"syscall"
	"testing"
	"time"
)

// A computer that sleeps, for longer than a silent line is given: nothing in
// it runs, and then all goes on. Also both at once, as when the network slept.
func TestSleeps(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		count := pick(40, 120, 400)
		a, b := processes(t, map[string][]msg{"a": plan("a", "b", count, fork(r)), "b": plan("b", "a", count, fork(r))})
		b.start()
		a.start()
		for range pick(1, 4, 20) {
			time.Sleep(time.Duration(50+r.IntN(300)) * time.Millisecond)
			who := [][]*process{{a}, {b}, {a, b}}[r.IntN(3)]
			for _, p := range who {
				p.cmd.Process.Signal(syscall.SIGSTOP)
			}
			time.Sleep(quickDead/2 + time.Duration(r.Int64N(int64(2*quickDead))))
			for _, p := range who {
				p.cmd.Process.Signal(syscall.SIGCONT)
			}
		}
		finish(t, a, b)
		if a.ended() || b.ended() {
			t.Error("one of them ended by itself")
		}
	})
}
