package vt

// What agentyard's patches bind of the newer libghostty-vt: images'
// animations, placements relative to placeholder cells, and snapshots.

import (
	"errors"
	"runtime"
	"unsafe"
)

var fnAnimationTick, fnImageIterNew, fnImageIterFree, fnImageIterNext, fnImageIterGet,
	fnSnapshotNewBuf, fnSnapshotFree, fnSnapshotDecode, fnSnapshotEncode uintptr

// TickAnimations shows the frames of the images' animations due at now, in
// milliseconds, and returns when the next is due; false when none is.
func (t *Terminal) TickAnimations(now uint64) (next uint64, playing bool) {
	g := t.graphics()
	if g == 0 {
		return 0, false
	}
	playing = ok(call(fnAnimationTick, g, uintptr(now), uintptr(unsafe.Pointer(&next))))
	return next, playing
}

// RelativePlacements calls fn with the placements relative to another that
// show, those relative to placeholder cells too.
func (r *RenderState) RelativePlacements(fn func(Placement)) {
	var it uintptr
	if !ok(call(fnImageIterNew, 0, uintptr(unsafe.Pointer(&it)))) || it == 0 {
		return
	}
	defer call(fnImageIterFree, it)
	const rsDataImageIterator = 22
	if r.get(rsDataImageIterator, unsafe.Pointer(&it)) != nil {
		return
	}
	get := func(data int) int {
		var v int32 // every value read is 32 bits
		call(fnImageIterGet, it, uintptr(data), uintptr(unsafe.Pointer(&v)))
		return int(v)
	}
	for cbool(call(fnImageIterNext, it)) {
		if get(1) != 0 || get(19) != 1 { // not Kitty's, or not relative
			continue
		}
		fn(Placement{
			ImageID: uint32(get(2)), ID: uint32(get(18)), Visible: true, Z: int32(get(5)),
			Col: get(6), Row: get(7), Cols: get(8), Rows: get(9), XOffset: get(10), YOffset: get(11),
			Width: get(12), Height: get(13), SrcX: get(14), SrcY: get(15), SrcW: get(16), SrcH: get(17),
		})
	}
}

// Restore makes the terminal the one of a Ghostty snapshot, its effects
// kept. On an error it is as it was.
func (t *Terminal) Restore(snapshot []byte) error {
	if len(snapshot) == 0 {
		return errors.New("libghostty-vt: an empty snapshot")
	}
	var d, h uintptr
	var pin runtime.Pinner
	pin.Pin(&snapshot[0])
	defer pin.Unpin()
	if err := result(call(fnSnapshotNewBuf, 0, uintptr(unsafe.Pointer(&d)), uintptr(unsafe.Pointer(&snapshot[0])), uintptr(len(snapshot)))); err != nil {
		return err
	}
	err := result(call(fnSnapshotDecode, d, uintptr(unsafe.Pointer(&h))))
	call(fnSnapshotFree, d)
	if err != nil {
		return err
	}
	call(fnTerminalFree, t.h)
	t.h = h
	t.hook()
	return nil
}

// EncodeSnapshot returns the terminal as a Ghostty snapshot, for Restore:
// between sequences only, not inside one.
func (t *Terminal) EncodeSnapshot() ([]byte, error) {
	var n uintptr
	call(fnSnapshotEncode, t.h, 0, 0, uintptr(unsafe.Pointer(&n)))
	if n == 0 {
		return nil, errors.New("libghostty-vt: no snapshot")
	}
	b := make([]byte, n)
	err := result(call(fnSnapshotEncode, t.h, uintptr(unsafe.Pointer(&b[0])), n, uintptr(unsafe.Pointer(&n))))
	return b[:n], err
}
