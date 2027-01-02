package linktest

import (
	"fmt"
	"math/rand/v2"
	"runtime"
	"testing"
	"time"
)

// Either side's daemon stops and starts again on the same store while messages
// go both ways, on lines that break too.
func TestStopsAndStarts(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b := pair(t)
		quickly(a, b)
		a.reply, b.reply = true, true
		n.faults(breaking(r, 10))
		a.start()
		b.start()
		ra, rb, rs := fork(r), fork(r), fork(r)
		count := pick(40, 80, 400)
		together(
			func() { talk(a, "b", count, ra, 12*time.Millisecond) },
			func() { talk(b, "a", count, rb, 12*time.Millisecond) },
			func() {
				for range pick(5, 12, 40) {
					time.Sleep(time.Duration(rs.IntN(80)) * time.Millisecond)
					d := []*daemon{a, b}[rs.IntN(2)]
					d.close()
					time.Sleep(time.Duration(rs.IntN(40)) * time.Millisecond)
					d.start()
				}
			})
		n.settle(t)
	})
}

// What's kept for a host that's away is kept through stops of this side's
// daemon, all of it, and goes in its order once the host is there.
func TestThousandsWait(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	a.start()
	count := pick(200, 1000, 10_000)
	if runtime.GOOS == "windows" { // each waits for the disk, which is slow on GitHub's
		count /= 5
	}
	at := time.Now()
	for i := range count {
		a.task("b", fmt.Sprintf("t-%d", i), fmt.Sprintf("do %d", i))
		if i == count/2 {
			until(t, time.Minute, "some to be kept", func() bool { return a.waiting("b") > count/4 })
			a.close()
			a.start()
		}
	}
	until(t, time.Minute, "all to be kept", func() bool { return a.waiting("b") == count })
	kept := time.Since(at)
	a.close()
	a.start()
	if k := a.waiting("b"); k != count {
		until(t, 5*time.Second, "the daemon to know again what it keeps", func() bool { return a.waiting("b") == count })
	}
	at = time.Now()
	b.start()
	n.settle(t)
	t.Logf("%d kept in %s, and sent in %s", count, kept.Round(time.Millisecond), time.Since(at).Round(time.Millisecond))
	// A task a queue of the daemon's: those of one queue were kept in order.
	b.book.mu.Lock()
	defer b.book.mu.Unlock()
	last := map[string]int{}
	for _, m := range a.posts {
		q := fmt.Sprint(shard(m, len(a.queue)))
		if k := b.got["a task "+m.ID].nth; k < last[q] {
			t.Fatalf("%s came before one that was sent ahead of it", m)
		} else {
			last[q] = k
		}
	}
}

// A daemon that stops while it's at a task, which takes a moment: the task is
// done once all the same, and nothing is begun after the end.
func TestStoppedWhileAtATask(t *testing.T) {
	t.Parallel()
	whole(t)
	n, a, b := pair(t)
	entered := make(chan struct{}, 99)
	b.answer = func(string, string, string) error {
		entered <- struct{}{}
		time.Sleep(300 * time.Millisecond)
		return nil
	}
	a.start()
	b.start()
	linked(t, a, b)
	for i := range 5 {
		a.task("b", fmt.Sprintf("t-%d", i), "takes a moment")
	}
	<-entered
	b.close()
	time.Sleep(400 * time.Millisecond)
	b.start()
	n.settle(t)
}
