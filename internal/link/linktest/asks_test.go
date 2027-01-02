package linktest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/link"
	"github.com/guptap504/agentyard/internal/wire"
)

// What's asked and answered, and kept nowhere: control (of a host by the one
// that dials it), login and browse (the other way).

// three are a and c, which both dial b.
func three(t *testing.T) (n *network, a, b, c *daemon) {
	t.Helper()
	n = newNetwork()
	return n, n.add(t, "a", ">b"), n.add(t, "b", "a", "c"), n.add(t, "c", ">b")
}

func control(ctx context.Context, d *daemon, host, what string) (string, error) {
	p, _ := json.Marshal(what)
	raw, err := d.link().Control(ctx, host, link.ControlParams{Method: "open", Params: p})
	var s string
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	return s, err
}

func answerWith(s string) func(context.Context, string) (any, error) {
	return func(context.Context, string) (any, error) { return s, nil }
}

var aCall = wire.BrowseCall{Agent: "web", Method: wire.MethodBrowserOpen}

// Each gets the answer to what it asked, however many ask at once, and both
// hosts' at the same time.
func TestManyAskAtOnce(t *testing.T) {
	t.Parallel()
	_, a, b, c := three(t)
	b.ask = func(_ context.Context, what string) (any, error) {
		if strings.Contains(what, "7") {
			return nil, errors.New("no: " + what)
		}
		return "yes: " + what, nil
	}
	for _, d := range []*daemon{b, a, c} {
		d.start()
	}
	linked(t, a, b)
	linked(t, c, b)
	var wg sync.WaitGroup
	for i := range pick(100, 400, 3000) {
		d := []*daemon{a, c}[i%2]
		wg.Go(func() {
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			s, err := control(ctx, d, "b", fmt.Sprint(i))
			if err != nil {
				s = err.Error()
			}
			want := fmt.Sprintf("yes: control %s open %q", d.name, fmt.Sprint(i))
			if strings.Contains(want, "7") {
				want = "no" + want[3:]
			}
			if s != want {
				t.Errorf("the answer is %q, not %q", s, want)
			}
		})
	}
	wg.Wait()
}

// Who asks may say so: only a host that dials is its agents' owner, and only
// one that's dialled may use the dialler's logins and browser.
func TestWhoMayAsk(t *testing.T) {
	t.Parallel()
	n, a, b, c := three(t)
	var asked sync.Map
	for _, d := range []*daemon{a, b, c} {
		d.ask = func(_ context.Context, what string) (any, error) {
			asked.Store(d.name+" "+what, true)
			return "x-" + d.name, nil
		}
		d.start()
	}
	linked(t, a, b)
	linked(t, c, b)
	_ = n
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if s, err := control(ctx, a, "b", "x"); err != nil || s != "x-b" {
		t.Errorf("a's control of b: %q, %v", s, err)
	}
	if _, err := control(ctx, b, "a", "x"); err == nil {
		t.Error("b controls a, which dials it")
	}
	if _, err := control(ctx, a, "c", "x"); err == nil {
		t.Error("a controls c, which it has no link with")
	}
	for _, host := range []string{"a", "c"} {
		if r, from, err := b.link().Login(ctx, host, link.LoginParams{Harness: "h"}); err != nil || from != host || r.AccessToken != "x-"+host {
			t.Errorf("b has %v of %s's login from %q: %v", r, host, from, err)
		}
		if r, from, err := b.link().Browse(ctx, host, aCall); err != nil || from != host || r.Text != "x-"+host {
			t.Errorf("b has %v of %s's browser from %q: %v", r, host, from, err)
		}
	}
	for _, d := range []*daemon{a, c} {
		if _, _, err := d.link().Login(ctx, "", link.LoginParams{Harness: "h"}); !errors.Is(err, link.ErrAway) {
			t.Errorf("%s asks the host that it dials for a login: %v", d.name, err)
		}
		if _, _, err := d.link().Browse(ctx, "b", aCall); !errors.Is(err, link.ErrNoApp) {
			t.Errorf("%s asks the host that it dials for its browser: %v", d.name, err)
		}
	}
	for _, no := range []string{"b login", "b browse", "a control", "c control"} {
		asked.Range(func(k, _ any) bool {
			if strings.HasPrefix(k.(string), no) {
				t.Errorf("it came to %q", k)
			}
			return true
		})
	}
}

// Who asks gets its answer or an error when its time is up, when it no longer
// wants to know, and when the line ends: never later, and never another's.
func TestAskedInVain(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	quickly(a, b)
	gate := make(chan struct{})
	var in, out atomic.Int64
	hang := func(ctx context.Context, what string) (any, error) {
		if strings.Contains(what, "quick") {
			return "quick", nil
		}
		in.Add(1)
		defer out.Add(1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gate:
			return "late", nil
		}
	}
	a.ask, b.ask = hang, hang
	a.start()
	b.start()
	linked(t, a, b)
	ready := func() { // both ways, on one line: each end may still take the last one for good
		t.Helper()
		until(t, 10*time.Second, "both to be answered", func() bool {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			_, err := control(ctx, a, "b", "quick")
			_, _, err2 := b.link().Login(ctx, "", link.LoginParams{Harness: "quick"})
			return err == nil && err2 == nil
		})
	}
	asks := map[string]func(context.Context) error{
		"control": func(ctx context.Context) error { _, err := control(ctx, a, "b", "x"); return err },
		"login": func(ctx context.Context) error {
			_, _, err := b.link().Login(ctx, "", link.LoginParams{Harness: "h"})
			return err
		},
		"browse": func(ctx context.Context) error { _, _, err := b.link().Browse(ctx, "a", aCall); return err },
	}
	soon := func(what string, want error, f func() error) {
		t.Helper()
		at := time.Now()
		err := f()
		if d := time.Since(at); err == nil || d > 2*time.Second || want != nil && !errors.Is(err, want) {
			t.Errorf("%s: %v after %s, not %v", what, err, d.Round(time.Millisecond), want)
		}
	}
	for what, ask := range asks {
		ready()
		up, no := context.DeadlineExceeded, context.Canceled
		if what == "login" {
			up, no = nil, nil // it's told as ErrAway, with the cause in words
		}
		soon(what+", time up", up, func() error {
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			defer cancel()
			return ask(ctx)
		})
		soon(what+", cancelled", no, func() error {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(50*time.Millisecond, cancel)
			return ask(ctx)
		})
		for _, end := range []string{"cut", "silent", "b stops"} {
			ready()
			var want error
			switch {
			case end == "b stops": // it may still say that it does
			case what == "control":
				want = link.ErrClosed // "it may have done this or not"
			case what == "login":
				want = link.ErrAway
			}
			done := make(chan struct{})
			soon(what+", "+end, want, func() error {
				was := in.Load()
				go func() {
					defer close(done)
					for in.Load() == was {
						time.Sleep(time.Millisecond)
					}
					switch end {
					case "cut":
						n.cut()
					case "silent":
						n.each("", "", (*line).mute)
					default:
						b.close()
						b.start()
					}
				}()
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				return ask(ctx)
			})
			<-done
		}
	}
	ready()
	if s, err := control(t.Context(), a, "b", "quick"); s != "quick" || err != nil {
		t.Errorf("after all that: %q, %v", s, err)
	}
	close(gate)
	until(t, 5*time.Second, "those asked to be let go", func() bool { return in.Load() == out.Load() })
	// With nobody there it's said at once.
	b.close()
	until(t, 5*time.Second, "a to notice", func() bool { return !a.up("b") })
	soon("control, b away", nil, func() error { _, err := control(t.Context(), a, "b", "x"); return err })
	a.close()
	b.start()
	soon("login, a away", link.ErrAway, func() error { _, _, err := b.link().Login(t.Context(), "", link.LoginParams{}); return err })
	soon("browse, a away", link.ErrNoApp, func() error { _, _, err := b.link().Browse(t.Context(), "a", aCall); return err })
}

// A session that's opened for somebody who no longer waits is let go there.
func TestAskerGone(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	gone := make(chan struct{})
	b.ask = func(ctx context.Context, _ string) (any, error) { <-ctx.Done(); close(gone); return nil, ctx.Err() }
	a.start()
	b.start()
	linked(t, a, b)
	go control(t.Context(), a, "b", "x")
	time.Sleep(100 * time.Millisecond)
	n.cut()
	select {
	case <-gone:
	case <-time.After(5 * time.Second):
		t.Error("the line is gone, and b is still at it")
	}
}

// A login is nowhere on a disk: not where it's from, nor where it went, also
// when it was asked for as the line broke.
func TestLoginsAreNotWritten(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	const secret = "made-up-login-5f1c9e"
	a.ask = func(context.Context, string) (any, error) { return secret, nil }
	b.reply = true
	a.start()
	b.start()
	linked(t, a, b)
	got := 0
	for i := range 40 {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		if i%8 == 7 {
			go n.cut()
		}
		if r, _, err := b.link().Login(ctx, "", link.LoginParams{Harness: "h"}); err == nil && r.AccessToken == secret {
			got++
		}
		cancel()
		a.task("b", fmt.Sprintf("t-%d", i), "hello")
	}
	if got == 0 {
		t.Error("b never had the login")
	}
	n.settle(t)
	a.close()
	b.close()
	for _, d := range []*daemon{a, b} {
		files := 0
		filepath.WalkDir(d.dir, func(p string, e fs.DirEntry, err error) error {
			if err != nil || !e.Type().IsRegular() {
				return nil
			}
			files++
			if raw, _ := os.ReadFile(p); strings.Contains(string(raw), secret) {
				t.Errorf("%s has the login", p)
			}
			return nil
		})
		if files == 0 {
			t.Errorf("%s has no files: this looks in the wrong place", d.dir)
		}
		if strings.Contains(d.log.tail(1e6), secret) {
			t.Errorf("%s's log has the login", d.name)
		}
	}
}

// Whether a host is given logins is what holds last, however often it changes
// and the line breaks, and a host that's let go of is told no.
func TestForwardsIsWhatHoldsLast(t *testing.T) {
	t.Parallel()
	n, a, b := pair(t)
	a.start()
	b.start()
	told := func() bool { b.book.mu.Lock(); defer b.book.mu.Unlock(); return b.told["a"] }
	until(t, 10*time.Second, "b to be told yes", told)
	for i := range 30 {
		a.forwards.Store(i%2 == 0) // the last is no
		a.link().ForwardsChanged()
		if i%5 == 0 {
			n.cut()
		}
		time.Sleep(time.Duration(i%4) * 3 * time.Millisecond)
	}
	until(t, 10*time.Second, "b to be told no", func() bool { return a.up("b") && !told() })
	time.Sleep(200 * time.Millisecond)
	if told() {
		t.Error("b was told yes after that")
	}
	a.forwards.Store(true)
	a.link().ForwardsChanged()
	until(t, 10*time.Second, "b to be told yes again", told)
	a.setHosts()
	until(t, 10*time.Second, "b, let go of, to be told no", func() bool { return !told() })
}
