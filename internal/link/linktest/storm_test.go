package linktest

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"sync"
	"testing"
	"time"
)

// Everything at once, on lines that break: what was sent arrives, once and in
// order, and its sender hears of it.

// talk posts n messages from d to host, by r: tasks of all sizes, cancels of
// some of them, and kills.
func talk(d *daemon, host string, n int, r *rand.Rand, pause time.Duration) {
	texts := []string{"", " ", "hello", "two\nlines\r\n", "тест 评论 🙂 é", "\x00\x01\x1b[31m", `"quoted" \ <&>`, "{\"jsonrpc\":\"2.0\"}", "PUB x 3\r\nabc\r\n"}
	var tasks []string
	for i := range n {
		switch k := r.IntN(10); {
		case k == 0 && len(tasks) > 0: // the last one is often still on its way
			at := len(tasks) - 1 - r.IntN(min(len(tasks), 3))
			d.post(msg{d.name, host, "cancel", tasks[at], "changed my mind"})
			tasks = append(tasks[:at], tasks[at+1:]...)
		case k == 1:
			d.post(msg{d.name, host, "kill", fmt.Sprintf("tr-k%d", i), ""})
		default:
			text := texts[r.IntN(len(texts))]
			if r.IntN(20) == 0 {
				text += strings.Repeat("x", r.IntN(200_000))
			}
			id := fmt.Sprintf("t-%d", i)
			d.task(host, id, text)
			tasks = append(tasks, id)
		}
		if pause > 0 {
			time.Sleep(time.Duration(r.Int64N(int64(pause))))
		}
	}
}

// fork is a source of its own for each of what runs at once, so that what one
// does doesn't change another's.
func fork(r *rand.Rand) *rand.Rand { return rand.New(rand.NewPCG(r.Uint64(), r.Uint64())) }

// breaking has the first n lines between any two break, each by a source of its
// own, and those after them whole.
func breaking(r *rand.Rand, n int) func(from, to string, nth int) fault {
	seed := r.Uint64()
	return func(from, to string, nth int) fault {
		if nth >= n {
			return fault{}
		}
		return bad(rand.New(rand.NewPCG(seed+uint64(from[0])<<8+uint64(to[0]), uint64(nth))))
	}
}

func together(fs ...func()) {
	var wg sync.WaitGroup
	for _, f := range fs {
		wg.Go(f)
	}
	wg.Wait()
}

func TestLinesThatBreak(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b := pair(t)
		quickly(a, b)
		a.reply, b.reply = true, true
		n.faults(breaking(r, pick(20, 50, 150)))
		a.start()
		b.start()
		ra, rb := fork(r), fork(r)
		together(
			func() { talk(a, "b", pick(80, 250, 400), ra, 10*time.Millisecond) },
			func() { talk(b, "a", pick(80, 250, 400), rb, 10*time.Millisecond) })
		n.settle(t)
		t.Logf("%d lines", n.dialled("a", "b"))
	})
}
