//go:build windows || linux

package browser

import s "github.com/egoist/mygo/style"

// cursors are the app's for Chromium's (cef_cursor_type_t); the arrow for the
// rest.
var cursors = map[int]s.CursorShape{
	1: s.CursorCrosshair, 2: s.CursorPointer, 3: s.CursorText, 4: s.CursorWait, 5: s.CursorHelp,
	6: s.CursorResizeE, 7: s.CursorResizeN, 8: s.CursorResizeNESW, 9: s.CursorResizeNWSE, 10: s.CursorResizeS, 11: s.CursorResizeNWSE, 12: s.CursorResizeNESW,
	13: s.CursorResizeW, 14: s.CursorResizeNS, 15: s.CursorResizeEW, 16: s.CursorResizeNESW, 17: s.CursorResizeNWSE, 18: s.CursorResizeColumn, 19: s.CursorResizeRow,
	20: s.CursorAllScroll, 29: s.CursorMove, 30: s.CursorVerticalText, 31: s.CursorCell, 32: s.CursorContextMenu, 33: s.CursorAlias, 34: s.CursorProgress,
	35: s.CursorNoDrop, 36: s.CursorCopy, noCursor: s.CursorNone, 38: s.CursorNotAllowed, 39: s.CursorZoomIn, 40: s.CursorZoomOut, 41: s.CursorGrab, 42: s.CursorGrabbing,
}

func cursorOf(kind int) s.CursorShape {
	if c, ok := cursors[kind]; ok {
		return c
	}
	return s.CursorDefault
}
