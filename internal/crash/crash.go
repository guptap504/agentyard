// Package crash has a program outlive the panics of its goroutines, where it
// asked to (Handle), as the desktop app does: one becomes an error, and the
// program hears of it. Where it didn't, as in the CLI and the daemon, all of
// this is a plain call or a plain go, and a panic ends the process as ever.
//
// Nothing takes Go's fatal errors (two goroutines writing one map, no
// memory) or a crash in a system's library.
package crash

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync/atomic"
	"time"
)

// Error is a panic: what it was with, and the stack where it happened.
type Error struct {
	Value any
	Stack []byte
}

func (e *Error) Error() string { return "agentyard hit a bug: " + Line(e.Value) }

// Unwrap is Value when that's an error.
func (e *Error) Unwrap() error {
	err, _ := e.Value.(error)
	return err
}

// Line is what a panic was with, in one line of at most 300 characters.
func Line(v any) string {
	r := []rune(fmt.Sprint(v)) // which takes a panic of its String
	for i, c := range r {
		if c < ' ' || c == 0x7f {
			r[i] = ' '
		}
	}
	if len(r) > 300 {
		r = append(r[:299], '…')
	}
	return string(r)
}

var handler atomic.Pointer[func(*Error, bool)]

// Handle has fn hear of every panic from now on, on the goroutine it
// happened on, and the goroutine go on; nil ends that. told says that who
// started the work gets the error too, and tells the user.
func Handle(fn func(e *Error, told bool)) {
	if fn == nil {
		handler.Store(nil)
		return
	}
	handler.Store(&fn)
}

// Do runs fn and returns its error, which is an *Error if it panicked.
func Do(fn func() error) error { return do(fn, true) }

func do(fn func() error, told bool) (err error) {
	defer func() {
		h := handler.Load() // now, not as fn began: it may run for long
		if h == nil {
			return // it goes on, its stack whole
		}
		if v := recover(); v != nil {
			e, ok := v.(*Error)
			if !ok {
				e = &Error{v, debug.Stack()}
			}
			tell(*h, e, told)
			err = e
		}
	}()
	return fn()
}

func tell(h func(*Error, bool), e *Error, told bool) {
	defer func() { _ = recover() }()
	h(e, told)
}

// Run runs fn, and is false if it panicked.
func Run(fn func()) bool { return do(func() error { fn(); return nil }, false) == nil }

// Go is go fn().
func Go(fn func()) { go Run(fn) }

// AfterFunc is time.AfterFunc.
func AfterFunc(d time.Duration, fn func()) *time.Timer {
	return time.AfterFunc(d, func() { Run(fn) })
}

// The wait before Keep starts a loop again, doubling; one that ran for
// keepMax starts it over.
var keepMin, keepMax = time.Second, time.Minute

// Keep runs fn, which goes on until ctx ends, again after a panic: a loop
// that the app needs.
func Keep(ctx context.Context, fn func()) {
	wait := keepMin
	for ctx.Err() == nil {
		began := time.Now()
		if Run(fn) {
			return
		}
		if time.Since(began) > keepMax {
			wait = keepMin
		}
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
		}
		wait = min(2*wait, keepMax)
	}
}
