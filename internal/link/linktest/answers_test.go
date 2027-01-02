package linktest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

var errBusy = &wire.Error{Code: link.CodeBusy, Message: "busy: try again"}

// A busy host is asked again until it isn't, not in a rush, and what was sent
// is then taken once.
func TestBusyThenTaken(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	var calls atomic.Int64
	free := make(chan struct{})
	b.answer = func(_, _, id string) error {
		select {
		case <-free:
			return nil
		default:
			calls.Add(1)
			return errBusy
		}
	}
	a.start()
	b.start()
	linked(t, a, b)
	for i := range 5 {
		a.task("b", fmt.Sprintf("t-%d", i), "hello")
	}
	until(t, 10*time.Second, "b to be asked", func() bool { return calls.Load() > 0 })
	time.Sleep(time.Second)
	if k := calls.Load(); k > 200 {
		t.Errorf("b was asked %d times in a second", k)
	}
	n.cut() // the next line knows nothing of it
	b.close()
	b.start()
	if open, _ := n.open(); len(open) != 5 {
		t.Errorf("only %d are open while b is busy", len(open))
	}
	close(free)
	n.settle(t)
}

// A task that b is too busy for isn't overtaken by its own cancel, which
// would find nothing to cancel.
func TestBusyTaskStaysAheadOfItsCancel(t *testing.T) {
	t.Parallel()
	whole(t)
	n, a, b := pair(t)
	var asked atomic.Int64
	b.answer = func(_, what, _ string) error {
		if what == "task" && asked.Add(1) <= 2 {
			return errBusy
		}
		return nil
	}
	a.start()
	b.start()
	linked(t, a, b)
	a.task("b", "t-1", "hello")
	a.post(msg{"a", "b", "cancel", "t-1", "changed my mind"})
	n.settle(t)
}

// What a host refuses for good is told once to who sent it, in the host's
// words, and isn't asked again: not on the next line, nor after a stop.
func TestRefused(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	why := "web@a may not message api: \"ask\" <b>\nтест " + strings.Repeat("w", 3000)
	b.answer = func(_, what, id string) error {
		switch {
		case id == "t-plain":
			return errors.New("out of luck")
		case strings.HasSuffix(id, "-no"):
			return link.Refused("%s", why)
		}
		return nil
	}
	a.start()
	b.start()
	linked(t, a, b)
	a.task("b", "t-plain", "hello")
	a.task("b", "t-1-no", "hello")
	a.task("b", "t-2", "hello")
	a.post(msg{"a", "b", "cancel", "t-3-no", "changed my mind"})
	a.post(msg{"a", "b", "reply", "t-4-no", "failed t-9 sorry"})
	a.post(msg{"a", "b", "kill", "tr-5-no", ""})
	n.settle(t)
	for range 2 {
		n.cut()
		a.close()
		a.start()
		linked(t, a, b)
	}
	n.settle(t)
	a.book.mu.Lock()
	defer a.book.mu.Unlock()
	for what, want := range map[string]string{"task t-plain": "refused out of luck", "task t-1-no": "refused " + why, "cancel t-3-no": "refused " + why, "reply t-4-no": "refused " + why, "kill tr-5-no": "refused " + why, "task t-2": "ok"} {
		if how := a.said["b "+what]; len(how) != 1 || !strings.HasPrefix(how[0], want) {
			t.Errorf("of %s a heard %.300q", what, how)
		}
	}
}

// A daemon that takes its time over a task, longer than a silent line is
// given and through several lines and a stop of the sender, gets it once; and
// its link stays up, the other way goes on, and other hosts aren't held up.
func TestReceiverThatHangs(t *testing.T) {
	t.Parallel()
	n := newNetwork()
	a, b, c := n.add(t, "a", ">b"), n.add(t, "b", "a", "c"), n.add(t, "c", ">b")
	gate, entered := make(chan struct{}), make(chan struct{})
	var once, open sync.Once
	b.answer = func(host, _, id string) error {
		if host == "a" && id == "t-1" {
			once.Do(func() { close(entered) })
			<-gate
		}
		return nil
	}
	defer open.Do(func() { close(gate) })
	for _, d := range []*daemon{b, a, c} {
		d.start()
	}
	linked(t, a, b)
	linked(t, c, b)
	at := time.Now()
	a.task("b", "t-1", "takes long")
	a.post(msg{"a", "b", "cancel", "t-1", "too long"})
	a.task("b", "t-2", "and another")
	<-entered
	time.Sleep(time.Duration(pick(1, 5, 5)) * time.Second)
	if k := a.downs("b", at) + b.downs("a", at); k > 0 {
		t.Errorf("the link went down %d times while b was at it", k)
	}
	b.task("a", "t-3", "the other way")
	c.task("b", "t-4", "from another")
	until(t, 10*time.Second, "what has nothing to do with it", func() bool {
		open, _ := n.open()
		return !slices.ContainsFunc(open, func(s string) bool { return strings.Contains(s, "t-3") || strings.Contains(s, "t-4") })
	})
	for range 3 {
		n.each("a", "b", (*line).cut)
		time.Sleep(50 * time.Millisecond)
		linked(t, a, b)
	}
	a.close()
	a.start()
	linked(t, a, b)
	time.Sleep(quickDead)
	if *long > 0 {
		time.Sleep(45 * time.Second) // longer than what carries it may wait for an answer by itself
	}
	open.Do(func() { close(gate) })
	n.settle(t)
}

// A daemon can be stopped, and its host asked for a session, while it hangs
// over a task.
func TestAskedWhileItHangs(t *testing.T) {
	t.Parallel()
	whole(t)
	n, a, b := pair(t)
	gate, entered := make(chan struct{}), make(chan struct{}, 9)
	defer close(gate)
	b.answer = func(string, string, string) error { entered <- struct{}{}; <-gate; return nil }
	b.ask = func(context.Context, string) (any, error) { return "opened", nil }
	a.start()
	b.start()
	linked(t, a, b)
	_ = n
	a.task("b", "t-1", "takes long")
	<-entered
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if _, err := a.link().Control(ctx, "b", link.ControlParams{Method: "open"}); err != nil {
		t.Errorf("a session while b is at a task: %v", err)
	}
}
