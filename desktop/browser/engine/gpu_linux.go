package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/ebitengine/purego"
	"golang.org/x/sys/unix"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// With a GPU a page's picture needn't pass through the computer's memory:
// Chromium has it in a DMA-BUF, which the GPU copies, by the system's OpenGL,
// into another one that the app draws with Vulkan. That has to be the app's GPU,
// if there are two. Whether it works depends on the driver and the X server, and
// Chromium doesn't say when it doesn't: its pages have no picture then. So a
// page that nobody sees is painted first (trial), and if none comes, or it can't
// be copied, pictures go through memory.

// byGPU is that Chromium gives its pictures as DMA-BUFs.
var byGPU = false

// gpu copies them.
var gpu *copier

// takes is --gpu: the GPU that draws the app, whose pictures it can show, and how
// they may be laid out (DRM's modifiers).
func takes(s string) (node string, layouts []uint64) {
	node, rest, _ := strings.Cut(s, ":")
	for x := range strings.SplitSeq(rest, ",") {
		if n, err := strconv.ParseUint(x, 16, 64); err == nil {
			layouts = append(layouts, n)
		}
	}
	return node, layouts
}

const fourcc = 'A' | 'R'<<8 | '2'<<16 | '4'<<24 // DRM_FORMAT_ARGB8888: BGRA in memory

// copier is one GPU's OpenGL and its buffers.
type copier struct {
	layouts []uint64
	memory  bool // the app takes none after all: the GPU's are read
	file    *os.File
	device  uintptr // gbm's
	display uintptr
	context uintptr
	doing   bool
	frame   [2]uint32 // framebuffers, to read from and to draw to

	eglCreateImage  func(display, context uintptr, target uint32, buffer uintptr, attributes *int32) uintptr
	eglDestroyImage func(display, image uintptr) uint32

	glGenTextures        func(n int32, to *uint32)
	glDeleteTextures     func(n int32, of *uint32)
	glBindTexture        func(target, texture uint32)
	glImageTexture       func(target uint32, image uintptr)
	glGenFramebuffers    func(n int32, to *uint32)
	glBindFramebuffer    func(target, frame uint32)
	glFramebufferTexture func(target, at, kind, texture uint32, level int32)
	glCheckFramebuffer   func(target uint32) uint32
	glBlitFramebuffer    func(x0, y0, x1, y1, tx0, ty0, tx1, ty1 int32, mask, filter uint32)
	glPixelStorei        func(name uint32, value int32)
	glReadPixels         func(x, y, w, h int32, format, kind uint32, to *byte)
	glFinish             func()
	glGetError           func() uint32
	glGetString          func(name uint32) string
}

var egl struct {
	loaded     bool
	getProc    func(name string) uintptr
	getDisplay func(platform uint32, native uintptr, attributes *uintptr) uintptr
	initialize func(display uintptr, major, minor *int32) uint32
	terminate  func(display uintptr) uint32
	bindAPI    func(api uint32) uint32
	newContext func(display, config, share uintptr, attributes *int32) uintptr
	current    func(display, draw, read, context uintptr) uint32
	extensions func(display uintptr, name int32) string
}

var gbm struct {
	device   func(file int32) uintptr
	free     func(device uintptr)
	create   func(device uintptr, w, h, format, flags uint32) uintptr
	with     func(device uintptr, w, h, format uint32, modifiers *uint64, n uint32) uintptr
	destroy  func(buffer uintptr)
	file     func(buffer uintptr) int32
	planes   func(buffer uintptr) int32
	stride   func(buffer uintptr, plane int32) uint32
	offset   func(buffer uintptr, plane int32) uint32
	modifier func(buffer uintptr) uint64
}

func loadGL() error {
	if egl.loaded {
		return nil
	}
	e, err := purego.Dlopen("libEGL.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return err
	}
	g, err := purego.Dlopen("libgbm.so.1", purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		return err
	}
	for _, f := range []struct {
		of   uintptr
		to   any
		name string
	}{
		{e, &egl.getProc, "eglGetProcAddress"}, {e, &egl.getDisplay, "eglGetPlatformDisplay"}, {e, &egl.initialize, "eglInitialize"},
		{e, &egl.terminate, "eglTerminate"}, {e, &egl.bindAPI, "eglBindAPI"}, {e, &egl.newContext, "eglCreateContext"},
		{e, &egl.current, "eglMakeCurrent"}, {e, &egl.extensions, "eglQueryString"},
		{g, &gbm.device, "gbm_create_device"}, {g, &gbm.free, "gbm_device_destroy"}, {g, &gbm.create, "gbm_bo_create"},
		{g, &gbm.with, "gbm_bo_create_with_modifiers"}, {g, &gbm.destroy, "gbm_bo_destroy"}, {g, &gbm.file, "gbm_bo_get_fd"},
		{g, &gbm.planes, "gbm_bo_get_plane_count"}, {g, &gbm.stride, "gbm_bo_get_stride_for_plane"}, {g, &gbm.offset, "gbm_bo_get_offset"},
		{g, &gbm.modifier, "gbm_bo_get_modifier"},
	} {
		at, err := purego.Dlsym(f.of, f.name)
		if err != nil {
			return err
		}
		purego.RegisterFunc(f.to, at)
	}
	egl.loaded = true
	return nil
}

// openGPU opens one, by its render node.
func openGPU(node string, layouts []uint64) (_ *copier, err error) {
	if err := loadGL(); err != nil {
		return nil, err
	}
	g := &copier{layouts: layouts}
	defer func() {
		if err != nil {
			g.close()
		}
	}()
	if g.file, err = os.OpenFile(node, os.O_RDWR, 0); err != nil {
		return nil, err
	}
	if g.device = gbm.device(int32(g.file.Fd())); g.device == 0 {
		return nil, errors.New("gbm doesn't know it")
	}
	const (
		platformGBM = 0x31d7
		apiES       = 0x30a0
		version     = 0x3098 // EGL_CONTEXT_CLIENT_VERSION
		none        = 0x3038
		extensions  = 0x3055
	)
	if g.display = egl.getDisplay(platformGBM, g.device, nil); g.display == 0 || egl.initialize(g.display, nil, nil) == 0 {
		return nil, errors.New("EGL doesn't open it")
	}
	has := " " + egl.extensions(g.display, extensions) + " "
	for _, x := range []string{"EGL_EXT_image_dma_buf_import_modifiers", "EGL_KHR_surfaceless_context", "EGL_KHR_no_config_context"} {
		if !strings.Contains(has, " "+x+" ") {
			return nil, errors.New("it has no " + x)
		}
	}
	egl.bindAPI(apiES)
	if g.context = egl.newContext(g.display, 0, 0, &[]int32{version, 3, none}[0]); g.context == 0 {
		return nil, errors.New("it has no OpenGL ES 3")
	}
	for _, f := range []struct {
		to   any
		name string
	}{
		{&g.eglCreateImage, "eglCreateImageKHR"}, {&g.eglDestroyImage, "eglDestroyImageKHR"},
		{&g.glGenTextures, "glGenTextures"}, {&g.glDeleteTextures, "glDeleteTextures"}, {&g.glBindTexture, "glBindTexture"},
		{&g.glImageTexture, "glEGLImageTargetTexture2DOES"}, {&g.glGenFramebuffers, "glGenFramebuffers"}, {&g.glBindFramebuffer, "glBindFramebuffer"},
		{&g.glFramebufferTexture, "glFramebufferTexture2D"}, {&g.glCheckFramebuffer, "glCheckFramebufferStatus"}, {&g.glBlitFramebuffer, "glBlitFramebuffer"},
		{&g.glPixelStorei, "glPixelStorei"}, {&g.glReadPixels, "glReadPixels"}, {&g.glFinish, "glFinish"}, {&g.glGetError, "glGetError"}, {&g.glGetString, "glGetString"},
	} {
		at := egl.getProc(f.name)
		if at == 0 {
			return nil, errors.New("it has no " + f.name)
		}
		purego.RegisterFunc(f.to, at)
	}
	return g, g.do(func() error {
		g.glGenFramebuffers(2, &g.frame[0])
		return nil
	})
}

func (g *copier) close() {
	if g.display != 0 {
		egl.terminate(g.display)
	}
	if g.device != 0 {
		gbm.free(g.device)
	}
	if g.file != nil {
		g.file.Close()
	}
}

// do runs f with OpenGL.
func (g *copier) do(f func() error) error {
	if g.doing {
		return f()
	}
	if egl.current(g.display, 0, 0, g.context) == 0 {
		return errors.New("OpenGL doesn't start")
	}
	g.doing = true
	defer func() {
		egl.current(g.display, 0, 0, 0)
		g.doing = false
	}()
	return f()
}

// texture is a DMA-BUF for OpenGL, bound to a framebuffer.
type texture struct {
	image uintptr
	name  uint32
}

const (
	texture2D  = 0x0de1
	readFrame  = 0x8ca8
	drawFrame  = 0x8ca9
	colorOf    = 0x8ce0 // GL_COLOR_ATTACHMENT0
	complete   = 0x8cd5
	linearOnly = 0 // DRM_FORMAT_MOD_LINEAR
	unknown    = 1<<56 - 1
)

// plane is where the pixels are in a DMA-BUF.
type plane struct {
	file           int32
	stride, offset uint32
}

func (g *copier) bind(target uint32, w, h int, planes []plane, modifier uint64) (t texture, err error) {
	const (
		linuxDMABUF         = 0x3270
		height, width, none = 0x3056, 0x3057, 0x3038
		format              = 0x3271
	)
	// EGL_DMA_BUF_PLANEn_FD_EXT, _OFFSET_, _PITCH_ and _MODIFIER_LO_ (its upper half is the next)
	names := [4][4]int32{{0x3272, 0x3273, 0x3274, 0x3443}, {0x3275, 0x3276, 0x3277, 0x3445}, {0x3278, 0x3279, 0x327a, 0x3447}, {0x3440, 0x3441, 0x3442, 0x3449}}
	a := []int32{width, int32(w), height, int32(h), format, fourcc}
	for i, p := range planes[:min(len(planes), 4)] {
		n := names[i]
		a = append(a, n[0], p.file, n[1], int32(p.offset), n[2], int32(p.stride))
		if modifier != unknown {
			a = append(a, n[3], int32(uint32(modifier)), n[3]+1, int32(modifier>>32))
		}
	}
	a = append(a, none)
	if t.image = g.eglCreateImage(g.display, 0, linuxDMABUF, 0, &a[0]); t.image == 0 {
		return t, fmt.Errorf("a DMA-BUF of %d by %d pixels and the modifier %#x can't be opened", w, h, modifier)
	}
	g.glGenTextures(1, &t.name)
	g.glBindTexture(texture2D, t.name)
	g.glImageTexture(texture2D, t.image)
	at := g.frame[0]
	if target == drawFrame {
		at = g.frame[1]
	}
	g.glBindFramebuffer(target, at)
	g.glFramebufferTexture(target, colorOf, texture2D, t.name, 0)
	if s := g.glCheckFramebuffer(target); s != complete {
		g.drop(t)
		return texture{}, fmt.Errorf("OpenGL doesn't take a DMA-BUF of the modifier %#x (%#x)", modifier, s)
	}
	return t, nil
}

func (g *copier) drop(t texture) {
	if t.name != 0 {
		g.glDeleteTextures(1, &t.name)
	}
	if t.image != 0 {
		g.eglDestroyImage(g.display, t.image)
	}
}

// buffer is a DMA-BUF of ours.
type buffer struct {
	at             uintptr // gbm's
	to             texture
	stride, offset uint32
	modifier       uint64
}

// make makes one that both OpenGL and the app take, and a file for the app.
func (g *copier) make(w, h int) (b buffer, file int, err error) {
	const renders, linear = 1 << 2, 1 << 4 // GBM_BO_USE_*
	if b.at = gbm.with(g.device, uint32(w), uint32(h), fourcc, &g.layouts[0], uint32(len(g.layouts))); b.at == 0 {
		b.at = gbm.create(g.device, uint32(w), uint32(h), fourcc, renders|linear)
	}
	if b.at == 0 {
		return b, 0, errors.New("the GPU has no memory for it")
	}
	if b.modifier = gbm.modifier(b.at); b.modifier == unknown {
		b.modifier = linearOnly // as it was asked for
	}
	if gbm.planes(b.at) != 1 {
		g.free(&b)
		return b, 0, fmt.Errorf("the modifier %#x has more than one plane", b.modifier)
	}
	b.stride, b.offset = gbm.stride(b.at, 0), gbm.offset(b.at, 0)
	fd := gbm.file(b.at)
	if fd < 0 {
		g.free(&b)
		return b, 0, errors.New("the GPU doesn't share its memory")
	}
	if b.to, err = g.bind(drawFrame, w, h, []plane{{fd, b.stride, b.offset}}, b.modifier); err != nil {
		_ = unix.Close(int(fd))
		g.free(&b)
		return b, 0, err
	}
	return b, int(fd), nil
}

func (g *copier) free(b *buffer) {
	g.drop(b.to)
	if b.at != 0 {
		gbm.destroy(b.at)
	}
	*b = buffer{}
}

// take copies what Chromium painted (cef_accelerated_paint_info_t) into the
// next picture. The buffer is Chromium's again after.
func (ps *pictures) take(info c.P) *picture {
	if gpu == nil {
		return nil
	}
	var planes []plane
	for i := range min(int(c.Get[int32](info, c.CefAcceleratedPaintInfo_PlaneCount)), 4) {
		at := info + c.CefAcceleratedPaintInfo_Planes + uintptr(i)*c.SizeofCefAcceleratedPaintNativePixmapPlaneInfo
		planes = append(planes, plane{
			c.Get[int32](at, c.CefAcceleratedPaintNativePixmapPlaneInfo_Fd),
			c.Get[uint32](at, c.CefAcceleratedPaintNativePixmapPlaneInfo_Stride),
			uint32(c.Get[uint64](at, c.CefAcceleratedPaintNativePixmapPlaneInfo_Offset)),
		})
	}
	const extra = c.CefAcceleratedPaintInfo_Extra
	size := c.Get[[2]int32](info, extra+c.CefAcceleratedPaintInfoCommon_CodedSize)
	seen := c.Get[[4]int32](info, extra+c.CefAcceleratedPaintInfoCommon_ContentRect)
	if len(planes) == 0 || seen[2] <= 0 || seen[3] <= 0 {
		return nil
	}
	var p *picture
	err := gpu.do(func() error {
		from, err := gpu.bind(readFrame, int(size[0]), int(size[1]), planes, c.Get[uint64](info, c.CefAcceleratedPaintInfo_Modifier))
		if err != nil {
			return err
		}
		defer gpu.drop(from)
		if p = ps.next(int(seen[2]), int(seen[3]), !gpu.memory); p == nil {
			return nil
		}
		if gpu.memory {
			const rowLength, rgba, bytes = 0x0d02, 0x1908, 0x1401
			gpu.glPixelStorei(rowLength, int32(p.wide))
			gpu.glReadPixels(seen[0], seen[1], seen[2], seen[3], rgba, bytes, &p.pix[0])
		} else {
			gpu.glBindFramebuffer(drawFrame, gpu.frame[1])
			gpu.glFramebufferTexture(drawFrame, colorOf, texture2D, p.gpu.to.name, 0)
			const color, nearest = 0x4000, 0x2600
			gpu.glBlitFramebuffer(seen[0], seen[1], seen[0]+seen[2], seen[1]+seen[3], 0, 0, seen[2], seen[3], color, nearest)
		}
		gpu.glFinish() // the app may draw it at once
		if e := gpu.glGetError(); e != 0 {
			p.out, p = false, nil
			return fmt.Errorf("OpenGL's error %#x", e)
		}
		return nil
	})
	if err != nil {
		once("a page's picture: " + err.Error())
		return nil
	}
	return p
}

var said = map[string]bool{}

// once says what's wrong with every picture.
func once(s string) {
	if !said[s] {
		said[s] = true
		fmt.Fprintln(os.Stderr, "agentyard-browser:", s)
	}
}

// tell is for whoever reads the engine's log. What begins with the program's
// name is why it ended, to the app.
func tell(s string) { fmt.Fprintln(os.Stderr, "The browser's", s) }

// trial is the first page, on which it shows whether pictures stay in the GPU.
var trial struct {
	with string // --gpu
	page *page
	held []wire.Command
	over bool
}

const trialPage = -2

// tries keeps what the app says until it's known.
func (e *engine) tries(k wire.Command) bool {
	t := &trial
	if t.over || k.Do == wire.Quit || t.page == nil && k.Do != wire.Open {
		return false
	}
	if t.page == nil {
		if t.with == "" || !shares() {
			t.over = true
			return false
		}
		var err error
		if gpu, err = openGPU(takes(t.with)); err != nil {
			tell("pictures go through memory: the app's GPU: " + err.Error())
			t.over = true
			return false
		}
		byGPU = true
		t.page = &page{id: trialPage, w: 300, h: 200, scale: 1, shown: true}
		e.open(t.page, "")
		time.AfterFunc(patient, func() { e.post(func() { e.tried(false, "Chromium painted nothing with the GPU") }) })
	}
	t.held = append(t.held, k)
	return true
}

// patient is how long the first picture may take: Chromium's GPU process has to
// start and compile.
const patient = 3 * time.Second

// tried ends it.
func (e *engine) tried(ok bool, why string) {
	t := &trial
	if t.over {
		return
	}
	t.over = true
	t.page.of[0].free()
	if byGPU = ok; ok {
		_ = gpu.do(func() error {
			const renderer = 0x1f01
			tell("pictures stay in the GPU: " + gpu.glGetString(renderer))
			return nil
		})
	} else {
		tell("pictures go through memory: " + why)
		gpu.close()
		gpu = nil
	}
	t.page.shown = false
	if t.page.host != 0 {
		c.Call(t.page.host, c.CefBrowserHost_CloseBrowser, 1)
	}
	held := t.held
	t.held = nil
	for _, k := range held {
		e.do(k)
	}
}

// paintedOwn is what came for a page of the engine's own.
func (e *engine) paintedOwn(p *page, info c.P) {
	if p.id != trialPage || trial.over {
		return
	}
	if info == 0 {
		e.post(func() { e.tried(false, "Chromium paints without the GPU") })
		return
	}
	ok := p.of[0].take(info) != nil
	e.post(func() { e.tried(ok, "Chromium's can't be copied") })
}

// toMemory is that the app shows none that are in the GPU: they're read from
// there.
func (e *engine) toMemory() {
	if gpu == nil || gpu.memory {
		return
	}
	gpu.memory = true
	for _, p := range e.pages {
		if p.shown {
			c.Call(p.host, c.CefBrowserHost_Invalidate, 0)
		}
	}
}
