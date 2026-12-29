//go:build darwin || windows || linux

package browser

// CEF's flags (cef_event_flags_t).
const (
	cefCaps    = 1 << 0
	cefShift   = 1 << 1
	cefControl = 1 << 2
	cefAlt     = 1 << 3
	cefLeft    = 1 << 4
	cefMiddle  = 1 << 5
	cefRight   = 1 << 6
	cefCommand = 1 << 7 // or Windows' key
	cefKeypad  = 1 << 9
	cefRepeat  = 1 << 13
	cefPrecise = 1 << 14
)

const noCursor = 37 // a page's own (cef_cursor_type_t)
