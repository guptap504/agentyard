//go:build windows || linux

package main

// look makes pages that ask see a dark or a light system, whatever the
// system's own is.
func (e *engine) look(dark bool) {
	e.dark = dark
	for _, p := range e.pages {
		e.looks(p)
	}
}

// looks tells a page. CEF has a setting only for its own windows, so it's the
// DevTools protocol's. That one leaves out frames from other sites, which have
// what the engine started with (switches), until they're told apart
// (watch_linux.go).
func (e *engine) looks(p *page) { e.looksIn(p, "") }

func (e *engine) looksIn(p *page, session string) {
	type feature struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	f := feature{"prefers-color-scheme", "light"}
	if e.dark {
		f.Value = "dark"
	}
	p.sendTo(session, "Emulation.setEmulatedMedia", map[string]any{"features": []feature{f}})
}

// notched is a turn of a mouse's wheel with Ctrl. The page hears of it, as of a
// pinch, and if it does nothing with it, it gets larger or smaller.
func (e *engine) notched(p *page, dy int) {
	if p.notch != 0 || dy == 0 {
		return // one is asked about
	}
	p.notch = 1
	if dy < 0 {
		p.notch = -1
	}
	p.notches++
	n := p.notches
	e.unanswered(p, func() bool { return p.notch != 0 && p.notches == n })
}
