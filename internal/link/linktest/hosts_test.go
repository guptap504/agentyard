package linktest

import (
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/config"
	"github.com/guptap504/agentyard/internal/link"
)

// Two hosts send to one, and it to both, with the same ids: each message is
// its own, by who sent it, on lines that break and through stops.
func TestHostsAreNotMixedUp(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n, a, b, c := three(t)
		quickly(a, b, c)
		a.reply, b.reply, c.reply = true, true, true
		n.faults(breaking(r, pick(8, 25, 100)))
		for _, d := range []*daemon{b, a, c} {
			d.start()
		}
		count := pick(25, 60, 400)
		ra, rc, r1, r2 := fork(r), fork(r), fork(r), fork(r)
		together(
			func() { talk(a, "b", count, ra, 12*time.Millisecond) },
			func() { talk(c, "b", count, rc, 12*time.Millisecond) },
			func() { talk(b, "a", count, r1, 12*time.Millisecond) },
			func() { talk(b, "c", count, r2, 12*time.Millisecond) },
			func() {
				for range pick(1, 4, 20) {
					time.Sleep(time.Duration(r.IntN(200)) * time.Millisecond)
					b.close()
					b.start()
				}
			})
		n.settle(t)
	})
}

// A computer that says it's another isn't taken for it: it gets nothing of the
// other's, nothing of its own is taken in the other's name, it's told why, and
// the other's link stays as it is.
func TestImpostor(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	c := n.add(t, "c", ">b")
	c.self = "a"
	b.start()
	a.start()
	linked(t, a, b)
	at := time.Now()
	c.start()
	c.task("b", "t-1", "I'm a")
	until(t, 10*time.Second, "c to be told why", func() bool { return c.lastError("b") != "" })
	a.task("b", "t-1", "hello")
	b.task("a", "t-9", "for a only")
	until(t, 10*time.Second, "what's a's", func() bool { a.book.mu.Lock(); defer a.book.mu.Unlock(); return len(a.got) == 1 && len(a.said) == 1 })
	a.close() // also with a away
	b.task("a", "t-10", "for a only")
	for i := range 10 {
		c.link().Retry()
		time.Sleep(30 * time.Millisecond)
		if c.up("b") || b.up("a") && i > 5 {
			t.Fatalf("c is linked as a")
		}
	}
	if d := b.downs("a", at); d != 1 {
		t.Errorf("a's link went down %d times", d)
	}
	c.close()
	a.start()
	until(t, 10*time.Second, "a's other task", func() bool { a.book.mu.Lock(); defer a.book.mu.Unlock(); return len(a.got) == 2 })
	for _, k := range []string{"c", "a"} {
		c.book.mu.Lock()
		if len(c.got) > 0 || len(c.said) > 0 || len(c.cards) > 0 {
			t.Errorf("c, as %s, got %v, heard %v and has the cards %v", k, c.got, c.said, c.cards)
		}
		c.book.mu.Unlock()
	}
	b.book.mu.Lock()
	defer b.book.mu.Unlock()
	if g := b.got["a task t-1"]; len(b.got) != 1 || g.times != 1 || !strings.Contains(g.text, "hello") {
		t.Errorf("b got %v, a's t-1 %+v", b.got, g)
	}
}

// A host that the other doesn't know is told so, and is taken once it's known,
// with what it kept meanwhile; one that's removed loses its link at once, and
// gets what's still kept for it when it's back.
func TestHostsComeAndGo(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	b.setHosts()
	b.start()
	a.start()
	a.task("b", "t-1", "let me in")
	until(t, 10*time.Second, "a to be told why", func() bool { return a.lastError("b") != "" })
	if e := a.lastError("b"); !strings.Contains(e, "a") || len(e) > 1000 {
		t.Errorf("why: %q", e)
	}
	if err := b.link().SendCancel("a", "t-1", ""); err == nil {
		t.Error("b sends to a host that it doesn't know")
	}
	b.setHosts(hostsOf("a")...)
	linked(t, a, b)
	n.settle(t)
	for i := range 3 {
		b.setHosts()
		until(t, 5*time.Second, "the link to end", func() bool { return !a.up("b") && !b.up("a") })
		a.task("b", fmt.Sprint("t-away-", i), "are you there?")
		b.setHosts(hostsOf("a")...)
		linked(t, a, b)
		n.settle(t)
	}
	// From the side that dials.
	n.faults(func(string, string, int) fault { return fault{refuse: fmt.Errorf("no route")} })
	n.cut()
	a.task("b", "t-kept", "kept over a removal")
	until(t, 5*time.Second, "it to be kept", func() bool { return a.waiting("b") == 1 })
	a.setHosts()
	until(t, 5*time.Second, "b to be gone", func() bool { return len(a.link().Status()) == 0 })
	n.faults(nil)
	a.setHosts(hostsOf(">b")...)
	linked(t, a, b)
	n.settle(t)
}

// A machine that gets another name here is the same machine: what was kept for
// it arrives, once, under its new name; also when the line is back at that
// moment, and some of it comes under the old one.
func TestRenamed(t *testing.T) {
	t.Parallel()
	whole(t)
	for _, down := range []bool{true, false} {
		t.Run(fmt.Sprintf("with the line down %v", down), func(t *testing.T) {
			n, a, b := pair(t)
			b.start()
			a.start()
			linked(t, a, b)
			n.faults(func(string, string, int) fault { return fault{refuse: fmt.Errorf("no route")} })
			n.cut()
			for i := range 5 {
				a.task("b", fmt.Sprint("t-", i), "for b, whatever it's called")
				b.task("a", fmt.Sprint("t-", i), "for a, whatever it's called")
			}
			until(t, 5*time.Second, "them to be kept", func() bool { return a.waiting("b") == 5 && b.waiting("a") == 5 })
			if !down {
				n.faults(nil)
			}
			a.setHosts(config.Host{Name: "devbox", URL: "ssh://b"})
			b.setHosts(config.Host{Name: "mac", ID: a.id})
			if down {
				time.Sleep(200 * time.Millisecond) // until both go by the new names
				n.faults(nil)
			}
			until(t, 10*time.Second, "the link under the new names", func() bool { return a.up("devbox") && b.up("mac") })
			count := func(d *daemon, names ...string) (k int) {
				d.book.mu.Lock()
				defer d.book.mu.Unlock()
				for key := range d.got {
					if from, _, ok := strings.Cut(key, " task "); ok && slices.Contains(names, from) {
						k++
					}
				}
				return k
			}
			atB, atA := []string{"mac"}, []string{"devbox"}
			if !down {
				atB, atA = append(atB, "a"), append(atA, "b")
			}
			until(t, 10*time.Second, "what was kept", func() bool { return count(b, atB...) >= 5 && count(a, atA...) >= 5 })
			until(t, 10*time.Second, "word of it", func() bool { return a.waiting("devbox") == 0 && b.waiting("mac") == 0 })
			if x, y := count(b, atB...), count(a, atA...); x != 5 || y != 5 {
				t.Errorf("of 5 each %d and %d came", x, y)
			}
		})
	}
}

// The same host links in again while the old line still seems good at the far
// end: the new one is it, without a down, and nothing comes twice.
func TestTheSameHostTwice(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	// b would wait 3 s for the old line
	b.reply = true
	b.start()
	a.start()
	linked(t, a, b)
	at := time.Now()
	for i := range pick(5, 12, 50) {
		a.task("b", fmt.Sprint("t-", i), "hello")
		n.each("a", "b", (*line).lose)
		time.Sleep(20 * time.Millisecond)
		until(t, 5*time.Second, "a to be back", func() bool { return a.up("b") })
	}
	n.settle(t)
	linked(t, a, b)
	if d := b.downs("a", at); d > 0 {
		t.Errorf("b took the link for down %d times", d)
	}
}

// soonDead is for a steady link on lines that break, which would wait long.
func soonDead(o *link.Options) {
	o.Keepalive, o.Misses, o.HelloTimeout = 300*time.Millisecond, 4, time.Second
}

// Two that dial each other have one link each can count on: it stays up, and
// all arrives once.
func TestBothDial(t *testing.T) {
	t.Parallel()
	seeded(t, func(t *testing.T, r *rand.Rand) {
		n := newNetwork()
		a, b := n.add(t, "a", ">b"), n.add(t, "b", ">a")
		a.hosts[0].ID, b.hosts[0].ID = b.id, a.id
		a.reply, b.reply = true, true
		a.tune, b.tune = append(a.tune, soonDead), append(b.tune, soonDead)
		n.faults(breaking(r, pick(3, 10, 30)))
		a.start()
		b.start()
		ra, rb := fork(r), fork(r)
		together(func() { talk(a, "b", 60, ra, 10*time.Millisecond) }, func() { talk(b, "a", 60, rb, 10*time.Millisecond) })
		n.settle(t)
		for end := time.Now().Add(20 * time.Second); ; {
			linked(t, a, b)
			at := time.Now()
			time.Sleep(time.Second)
			if a.downs("b", at)+b.downs("a", at) == 0 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("the link goes up and down for ever")
			}
		}
	})
}

// Of two that dial each other, each is the owner of the other's agents.
func TestBothDialAndAsk(t *testing.T) {
	t.Parallel()
	whole(t)
	n := newNetwork()
	a, b := n.add(t, "a", ">b"), n.add(t, "b", ">a")
	for _, d := range []*daemon{a, b} {
		d.ask = answerWith(d.name)
		d.start()
	}
	linked(t, a, b)
	// Once they've settled for what connects them, and then each time.
	both := func() (err error) {
		for _, x := range [][2]*daemon{{a, b}, {b, a}} {
			if s, e := control(t.Context(), x[0], x[1].name, "x"); e != nil || s != x[1].name {
				err = errors.Join(err, fmt.Errorf("%s asks %s, which it dials: %q, %w", x[0].name, x[1].name, s, e))
			}
		}
		return err
	}
	for end := time.Now().Add(10 * time.Second); both() != nil && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
	for range 20 {
		if err := both(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A host that dials itself is told so, and does nothing else.
func TestItself(t *testing.T) {
	t.Parallel()
	n := newNetwork()
	a := n.add(t, "a", ">b")
	n.at["b"] = a
	a.setHosts(append(hostsOf(">b"), config.Host{Name: "a"})...)
	a.start()
	until(t, 10*time.Second, "a reason", func() bool { return a.lastError("b") != "" })
	if a.up("b") || a.up("a") {
		t.Error("a has a link with itself")
	}
}

// What's sent without being kept: a task's progress to who waits for it, the
// steps of a start to who owns the agents, and only to them.
func TestProgressAndSteps(t *testing.T) {
	t.Parallel()
	_, a, b, c := three(t)
	if d := b.start(); d.link().SendProgress("a", link.ProgressParams{TaskID: "t-1"}) {
		t.Error("progress went to a host that's away")
	}
	a.start()
	c.start()
	linked(t, a, b)
	linked(t, c, b)
	for i := range 50 {
		if !b.link().SendProgress("a", link.ProgressParams{TaskID: fmt.Sprint("t-", i), Status: "working", Message: "a…"}) {
			t.Fatal("progress wasn't sent")
		}
	}
	b.link().SendSteps(link.StepParams{Agent: "web", Step: "vm.create"})
	a.link().SendSteps(link.StepParams{Agent: "mine", Step: "vm.create"})
	got := func(d *daemon) (int, string) {
		d.book.mu.Lock()
		defer d.book.mu.Unlock()
		return len(d.progress), fmt.Sprint(d.steps)
	}
	until(t, 10*time.Second, "them", func() bool { k, s := got(a); _, s2 := got(c); return k == 50 && s == "[b web vm.create]" && s2 == s })
	time.Sleep(50 * time.Millisecond)
	for i, p := range a.progress {
		if p.TaskID != fmt.Sprint("t-", i) || p.Message != "a…" {
			t.Errorf("the %dth is %+v", i, p)
			break
		}
	}
	if k, _ := got(c); k > 0 {
		t.Errorf("c has the progress of a's tasks")
	}
	if _, s := got(b); s != "[]" {
		t.Errorf("b has steps of a host that dials it: %s", s)
	}
}

// A trace is known by where it was made, through a host between: it's one's
// own again when it comes back, and another's by the name it has here, or, if
// it has none, by the host it came through.
func TestTracesThatTravel(t *testing.T) {
	t.Parallel()
	_, a, b, c := three(t)
	var mu sync.Mutex
	got := map[string]string{}
	for _, d := range []*daemon{a, b, c} {
		d.raw = func(p any) {
			if p, ok := p.(link.TaskParams); ok {
				mu.Lock()
				defer mu.Unlock()
				got[d.name+" "+p.TaskID] = p.Trace.Local
			}
		}
		d.start()
	}
	linked(t, a, b)
	linked(t, c, b)
	for _, x := range []struct {
		from, to  *daemon
		id, trace string
	}{{a, b, "t-1", "tr-5"}, {b, c, "t-2", "tr-5@a"}, {b, a, "t-3", "tr-5@a"}, {b, a, "t-4", "tr-6@c"}, {b, a, "t-5", "tr-5"}} {
		if err := x.from.link().SendTask(x.to.name, link.TaskParams{TaskID: x.id, From: "x", To: "y", Text: "z", Trace: link.Trace{Local: x.trace}}); err != nil {
			t.Fatal(err)
		}
	}
	all := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	until(t, 10*time.Second, "them", func() bool { return all() == 5 })
	want := map[string]string{"b t-1": "tr-5@a", "c t-2": "tr-5@b", "a t-3": "tr-5", "a t-4": "tr-6@b", "a t-5": "tr-5@b"}
	if !maps.Equal(got, want) {
		t.Errorf("the traces are %v, and should be %v", got, want)
	}
}
