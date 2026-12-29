package browser

import "github.com/egoist/mygo/ui"

func cefFlags(mods ui.Modifiers) uint32 {
	var m uint32
	for bit, x := range map[ui.Modifiers]uint32{ui.Shift: cefShift, ui.Ctrl: cefControl, ui.Alt: cefAlt, ui.Super: cefCommand} {
		if mods&bit != 0 {
			m |= x
		}
	}
	if capsLock() {
		m |= cefCaps
	}
	return m
}

const vkProcess = 0xe5 // a key that the input method has

// place is a key by its place: its code in Linux (input-event-codes.h) and
// what Windows calls it on an American keyboard, which is what pages are told
// (keyCode).
type place struct{ code, vk int }

var places = func() map[ui.KeyCode]place {
	m := map[ui.KeyCode]place{
		ui.CodeEscape: {1, 0x1b}, ui.CodeMinus: {12, 0xbd}, ui.CodeEqual: {13, 0xbb}, ui.CodeBackspace: {14, 0x08}, ui.CodeTab: {15, 0x09},
		ui.CodeBracketLeft: {26, 0xdb}, ui.CodeBracketRight: {27, 0xdd}, ui.CodeEnter: {28, 0x0d}, ui.CodeSemicolon: {39, 0xba}, ui.CodeQuote: {40, 0xde},
		ui.CodeBackquote: {41, 0xc0}, ui.CodeBackslash: {43, 0xdc}, ui.CodeComma: {51, 0xbc}, ui.CodePeriod: {52, 0xbe}, ui.CodeSlash: {53, 0xbf},
		ui.CodeSpace: {57, 0x20}, ui.CodeCapsLock: {58, 0x14}, ui.CodeF11: {87, 0x7a}, ui.CodeF12: {88, 0x7b},
		ui.CodeControlLeft: {29, 0x11}, ui.CodeShiftLeft: {42, 0x10}, ui.CodeAltLeft: {56, 0x12}, ui.CodeSuperLeft: {125, 0x5b},
		ui.CodeControlRight: {97, 0x11}, ui.CodeShiftRight: {54, 0x10}, ui.CodeAltRight: {100, 0x12}, ui.CodeSuperRight: {126, 0x5c},
		ui.CodeHome: {102, 0x24}, ui.CodeArrowUp: {103, 0x26}, ui.CodePageUp: {104, 0x21}, ui.CodeArrowLeft: {105, 0x25}, ui.CodeArrowRight: {106, 0x27},
		ui.CodeEnd: {107, 0x23}, ui.CodeArrowDown: {108, 0x28}, ui.CodePageDown: {109, 0x22}, ui.CodeInsert: {110, 0x2d}, ui.CodeDelete: {111, 0x2e},
		ui.CodePrintScreen: {99, 0x2c}, ui.CodeScrollLock: {70, 0x91}, ui.CodePause: {119, 0x13}, ui.CodeContextMenu: {127, 0x5d},
		ui.CodeNumLock: {69, 0x90}, ui.CodeNumpadMultiply: {55, 0x6a}, ui.CodeNumpadSubtract: {74, 0x6d}, ui.CodeNumpadAdd: {78, 0x6b}, ui.CodeNumpadDivide: {98, 0x6f},
		ui.CodeNumpadEnter: {96, 0x0d}, ui.CodeNumpadDecimal: {83, 0x6e}, ui.CodeNumpadEqual: {117, 0xbb}, ui.CodeNumpadComma: {121, 0xc2},
		ui.CodeIntlBackslash: {86, 0xe2}, ui.CodeIntlRo: {89, 0xe2}, ui.CodeIntlYen: {124, 0xdc}, ui.CodeKanaMode: {93, 0x15}, ui.CodeConvert: {92, 0x1c}, ui.CodeNonConvert: {94, 0x1d},
		ui.CodeAudioVolumeMute: {113, 0xad}, ui.CodeAudioVolumeDown: {114, 0xae}, ui.CodeAudioVolumeUp: {115, 0xaf},
	}
	for i, x := range []int{30, 48, 46, 32, 18, 33, 34, 35, 23, 36, 37, 38, 50, 49, 24, 25, 16, 19, 31, 20, 22, 47, 17, 45, 21, 44} {
		m[ui.CodeKeyA+ui.KeyCode(i)] = place{x, 'A' + i}
	}
	for i := range 10 {
		m[ui.CodeDigit1+ui.KeyCode(i)] = place{2 + i, '0' + (i+1)%10}
		m[ui.CodeF1+ui.KeyCode(i)] = place{59 + i, 0x70 + i}
	}
	for i := range 12 {
		m[ui.CodeF13+ui.KeyCode(i)] = place{183 + i, 0x7c + i}
	}
	for i, x := range []int{79, 80, 81, 75, 76, 77, 71, 72, 73, 82} {
		m[ui.CodeNumpad1+ui.KeyCode(i)] = place{x, 0x60 + (i+1)%10}
	}
	return m
}()

// signs are what Windows calls the keys that type them.
var signs = map[ui.Key]int{
	ui.KeyMinus: 0xbd, ui.KeyEqual: 0xbb, ui.KeyComma: 0xbc, ui.KeyPeriod: 0xbe, ui.KeySlash: 0xbf, ui.KeySemicolon: 0xba, ui.KeyQuote: 0xde,
	ui.KeyBracketLeft: 0xdb, ui.KeyBracketRight: 0xdd, ui.KeyBackslash: 0xdc, ui.KeyBackquote: 0xc0,
}

// without are the keypad's keys while Num Lock is off.
var without = map[ui.Key]int{
	ui.KeyInsert: 0x2d, ui.KeyDelete: 0x2e, ui.KeyHome: 0x24, ui.KeyEnd: 0x23, ui.KeyPageUp: 0x21, ui.KeyPageDown: 0x22,
	ui.KeyLeft: 0x25, ui.KeyUp: 0x26, ui.KeyRight: 0x27, ui.KeyDown: 0x28,
}

// keyOf is a key as pages are told of it: what Windows calls it, by what it
// types on the user's layout, or else by its place; and the code that X11 has
// for it.
func keyOf(ev ui.KeyEvent, _ bool) (vk, native int) {
	at := places[ev.Code]
	vk, native = at.vk, at.code+8
	if ev.Code >= ui.CodeNumLock && ev.Code <= ui.CodeNumpadDecimal {
		if x, ok := without[ev.Key]; ok {
			vk = x
		}
		return vk, native
	}
	switch x, ok := signs[ev.Key]; {
	case ok:
		vk = x
	case ev.Key >= ui.KeyA && ev.Key <= ui.KeyZ:
		vk = 'A' + int(ev.Key-ui.KeyA)
	case ev.Key >= ui.Key0 && ev.Key <= ui.Key9:
		vk = '0' + int(ev.Key-ui.Key0)
	case ev.Key == ui.KeyEscape: // Caps Lock may be one
		vk = 0x1b
	}
	return vk, native
}
