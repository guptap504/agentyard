package main

import (
	"unsafe"

	"golang.org/x/sys/unix"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// What Chromium paints is its own again right after. It's copied into one of
// three of the page's, which the app shows in turn: one shows while the next
// is made, and one is spare. The app says when it's done with one.
//
// A picture is in memory shared with the app, or in the GPU's (gpu_linux.go).

type picture struct {
	file       int    // a memfd, or a DMA-BUF
	pix        []byte // as the app draws it: RGBA, wide pixels a row
	gpu        buffer // instead
	w, h       int    // of what's painted, in pixels
	wide, high int    // of the picture
	number     int32  // what the app knows it by; divided by three it leaves its place
	fresh      bool   // the app hasn't it yet
	out        bool   // the app has it on the screen, or will
}

type pictures struct {
	of     [3]picture
	missed bool // something was painted while all were out
}

var numbers int32 // of pictures so far

func startGPU() error { return nil } // once there's a page (tries)

const step = 256

// room is a picture's side for n pixels. Making one takes longer than drawing
// it: a window that's resized would have one for every size.
func room(n int) int { return (n + step - 1) / step * step }

// next is a picture that the app doesn't show, or nil.
func (ps *pictures) next(w, h int, inGPU bool) *picture {
	if w <= 0 || h <= 0 {
		return nil
	}
	for i := range ps.of {
		p := &ps.of[i]
		if p.out {
			continue
		}
		if wide, high := room(w), room(h); p.number == 0 || p.wide != wide || p.high != high || inGPU != (p.pix == nil) {
			p.free()
			var err error
			if inGPU {
				p.gpu, p.file, err = gpu.make(wide, high)
			} else {
				err = p.make(wide, high)
			}
			if err != nil {
				once("a picture: " + err.Error())
				p.free()
				return nil
			}
			numbers++
			p.number, p.fresh, p.wide, p.high = numbers*int32(len(ps.of))+int32(i), true, wide, high
		}
		p.w, p.h, p.out = w, h, true
		return p
	}
	ps.missed = true
	return nil
}

func (p *picture) make(wide, high int) error {
	size := wide * high * 4
	var err error
	if p.file, err = unix.MemfdCreate("agentyard page", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING); err != nil {
		p.file = 0
		return err
	}
	if err := unix.Ftruncate(p.file, int64(size)); err != nil {
		return err
	}
	// The app reads it, and would end if it got shorter meanwhile.
	if _, err := unix.FcntlInt(uintptr(p.file), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_SEAL); err != nil {
		return err
	}
	if p.pix, err = unix.Mmap(p.file, 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED); err != nil {
		return err
	}
	return nil
}

// draw copies w by h pixels into the next picture.
func (ps *pictures) draw(pixels c.P, w, h int) *picture {
	p := ps.next(w, h, false)
	if p == nil {
		return nil
	}
	from := unsafe.Slice(*(**uint32)(unsafe.Pointer(&pixels)), w*h)
	to := unsafe.Slice((*uint32)(unsafe.Pointer(&p.pix[0])), p.wide*p.high)
	for y := range h {
		swap(to[y*p.wide:][:w], from[y*w:][:w])
	}
	return p
}

// swap copies pixels, Chromium's BGRA into the app's RGBA, two at a time.
func swap(to, from []uint32) {
	n := len(from) / 2
	if n > 0 {
		a, b := unsafe.Slice((*[8]byte)(unsafe.Pointer(&to[0])), n), unsafe.Slice((*[8]byte)(unsafe.Pointer(&from[0])), n)
		for i, x := range b {
			v := *(*uint64)(unsafe.Pointer(&x))
			*(*uint64)(unsafe.Pointer(&a[i])) = v&0xff00ff00ff00ff00 | v>>16&0x000000ff000000ff | v&0x000000ff000000ff<<16
		}
	}
	if len(from)%2 != 0 {
		v := from[len(from)-1]
		to[len(from)-1] = v&0xff00ff00 | v>>16&0xff | v&0xff<<16
	}
}

// give is the picture's file for the app, if it hasn't it yet.
func (p *picture) give() uintptr {
	if !p.fresh {
		return 0
	}
	p.fresh = false
	return uintptr(p.file)
}

func (p *picture) tell(f *wire.Frame, scale float64) {
	f.Wide, f.High, f.Scale = int32(p.wide), int32(p.high), float32(scale)
	if g := &p.gpu; g.at != 0 {
		f.Stride, f.Offset, f.Modifier = g.stride, g.offset, [2]uint32{uint32(g.modifier), uint32(g.modifier >> 32)}
	}
}

func (p *picture) free() {
	if p.gpu.at != 0 {
		_ = gpu.do(func() error { gpu.free(&p.gpu); return nil })
	}
	if p.pix != nil {
		_ = unix.Munmap(p.pix)
	}
	if p.file != 0 {
		_ = unix.Close(p.file)
	}
	*p = picture{}
}

// free gives the memory back: the next paint makes new pictures.
func (ps *pictures) free() {
	for i := range ps.of {
		ps.of[i].free()
	}
	ps.missed = false
}

// returned is a picture that the app shows no more.
func (e *engine) returned(p *page, number int32) {
	for kind := range p.of {
		ps := &p.of[kind]
		for i := range ps.of {
			if x := &ps.of[i]; x.number == number && x.out {
				x.out = false
				if ps.missed {
					ps.missed = false
					c.Call(p.host, c.CefBrowserHost_Invalidate, uintptr(kind))
				}
				return
			}
		}
	}
}
