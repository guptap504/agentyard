package agent

import "github.com/egoist/mygo/ui"

// changed runs fn as get's value changes, and not at first as ui.Watch does.
func changed[T comparable](get func() T, fn func(now T)) {
	first := true
	ui.Watch(get, func(now, _ T) {
		if first {
			first = false
			return
		}
		fn(now)
	})
}

// follow is a control's signal: it shows get, and set hears the user.
func follow[T comparable](get func() T, set func(T)) *ui.Signal[T] {
	v := ui.NewSignal(ui.Untrack(get))
	ui.Watch(get, func(now, _ T) { v.Set(now) })
	ui.Watch(v.Get, func(now, _ T) {
		if now != ui.Untrack(get) {
			set(now)
		}
	})
	return v
}
