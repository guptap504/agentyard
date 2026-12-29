package ui

import "github.com/egoist/mygo/internal/platform"

// What a view that shows web pages needs of the window. (agentyard)

// keyHearer is a TextClient that hears each key pressed (down) or let go of
// before the input method, which may keep it: a page is told of both. Only
// Linux says so.
type keyHearer interface {
	KeyComes(ev KeyEvent, down bool)
}

func (e *engine) keyComes(ev platform.SurfaceEvent) {
	c, ok := e.editor().(textClient)
	if !ok {
		return
	}
	if h, ok := c.tc.(keyHearer); ok {
		k := KeyEvent{Key: Key(ev.Key), Code: KeyCode(ev.Code), Physical: Key(ev.PhysicalKey), Mods: Modifiers(ev.Mods), Repeat: ev.Repeat}
		e.handle(func() { h.KeyComes(k, ev.Kind == platform.KeyComes) })
	}
}

// RefreshRate is how often a second the window's display refreshes, 0 when it
// doesn't tell. (agentyard)
func (c *Context) RefreshRate() float32 {
	if h, ok := c.e.host.(refreshHost); ok {
		return h.refreshRate()
	}
	return 0
}
