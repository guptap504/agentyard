package browser

import (
	"unsafe"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func cefFlags(mods ui.Modifiers) uint32 {
	var m uint32
	for bit, x := range map[ui.Modifiers]uint32{ui.Shift: cefShift, ui.Ctrl: cefControl, ui.Alt: cefAlt, ui.Super: cefCommand} {
		if mods&bit != 0 {
			m |= x
		}
	}
	if r, _, _ := getKeyState.Call(vkCapital); r&1 != 0 {
		m |= cefCaps
	}
	return m
}

const (
	vkReturn, vkPause, vkCapital, vkNumLock = 0x0d, 0x13, 0x14, 0x90

	extended = 0x100
)

// scans are the scan codes of keys by their place, as a PC's keyboard sends
// them, with extended for those after an E0. ui has the place alone, and
// Chromium wants the message that Windows sent.
var scans = func() map[ui.KeyCode]uint32 {
	m := map[ui.KeyCode]uint32{
		ui.CodeEnter: 0x1c, ui.CodeEscape: 0x01, ui.CodeBackspace: 0x0e, ui.CodeTab: 0x0f, ui.CodeSpace: 0x39, ui.CodeMinus: 0x0c, ui.CodeEqual: 0x0d,
		ui.CodeBracketLeft: 0x1a, ui.CodeBracketRight: 0x1b, ui.CodeBackslash: 0x2b, ui.CodeSemicolon: 0x27, ui.CodeQuote: 0x28, ui.CodeBackquote: 0x29,
		ui.CodeComma: 0x33, ui.CodePeriod: 0x34, ui.CodeSlash: 0x35, ui.CodeCapsLock: 0x3a, ui.CodeF11: 0x57, ui.CodeF12: 0x58,
		ui.CodePrintScreen: extended | 0x37, ui.CodeScrollLock: 0x46, ui.CodePause: 0x45, ui.CodeInsert: extended | 0x52, ui.CodeHome: extended | 0x47,
		ui.CodePageUp: extended | 0x49, ui.CodeDelete: extended | 0x53, ui.CodeEnd: extended | 0x4f, ui.CodePageDown: extended | 0x51,
		ui.CodeArrowRight: extended | 0x4d, ui.CodeArrowLeft: extended | 0x4b, ui.CodeArrowDown: extended | 0x50, ui.CodeArrowUp: extended | 0x48,
		ui.CodeNumLock: extended | 0x45, ui.CodeNumpadDivide: extended | 0x35, ui.CodeNumpadMultiply: 0x37, ui.CodeNumpadSubtract: 0x4a, ui.CodeNumpadAdd: 0x4e,
		ui.CodeNumpadEnter: extended | 0x1c, ui.CodeNumpad1: 0x4f, ui.CodeNumpad2: 0x50, ui.CodeNumpad3: 0x51, ui.CodeNumpad4: 0x4b, ui.CodeNumpad5: 0x4c,
		ui.CodeNumpad6: 0x4d, ui.CodeNumpad7: 0x47, ui.CodeNumpad8: 0x48, ui.CodeNumpad9: 0x49, ui.CodeNumpad0: 0x52, ui.CodeNumpadDecimal: 0x53,
		ui.CodeIntlBackslash: 0x56, ui.CodeContextMenu: extended | 0x5d, ui.CodeNumpadEqual: 0x59, ui.CodeF24: 0x76, ui.CodeNumpadComma: 0x7e,
		ui.CodeIntlRo: 0x73, ui.CodeKanaMode: 0x70, ui.CodeIntlYen: 0x7d, ui.CodeConvert: 0x79, ui.CodeNonConvert: 0x7b,
		ui.CodeControlLeft: 0x1d, ui.CodeShiftLeft: 0x2a, ui.CodeAltLeft: 0x38, ui.CodeSuperLeft: extended | 0x5b,
		ui.CodeControlRight: extended | 0x1d, ui.CodeShiftRight: 0x36, ui.CodeAltRight: extended | 0x38, ui.CodeSuperRight: extended | 0x5c,
		ui.CodeAudioVolumeMute: extended | 0x20, ui.CodeAudioVolumeUp: extended | 0x30, ui.CodeAudioVolumeDown: extended | 0x2e,
	}
	for i, x := range []uint32{0x1e, 0x30, 0x2e, 0x20, 0x12, 0x21, 0x22, 0x23, 0x17, 0x24, 0x25, 0x26, 0x32, 0x31, 0x18, 0x19, 0x10, 0x13, 0x1f, 0x14, 0x16, 0x2f, 0x11, 0x2d, 0x15, 0x2c} {
		m[ui.CodeKeyA+ui.KeyCode(i)] = x
	}
	for i := range uint32(10) {
		m[ui.CodeDigit1+ui.KeyCode(i)] = 0x02 + i
		m[ui.CodeF1+ui.KeyCode(i)] = 0x3b + i
		m[ui.CodeF13+ui.KeyCode(i)] = 0x64 + i
	}
	m[ui.CodeF23] = 0x6e
	return m
}()

// numpad is what the keypad's keys are while Num Lock is on, from 7 (0x47).
var numpad = [...]int{0x67, 0x68, 0x69, 0, 0x64, 0x65, 0x66, 0, 0x61, 0x62, 0x63, 0x60, 0x6e}

// keyOf is a key as the message of Windows has it: its virtual key, by the
// user's layout, and the message's lParam.
func keyOf(ev ui.KeyEvent, down bool) (vk, native int) {
	scan := scans[ev.Code]
	full := uintptr(scan & 0xff)
	if scan&extended != 0 {
		full |= 0xe000
	}
	r, _, _ := mapVirtualKey.Call(full, 3) // MAPVK_VSC_TO_VK_EX
	vk = int(r)
	switch {
	case ev.Code == ui.CodePause:
		vk = vkPause
	case ev.Code == ui.CodeNumLock:
		vk = vkNumLock
	case scan >= 0x47 && scan <= 0x53 && numpad[scan-0x47] != 0 && ev.Mods&ui.Shift == 0:
		if on, _, _ := getKeyState.Call(vkNumLock); on&1 != 0 {
			vk = numpad[scan-0x47]
		}
	case vk >= 0xa0 && vk <= 0xa5: // the left and the right of Shift, Ctrl and Alt
		vk = 0x10 + (vk-0xa0)/2
	}
	l := uint32(1) | (scan&0xff)<<16 | (scan&extended)<<16
	if ev.Mods&ui.Alt != 0 {
		l |= 1 << 29
	}
	if ev.Repeat || !down {
		l |= 1 << 30
	}
	if !down {
		l |= 1 << 31
	}
	return vk, int(full)
}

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
