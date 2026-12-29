package main

import (
	"errors"

	"github.com/ebitengine/purego"
	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// What Chromium paints is in a surface of its own that it paints over soon
// after. It's copied, by the GPU, into one of three of the page's, which the
// app shows in turn: one shows while the next is made, and one is spare.

type picture struct {
	surface uintptr // an IOSurfaceRef
	texture id
	w, h    int   // in pixels
	number  int32 // what the app knows it by
	fresh   bool  // the app hasn't it yet
}

// give is the surface, if the app hasn't it yet.
func (p *picture) give() uintptr {
	if !p.fresh {
		return 0
	}
	p.fresh = false
	return p.surface
}

// tell adds what the app needs of the picture beside its size: nothing here.
func (p *picture) tell(*wire.Frame, float64) {}

type pictures struct {
	of   [3]picture
	next int
}

var gpu struct {
	device, queue id
	numbers       int32

	create, width, height, inUse, release uintptr
}

func startGPU() error {
	m, err := system("Metal")
	if err != nil {
		return err
	}
	ios, err := system("IOSurface")
	if err != nil {
		return err
	}
	cf, err := system("CoreFoundation")
	if err != nil {
		return err
	}
	var device uintptr
	for _, s := range []struct {
		lib  uintptr
		name string
		to   *uintptr
	}{
		{m, "MTLCreateSystemDefaultDevice", &device}, {cf, "CFRelease", &gpu.release},
		{ios, "IOSurfaceCreate", &gpu.create}, {ios, "IOSurfaceGetWidth", &gpu.width}, {ios, "IOSurfaceGetHeight", &gpu.height}, {ios, "IOSurfaceIsInUse", &gpu.inUse},
	} {
		if *s.to, err = purego.Dlsym(s.lib, s.name); err != nil {
			return err
		}
	}
	gpu.device = id(call(device))
	if gpu.device == 0 {
		return errors.New("this Mac has no GPU that Metal knows")
	}
	gpu.queue = send(gpu.device, "newCommandQueue")
	return nil
}

const bgra = 80 // MTLPixelFormatBGRA8Unorm

func texture(surface uintptr) id {
	d := send(class("MTLTextureDescriptor"), "texture2DDescriptorWithPixelFormat:width:height:mipmapped:", bgra, call(gpu.width, surface), call(gpu.height, surface), false)
	send(d, "setUsage:", 1) // MTLTextureUsageShaderRead
	return send(gpu.device, "newTextureWithDescriptor:iosurface:plane:", d, surface, 0)
}

// take copies what Chromium painted (cef_accelerated_paint_info_t) into the
// next picture.
func (ps *pictures) take(info c.P) (p *picture) {
	surface := c.Get[uintptr](info, c.CefAcceleratedPaintInfo_SharedTextureIoSurface)
	pooled(func() {
		for range ps.of {
			p = &ps.of[ps.next]
			ps.next = (ps.next + 1) % len(ps.of)
			if p.surface == 0 || int32(call(gpu.inUse, p.surface)) == 0 {
				break // else it's on screen right now
			}
		}
		w, h := call(gpu.width, surface), call(gpu.height, surface)
		if p.surface == 0 || call(gpu.width, p.surface) != w || call(gpu.height, p.surface) != h {
			p.free()
			d := send(class("NSMutableDictionary"), "dictionary")
			for k, v := range map[string]uint64{"IOSurfaceWidth": uint64(w), "IOSurfaceHeight": uint64(h), "IOSurfaceBytesPerElement": 4, "IOSurfacePixelFormat": 0x42475241} { // 'BGRA'
				send(d, "setObject:forKey:", send(class("NSNumber"), "numberWithUnsignedLongLong:", v), text(k))
			}
			p.surface = call(gpu.create, uintptr(d))
			p.texture = texture(p.surface)
			gpu.numbers++
			p.number, p.fresh, p.w, p.h = gpu.numbers, true, int(w), int(h)
		}
		from := texture(surface)
		b := send(gpu.queue, "commandBuffer")
		e := send(b, "blitCommandEncoder")
		send(e, "copyFromTexture:toTexture:", from, p.texture)
		send(e, "endEncoding")
		send(b, "commit")
		send(b, "waitUntilCompleted") // the surface is Chromium's again after this
		send(from, "release")
	})
	return p
}

// draw is for what Chromium paints without the GPU, which every Mac has.
func (ps *pictures) draw(c.P, int, int) *picture { return nil }

func (p *picture) free() {
	if p.surface != 0 {
		send(p.texture, "release")
		call(gpu.release, p.surface)
	}
	*p = picture{}
}

// free gives the memory back: the next paint makes new pictures.
func (ps *pictures) free() {
	for i := range ps.of {
		ps.of[i].free()
	}
	ps.next = 0
}
