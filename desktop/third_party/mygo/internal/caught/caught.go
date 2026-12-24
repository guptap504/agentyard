// Package caught hands the panics of the app's code to the app
// (ui.OnPanic), where it asked for them, in place of ending the process
// (agentyard).
package caught

import (
	"runtime/debug"
	"sync/atomic"
)

// Panic is a panic and the stack where it happened.
type Panic struct {
	Value any
	Stack []byte
}

var hook atomic.Pointer[func(Panic)]

// Set has fn hear of every panic from now on, on the goroutine it happened
// on; nil has them go on, as without a hook.
func Set(fn func(Panic)) {
	if fn == nil {
		hook.Store(nil)
		return
	}
	hook.Store(&fn)
}

// On reports whether the app hears of panics.
func On() bool { return hook.Load() != nil }

// Do runs fn. With a hook, a panic of fn ends there: the hook hears of it
// and Do returns it. Without one the panic goes on with its stack
// whole.
func Do(fn func()) (p *Panic) {
	start := seq.Load()
	defer func() {
		if !On() { // now, not as fn began: it may run for long
			return
		}
		// nil too as the goroutine ends (runtime.Goexit), which goes on.
		if v := recover(); v != nil {
			r := Recovered(v, start)
			p = &r
		}
	}()
	fn()
	return nil
}

// Start and Recovered are Do for a function that has a deferred one of its
// own: Start as it begins, and Recovered with what recover returned there,
// if not nil. The hook hears of it.
func Start() uint64 { return seq.Load() }

func Recovered(v any, start uint64) Panic {
	p := Panic{v, debug.Stack()}
	release(start)
	tell(p)
	return p
}

// tell tells the hook, if there is one. A panic of the hook itself has no
// one left to hear of it.
func tell(p Panic) {
	if h := hook.Load(); h != nil {
		defer func() { _ = recover() }()
		(*h)(p)
	}
}
