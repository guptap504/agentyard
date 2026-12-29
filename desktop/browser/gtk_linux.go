package browser

import (
	"sync"

	"github.com/ebitengine/purego"
)

// What the app needs of GTK that MyGo doesn't tell. It has it loaded.
type gtk struct {
	display       func() uintptr
	seat          func(display uintptr) uintptr
	pointer, keys func(seat uintptr) uintptr
	modifiers     func(device uintptr) uint32
	caps          func(device uintptr) int32
	kind          func(object uintptr) string
}

var toolkit = sync.OnceValue(func() *gtk {
	g := &gtk{}
	lib, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_NOW|purego.RTLD_GLOBAL)
	if err != nil {
		return nil
	}
	for name, f := range map[string]any{
		"gdk_display_get_default": &g.display, "gdk_display_get_default_seat": &g.seat, "gdk_seat_get_pointer": &g.pointer, "gdk_seat_get_keyboard": &g.keys,
		"gdk_device_get_modifier_state": &g.modifiers, "gdk_device_get_caps_lock_state": &g.caps, "g_type_name_from_instance": &g.kind,
	} {
		purego.RegisterLibFunc(f, lib, name)
	}
	return g
})

func device(of func(*gtk) func(uintptr) uintptr) (*gtk, uintptr) {
	g := toolkit()
	if g == nil {
		return nil, 0
	}
	d := g.display()
	if d == 0 {
		return g, 0
	}
	s := g.seat(d)
	if s == 0 {
		return g, 0
	}
	return g, of(g)(s)
}

// pressing reports whether the mouse holds something in a window of the app's.
func pressing() bool {
	g, mouse := device(func(g *gtk) func(uintptr) uintptr { return g.pointer })
	return mouse != 0 && g.modifiers(mouse)&(1<<8) != 0 // GDK_BUTTON1_MASK
}

func capsLock() bool {
	g, keyboard := device(func(g *gtk) func(uintptr) uintptr { return g.keys })
	return keyboard != 0 && g.caps(keyboard) != 0
}

// wayland reports whether the app's windows are on a Wayland compositor, and not
// on an X server.
func wayland() bool {
	g := toolkit()
	if g == nil {
		return false
	}
	d := g.display()
	return d != 0 && g.kind(d) == "GdkWaylandDisplay"
}
