package linktest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

// The largest message that's taken arrives, whole, as does the one below it;
// the one above is refused where it's sent, at once and by name, and the link
// doesn't notice. Where that is, is found by trying.
func TestTheSizeCap(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	b.start()
	a.start()
	linked(t, a, b)
	at := time.Now()
	id, over := 0, 0 // over: how much more than its text a message is
	try := func(size int) bool {
		id++
		m := msg{"a", "b", "task", fmt.Sprintf("t-%03d", id), "web → api: " + strings.Repeat("x", size)}
		err := send(a.link(), m)
		var big *link.ErrTooLarge
		switch {
		case err == nil:
			a.book.mu.Lock()
			a.posts = append(a.posts, m) // it's to arrive
			a.book.mu.Unlock()
			return true
		case !errors.As(err, &big):
			t.Fatalf("%d bytes: %v", size, err)
		case !strings.Contains(err.Error(), "MiB"):
			t.Errorf("%d bytes: %v", size, err)
		}
		over = big.Size - size
		return false
	}
	lo, hi := link.MaxMessage-4096, link.MaxMessage+1
	if try(hi) || try(50<<20) {
		t.Fatalf("the cap isn't about MaxMessage, %d", link.MaxMessage)
	}
	try(hi)
	for what, err := range map[string]error{
		"reply":  a.link().SendReply("b", link.ReplyParams{TaskID: "t-9", Status: "completed", Summary: strings.Repeat("x", 17<<20)}),
		"cancel": a.link().SendCancel("b", "t-9", strings.Repeat("x", 17<<20)),
	} {
		if _, ok := errors.AsType[*link.ErrTooLarge](err); !ok {
			t.Errorf("a %s of 17 MiB: %v", what, err)
		}
	}
	a.task("b", "t-small", "hello")
	n.settle(t)
	if d := a.downs("b", at) + b.downs("a", at); d > 0 {
		t.Errorf("the link went down %d times over what was refused", d)
	}
	if !try(lo) {
		t.Fatalf("%d bytes weren't taken, and MaxMessage is %d", lo, link.MaxMessage)
	}
	for guess := link.MaxMessage - over; hi-lo > 1; guess++ {
		mid := (lo + hi) / 2
		if guess > lo && guess < hi {
			mid = guess
		}
		if try(mid) {
			lo = mid
		} else {
			hi = mid
		}
	}
	// Six bytes each on the way: what counts is what's sent.
	if err := send(a.link(), msg{"a", "b", "task", "t-esc", "web → api: " + strings.Repeat("\x01", link.MaxMessage/3)}); err != nil {
		if _, ok := errors.AsType[*link.ErrTooLarge](err); !ok {
			t.Error(err)
		}
	} else {
		t.Log("control characters take no more room than others")
		a.posts = append(a.posts, msg{"a", "b", "task", "t-esc", "web → api: " + strings.Repeat("\x01", link.MaxMessage/3)})
	}
	n.settle(t)
	t.Logf("the largest text is %d bytes, %d under MaxMessage", lo, link.MaxMessage-lo)
}

// An answer that's too large to send is an error for who asked, not a wait
// for what never comes.
func TestAnswerOverTheCap(t *testing.T) {
	t.Parallel()
	whole(t)
	_, a, b := pair(t)
	b.ask = func(context.Context, string) (any, error) { return strings.Repeat("x", 17<<20), nil }
	b.start()
	a.start()
	linked(t, a, b)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if r, err := a.link().Control(ctx, "b", link.ControlParams{Method: "files"}); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("%d bytes: %v", len(r), err)
	} else {
		t.Log(err)
	}
}

var odd = []string{
	"", " ", ".", "..", "*", ">", "a.b", "web.*", "$SYS.>", "_INBOX.x", "a b", "web/review#2", "тест", "评论", "🙂", "é", "e\u0301", "\u202egnp", "\u2028",
	"new\nline", "\r\n", "\t", "\x00", "\x1b[2J", "\"", "\\", "'; DROP TABLE link_outbox; --", "<script>", "%s%d", "@", "web@b", "null", strings.Repeat("long", 500),
}

// Names and texts arrive as they are, whatever is in them, and every other
// field with them.
func TestAllArrivesAsItWas(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	type seen struct {
		task   map[string]link.TaskParams
		cancel map[string]link.CancelParams
		reply  map[string]link.ReplyParams
	}
	got := seen{map[string]link.TaskParams{}, map[string]link.CancelParams{}, map[string]link.ReplyParams{}}
	b.raw = func(p any) {
		switch p := p.(type) {
		case link.TaskParams:
			got.task[p.TaskID] = p
		case link.CancelParams:
			got.cancel[p.TaskID] = p
		case link.ReplyParams:
			got.reply[p.TaskID] = p
		}
	}
	b.start()
	a.start()
	linked(t, a, b)
	var want seen
	want.task, want.cancel, want.reply = map[string]link.TaskParams{}, map[string]link.CancelParams{}, map[string]link.ReplyParams{}
	for i, s := range odd {
		id := fmt.Sprintf("t-%d%s", i, s) // as odd as the rest
		tp := link.TaskParams{TaskID: id, From: s, To: odd[len(odd)-1-i], Text: s + "\n" + s, Trace: link.Trace{Local: fmt.Sprint("tr-", i)}, Hop: i, TraceTasks: i * 3, ToolUseID: s, Created: time.Unix(1_800_000_000+int64(i), 123_456_789).UTC()}
		rp := link.ReplyParams{TaskID: id, RemoteID: "t-9" + s, Status: "completed", Summary: s, Error: s, TraceTasks: i,
			Artifacts: &wire.Artifacts{Files: []string{s, "b"}, Commit: s}}
		if err := errors.Join(a.link().SendTask("b", tp), a.link().SendCancel("b", id, s), a.link().SendReply("b", rp)); err != nil {
			t.Fatalf("%q: %v", s, err)
		}
		want.task[id], want.cancel[id], want.reply[id] = tp, link.CancelParams{TaskID: id, Why: s}, rp
	}
	until(t, 20*time.Second, "all to arrive", func() bool {
		b.book.mu.Lock()
		defer b.book.mu.Unlock()
		return len(b.got) == 3*len(odd)
	})
	until(t, 10*time.Second, "a to hear of them", func() bool { a.book.mu.Lock(); defer a.book.mu.Unlock(); return len(a.said) == 3*len(odd) })
	_ = n
	b.book.mu.Lock()
	defer b.book.mu.Unlock()
	for id, w := range want.task {
		g := got.task[id]
		if want := w.Trace.Local + "@a"; g.Trace.Local != want {
			t.Errorf("%q: the trace is %q, not %q", id, g.Trace.Local, want)
		}
		g.Key, g.Trace, w.Trace = "", link.Trace{}, link.Trace{}
		same(t, g, w)
		c, r := got.cancel[id], got.reply[id]
		c.Key, r.Key = "", ""
		same(t, c, want.cancel[id])
		same(t, r, want.reply[id])
	}
}

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		g, _ := json.Marshal(got)
		w, _ := json.Marshal(want)
		t.Errorf("it arrived as\n  %.600s, and was\n  %.600s", g, w)
	}
}
