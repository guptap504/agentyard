package term

import (
	"bytes"
	"context"
	"errors"
	"image"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"github.com/guptap504/agentyard/internal/rexattach"
)

// fakeRex is a window without a Rex: a terminal of its own that takes the
// program's output, whose snapshot starts each attach, as Rex's does.
type fakeRex struct {
	t   *testing.T
	src *terminal.Terminal

	mu       sync.Mutex
	noSnap   bool // refuse snapshots: paint as VT
	refuse   error
	o        *rexattach.Options // of the attach that runs
	end      chan result
	in       bytes.Buffer
	attaches int
	held     []bool
	sizes    [][2]int
	themes   []string
}

type result struct {
	res rexattach.Result
	err error
}

type idle struct{ c chan struct{} }

func (i idle) Read([]byte) (int, error)    { <-i.c; return 0, io.EOF }
func (i idle) Write(b []byte) (int, error) { return len(b), nil }
func (i idle) Close() error                { close(i.c); return nil }

func newFake(t *testing.T) *fakeRex {
	t.Helper()
	src, err := terminal.New(terminal.Options{Conn: idle{make(chan struct{})}, NoExitMessage: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	src.Resize(80, 24)
	return &fakeRex{t: t, src: src}
}

func (f *fakeRex) attach(ctx context.Context, o rexattach.Options) (rexattach.Result, error) {
	f.mu.Lock()
	f.attaches++
	if f.refuse != nil {
		defer f.mu.Unlock()
		return rexattach.Result{}, f.refuse
	}
	hold := func(on bool) {
		f.held = append(f.held, on)
		if on {
			f.resize(o)
			if o.Theme != nil {
				f.themes = append(f.themes, o.Theme.Scheme)
			}
		}
	}
	if !o.Unheld {
		hold(true)
	}
	c, r := f.src.Size()
	o.Resize(c, r)
	snap, err := f.src.EncodeSnapshot()
	if err != nil {
		f.t.Error(err)
	}
	if !f.noSnap {
		_, err = o.Snapshot(snap)
	}
	if f.noSnap || err != nil {
		o.Out.Write([]byte("\x1b[?1049l\x1b[H\x1b[2J\x1b[3J\x1b[H"))
		o.Out.Write(f.src.Snapshot())
	}
	end := make(chan result, 1)
	f.o, f.end = &o, end
	f.mu.Unlock()
	go func() {
		b := make([]byte, 4096)
		for {
			n, err := o.In.Read(b)
			f.mu.Lock()
			f.in.Write(b[:n])
			f.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		f.mu.Lock()
		f.o = nil
		f.mu.Unlock()
		if !o.Keep {
			o.Out.Write([]byte(rexattach.ResetModes))
		}
	}()
	for {
		select {
		case <-o.Resized:
			f.mu.Lock()
			f.resize(o)
			f.mu.Unlock()
		case on := <-o.Own:
			f.mu.Lock()
			hold(on)
			f.mu.Unlock()
		case th := <-o.Retheme:
			f.mu.Lock()
			f.themes = append(f.themes, th.Scheme)
			f.mu.Unlock()
		case r := <-end:
			return r.res, r.err
		case <-ctx.Done():
			return rexattach.Result{Reason: "interrupted"}, ctx.Err()
		}
	}
}

// resize gives the window the attach's size; f.mu is held.
func (f *fakeRex) resize(o rexattach.Options) {
	c, r, _ := o.Size()
	cw, ch := o.CellSize()
	f.sizes = append(f.sizes, [2]int{c, r})
	f.src.ResizePixels(c, r, cw, ch)
	if f.o != nil {
		o.Resize(c, r)
	}
}

// program writes b as the program does.
func (f *fakeRex) program(b string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.src.Feed([]byte(b))
	if f.o != nil {
		f.o.Out.Write([]byte(b))
	}
}

// drop ends the attach, which Rex survives.
func (f *fakeRex) drop() { f.finish(result{err: errors.New("lost the connection to Rex")}) }

func (f *fakeRex) finish(r result) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.o == nil {
		f.t.Error("no attach to end")
		return
	}
	f.end <- r
}

func (f *fakeRex) setRefuse(err error) { f.mu.Lock(); f.refuse = err; f.mu.Unlock() }

func (f *fakeRex) take() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.in.String()
	f.in.Reset()
	return s
}

// opts are the running attach's.
func (f *fakeRex) opts() rexattach.Options { f.mu.Lock(); defer f.mu.Unlock(); return *f.o }

func get[T any](f *fakeRex, v func() T) T { f.mu.Lock(); defer f.mu.Unlock(); return v() }

// rig is a terminal on a fake window, in a view.
type rig struct {
	*Terminal
	t    *testing.T
	f    *fakeRex
	tt   *ui.Tester
	show *ui.Signal[bool]

	mu     sync.Mutex
	states []State
	titles []string
}

func start(t *testing.T, f *fakeRex, mod func(*Options)) *rig {
	t.Helper()
	r := &rig{t: t, f: f}
	o := Options{
		Target: func(context.Context) (Target, error) { return Target{Addr: "fake", Session: "s", Window: "w"}, nil },
		Dark:   true, Attach: f.attach,
		OnState: func(s State, _ string) { r.mu.Lock(); r.states = append(r.states, s); r.mu.Unlock() },
		OnTitle: func(s string) { r.mu.Lock(); r.titles = append(r.titles, s); r.mu.Unlock() },
	}
	if mod != nil {
		mod(&o)
	}
	term, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.Terminal = term
	r.tt = ui.NewTester(func() {
		r.show = ui.NewSignal(true)
		ui.Show(r.show, func() { term.View().Focus() })
	}, 640, 400)
	r.tt.Frame()
	r.tt.Frame()
	t.Cleanup(func() {
		term.Close()
		r.tt.Close()
		select {
		case <-term.Done():
		case <-time.After(5 * time.Second):
			t.Error("the attach didn't end")
		}
	})
	return r
}

func (r *rig) wait(what string, ok func() bool) {
	r.t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			r.t.Fatalf("waited 5 s for %s", what)
		}
		r.tt.Frame()
	}
}

func (r *rig) live() {
	r.t.Helper()
	r.wait("the window", func() bool { return r.State() == Live })
}

func (r *rig) frame() { r.tt.Frame(); r.tt.Frame() }

func (r *rig) image() *image.RGBA { r.frame(); return r.tt.Image() }

// sent is what the program got, once it holds want.
func (r *rig) sent(want string) string {
	r.t.Helper()
	got := ""
	r.wait("the program to get "+strings.ToValidUTF8(want, "?"), func() bool { got += r.f.take(); return strings.Contains(got, want) })
	return got
}

// quiet is what the program gets in a moment with nothing meant to be sent.
func (r *rig) quiet() string {
	r.frame()
	time.Sleep(60 * time.Millisecond)
	return r.f.take()
}

func (r *rig) sawStates() []State {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.states)
}

func quick(t *testing.T) {
	a, b, c, d := retryMin, retryMax, goneWait, burstGap
	retryMin, retryMax, goneWait, burstGap = 5*time.Millisecond, 40*time.Millisecond, 150*time.Millisecond, 0
	t.Cleanup(func() { retryMin, retryMax, goneWait, burstGap = a, b, c, d })
}
