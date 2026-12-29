package main

import (
	"fmt"
	"os"
	"syscall"
	"unsafe"

	"github.com/ebitengine/purego"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// What Chromium paints is in a texture of its own that it paints over soon
// after. It's copied, by the GPU, into one of three of the page's, which the
// app shows in turn: one shows while the next is made, and one is spare.
//
// Without a GPU that Direct3D knows, Chromium gives the pixels instead, which
// go the same way.

type picture struct {
	texture, mutex com
	w, h           int   // of what's painted, in pixels
	wide, high     int   // of the texture
	number         int32 // what the app knows it by
	fresh          bool  // the app hasn't it yet
}

type pictures struct {
	of   [3]picture
	next int
}

type luid struct {
	low  uint32
	high int32
}

var gpu struct {
	device, context com // ID3D11Device1, ID3D11DeviceContext
	own             com // IDXGIDevice2
	done            syscall.Handle
	luid            luid
	numbers         int32
}

// com is an object of Windows' (COM).
type com uintptr

func (o com) call(method int, args ...uintptr) uintptr {
	table := c.Get[uintptr](uintptr(o), 0)
	r, _, _ := purego.SyscallN(c.Get[uintptr](table, uintptr(method)*8), append([]uintptr{uintptr(o)}, args...)...)
	return r
}

func (o com) ask(id *syscall.GUID) (x com, err error) {
	return x, failed("QueryInterface", o.call(0, ptr(id), ptr(&x)))
}

func (o com) release() {
	if o != 0 {
		o.call(2)
	}
}

func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func failed(what string, r uintptr) error {
	if int32(r) >= 0 {
		return nil
	}
	return fmt.Errorf("Direct3D: %s: error %#x", what, uint32(r))
}

// Not parsed from text: Windows has that in a DLL, and this runs in every
// helper, whose sandbox lets it load none.
var (
	idFactory   = &syscall.GUID{Data1: 0x770aae78, Data2: 0xf26f, Data3: 0x4dba, Data4: [8]byte{0xa8, 0x29, 0x25, 0x3c, 0x83, 0xd1, 0xb3, 0x87}} // IDXGIFactory1
	idDevice1   = &syscall.GUID{Data1: 0xa04bfb29, Data2: 0x08ef, Data3: 0x43d6, Data4: [8]byte{0xa4, 0x9c, 0xa9, 0xbd, 0xbd, 0xcb, 0xe6, 0x86}} // ID3D11Device1
	idDXGI2     = &syscall.GUID{Data1: 0x05008617, Data2: 0xfbfd, Data3: 0x4051, Data4: [8]byte{0xa7, 0x90, 0x14, 0x48, 0x84, 0xb4, 0xf6, 0xa9}} // IDXGIDevice2
	idTexture   = &syscall.GUID{Data1: 0x6f15aaf2, Data2: 0xd208, Data3: 0x4e89, Data4: [8]byte{0x9a, 0xb4, 0x48, 0x95, 0x35, 0xd3, 0x4f, 0x9c}} // ID3D11Texture2D
	idResource1 = &syscall.GUID{Data1: 0x30961379, Data2: 0x4609, Data3: 0x4a41, Data4: [8]byte{0x99, 0x8e, 0x54, 0xfe, 0x56, 0x7e, 0xe0, 0xc1}} // IDXGIResource1
	idMutex     = &syscall.GUID{Data1: 0x9d8e1289, Data2: 0xd7b3, Data3: 0x465f, Data4: [8]byte{0x81, 0x26, 0x25, 0x0e, 0x34, 0x9a, 0xf8, 0x5d}} // IDXGIKeyedMutex
)

// startGPU opens the GPU that has the main screen, which the app's window is
// drawn with too, or Windows' own that draws without one.
func startGPU() error {
	make11 := c.System("d3d11.dll").NewProc("D3D11CreateDevice")
	if err := make11.Find(); err != nil {
		return err
	}
	const (
		unknown, hardware, warp = 0, 1, 5
		bgra                    = 0x20
		sdk                     = 7
	)
	var device com
	var r uintptr
	try := func(adapter com, kind uintptr) bool {
		r, _, _ = make11.Call(uintptr(adapter), kind, 0, bgra, 0, 0, sdk, ptr(&device), 0, ptr(&gpu.context))
		return int32(r) >= 0
	}
	screen := mainScreen()
	defer screen.release()
	if !(screen != 0 && try(screen, unknown) || try(0, hardware) || try(0, warp)) {
		return failed("no device", r)
	}
	defer device.release()
	var err error
	if gpu.device, err = device.ask(idDevice1); err != nil {
		return err
	}
	if gpu.own, err = device.ask(idDXGI2); err != nil {
		return err
	}
	done, _, err := kernel32.NewProc("CreateEventW").Call(0, 0, 0, 0)
	if done == 0 {
		return err
	}
	gpu.done = syscall.Handle(done)
	return nil
}

// mainScreen is the GPU of the main screen (IDXGIAdapter1), and notes its
// number.
func mainScreen() com {
	var factory com
	if r, _, _ := c.System("dxgi.dll").NewProc("CreateDXGIFactory1").Call(uintptr(unsafe.Pointer(idFactory)), ptr(&factory)); int32(r) < 0 {
		return 0
	}
	defer factory.release()
	for i := uintptr(0); ; i++ {
		var adapter com
		if int32(factory.call(12, i, ptr(&adapter))) < 0 { // EnumAdapters1
			return 0
		}
		for j := uintptr(0); ; j++ {
			var output com
			if int32(adapter.call(7, j, ptr(&output))) < 0 { // EnumOutputs
				break
			}
			var o struct { // DXGI_OUTPUT_DESC
				name                     [32]uint16
				left, top, right, bottom int32
				attached                 int32
				rotation                 uint32
				monitor                  uintptr
			}
			r := output.call(7, ptr(&o)) // GetDesc
			output.release()
			if int32(r) >= 0 && o.attached != 0 && o.left == 0 && o.top == 0 {
				var d struct { // DXGI_ADAPTER_DESC
					name                       [128]uint16
					vendor, id, system, series uint32
					video, own, shared         uintptr
					luid                       luid
				}
				if int32(adapter.call(8, ptr(&d))) >= 0 { // GetDesc
					gpu.luid = d.luid
				}
				return adapter
			}
		}
		adapter.release()
	}
}

type describes struct { // D3D11_TEXTURE2D_DESC
	w, h, levels, layers, format, samples, quality, usage, bind, cpu, misc uint32
}

const (
	formatBGRA = 87 // DXGI_FORMAT_B8G8R8A8_UNORM
	step       = 256
)

// room is a texture's side for n pixels. The app's renderer keeps each that it
// has seen for a few seconds: a window that's resized would fill the GPU's
// memory with one for every size.
func room(n int) int { return (n + step - 1) / step * step }

// into copies w by h pixels into the next picture.
func (ps *pictures) into(w, h int, copy func(p *picture)) *picture {
	if w <= 0 || h <= 0 {
		return nil
	}
	p := &ps.of[ps.next]
	ps.next = (ps.next + 1) % len(ps.of)
	if wide, high := room(w), room(h); p.texture == 0 || p.wide != wide || p.high != high {
		p.free()
		if err := p.make(wide, high); err != nil {
			fmt.Fprintln(os.Stderr, "agentyard-browser: a picture:", err)
			p.free()
			return nil
		}
	}
	p.w, p.h = w, h
	const patience = 100                                   // ms: the app has it no longer than it draws
	if r := p.mutex.call(8, 0, patience); uint32(r) != 0 { // AcquireSync
		return nil
	}
	copy(p)
	p.mutex.call(9, 0) // ReleaseSync
	return p
}

func (p *picture) make(wide, high int) error {
	const (
		target, shows   = 0x20, 0x8    // D3D11_BIND_RENDER_TARGET, SHADER_RESOURCE
		keyed, ntHandle = 0x100, 0x800 // D3D11_RESOURCE_MISC_SHARED_KEYEDMUTEX, _NTHANDLE
	)
	d := describes{w: uint32(wide), h: uint32(high), levels: 1, layers: 1, format: formatBGRA, samples: 1, bind: target | shows, misc: keyed | ntHandle}
	if err := failed("CreateTexture2D", gpu.device.call(5, ptr(&d), 0, ptr(&p.texture))); err != nil {
		return err
	}
	var err error
	if p.mutex, err = p.texture.ask(idMutex); err != nil {
		return err
	}
	gpu.numbers++
	p.number, p.fresh, p.wide, p.high = gpu.numbers, true, wide, high
	return nil
}

type box struct{ left, top, front, right, bottom, back uint32 }

// take copies what Chromium painted (cef_accelerated_paint_info_t) into the
// next picture.
func (ps *pictures) take(info c.P) *picture {
	var from com
	handle := c.Get[uintptr](info, c.CefAcceleratedPaintInfo_SharedTextureHandle)
	if err := failed("OpenSharedResource1", gpu.device.call(48, handle, uintptr(unsafe.Pointer(idTexture)), ptr(&from))); err != nil {
		fmt.Fprintln(os.Stderr, "agentyard-browser: a page's picture:", err)
		return nil
	}
	defer from.release()
	seen := c.Get[[4]int32](info, c.CefAcceleratedPaintInfo_Extra+c.CefAcceleratedPaintInfoCommon_ContentRect)
	b := box{left: uint32(seen[0]), top: uint32(seen[1]), right: uint32(seen[0] + seen[2]), bottom: uint32(seen[1] + seen[3]), back: 1}
	p := ps.into(int(seen[2]), int(seen[3]), func(p *picture) {
		gpu.context.call(46, uintptr(p.texture), 0, 0, 0, 0, uintptr(from), 0, ptr(&b)) // CopySubresourceRegion
	})
	// The texture is Chromium's again after this.
	const enqueueSetEvent = 16
	if p != nil && int32(gpu.own.call(enqueueSetEvent, uintptr(gpu.done))) >= 0 {
		_, _ = syscall.WaitForSingleObject(gpu.done, 100)
	}
	return p
}

// draw is for what Chromium paints without the GPU: w by h pixels.
func (ps *pictures) draw(pixels c.P, w, h int) *picture {
	b := box{right: uint32(w), bottom: uint32(h), back: 1}
	return ps.into(w, h, func(p *picture) {
		gpu.context.call(48, uintptr(p.texture), 0, ptr(&b), pixels, uintptr(w*4), 0) // UpdateSubresource
		gpu.context.call(111)                                                         // Flush
	})
}

// give is a handle to the picture for the app, which closes it, if it hasn't
// one yet.
func (p *picture) give() uintptr {
	if !p.fresh {
		return 0
	}
	p.fresh = false
	r, err := p.texture.ask(idResource1)
	if err != nil {
		return 0
	}
	defer r.release()
	const read, write = 0x80000000, 1 // DXGI_SHARED_RESOURCE_*
	var h uintptr
	r.call(13, 0, read|write, 0, ptr(&h)) // CreateSharedHandle
	return h
}

func (p *picture) tell(f *wire.Frame, scale float64) {
	f.Wide, f.High, f.Scale = int32(p.wide), int32(p.high), float32(scale)
}

func (p *picture) free() {
	p.mutex.release()
	p.texture.release()
	*p = picture{}
}

// free gives the memory back: the next paint makes new pictures.
func (ps *pictures) free() {
	for i := range ps.of {
		ps.of[i].free()
	}
	ps.next = 0
}
