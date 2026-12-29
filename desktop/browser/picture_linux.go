package browser

import (
	"fmt"
	"image"
	"os"
	"sync"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"golang.org/x/sys/unix"

	"github.com/guptap504/agentyard/desktop/browser/wire"
)

// Picture is one's pixels, nil if they're in the GPU where the app can't read
// them.
type Picture = *image.RGBA

// slots is how many pictures of a kind the engine paints in turn. A new one's
// number says in whose place it is.
const slots = 3

// shelf is the pictures that the engine paints, the page's and the list's.
type shelf struct{ pictures [2][slots]*picture }

// picture is in memory that the engine shares, or in the GPU's.
type picture struct {
	number int32
	w, h   int
	of     *image.RGBA
	memory []byte // its map
	buffer *ui.Buffer
	file   int // buffer's

	mu     sync.Mutex
	drawn  int    // frames that the GPU draws it in
	left   func() // what's to be done after
	asked  int    // for its pixels
	linear bool
}

func release(file uintptr) {
	if file != 0 {
		_ = unix.Close(int(file))
	}
}

// paper shows one of them.
type paper struct {
	of    *ui.Bitmap
	shows *picture
}

var nothing = image.NewRGBA(image.Rect(0, 0, 1, 1))

func newPaper() paper { return paper{of: ui.NewBitmap(nothing)} }

func (p paper) image() ui.ImageSource { return p.of }

// layouts are the GPU that draws the app, and how a picture may lie in its memory
// to be shown as it is; none if the app is drawn without one.
var layouts = ui.BufferLayouts

// keep has a picture that's new.
func (v *view) keep(f wire.Frame, given uintptr) {
	if given == 0 {
		return
	}
	at := &v.pictures[min(f.Kind, 1)][f.Picture%slots]
	(*at).free()
	p, err := newPicture(f, int(given))
	if *at = p; err != nil {
		fmt.Fprintln(os.Stderr, "agentyard: a page's picture:", err)
		release(given)
	}
}

func newPicture(f wire.Frame, file int) (*picture, error) {
	const most = 1 << 15
	p := &picture{number: f.Picture, w: int(f.Wide), h: int(f.High)}
	if p.w <= 0 || p.h <= 0 || p.w > most || p.h > most {
		return nil, fmt.Errorf("%d by %d pixels", p.w, p.h)
	}
	if f.Stride == 0 {
		var err error
		if p.memory, err = mapped(file, p.w, p.h); err != nil {
			return nil, err
		}
		_ = unix.Close(file)
		p.of = &image.RGBA{Pix: p.memory, Stride: p.w * 4, Rect: image.Rect(0, 0, p.w, p.h)}
		return p, nil
	}
	p.file = file
	modifier := uint64(f.Modifier[0]) | uint64(f.Modifier[1])<<32
	p.linear = modifier == 0
	p.buffer = ui.NewBuffer(ui.Buffer{FD: file, Stride: f.Stride, Offset: f.Offset, Modifier: modifier, W: p.w, H: p.h, Hold: p.hold, Release: p.release})
	return p, nil
}

// mapped is the pixels of a picture. Reading what's past the end of a file
// would end the app, so it has to be one that can't get shorter.
func mapped(file, wide, high int) ([]byte, error) {
	var is unix.Stat_t
	if err := unix.Fstat(file, &is); err != nil {
		return nil, err
	}
	seals, err := unix.FcntlInt(uintptr(file), unix.F_GET_SEALS, 0)
	if size := wide * high * 4; err != nil || seals&unix.F_SEAL_SHRINK == 0 || is.Size < int64(size) {
		return nil, fmt.Errorf("a file of %d bytes for %d by %d pixels (seals %#x)", is.Size, wide, high, seals)
	}
	return unix.Mmap(file, 0, wide*high*4, unix.PROT_READ, unix.MAP_SHARED)
}

func (p *picture) hold() {
	p.mu.Lock()
	p.drawn++
	p.mu.Unlock()
}

func (p *picture) release() {
	p.mu.Lock()
	p.drawn--
	var left func()
	if p.drawn == 0 {
		left, p.left = p.left, nil
	}
	p.mu.Unlock()
	if left != nil {
		left()
	}
}

// after runs f once no frame reads the picture.
func (p *picture) after(f func()) {
	p.mu.Lock()
	if p.drawn > 0 {
		p.left, f = f, nil
	}
	p.mu.Unlock()
	if f != nil {
		f()
	}
}

func (p *picture) free() {
	if p == nil {
		return
	}
	// The window's last frame has it until the next is drawn.
	time.AfterFunc(2*time.Second, func() {
		if p.memory != nil {
			_ = unix.Munmap(p.memory)
		}
		if p.buffer != nil {
			_ = unix.Close(p.file)
		}
	})
}

// read copies a picture out of the GPU's memory, as RGBA, if it's in rows
// there.
func (p *picture) read(to []byte) []byte {
	if !p.linear {
		return nil
	}
	b := p.buffer
	m, err := unix.Mmap(p.file, 0, int(b.Offset)+int(b.Stride)*p.h, unix.PROT_READ, unix.MAP_SHARED)
	if err != nil {
		return nil
	}
	defer func() { _ = unix.Munmap(m) }()
	if n := p.w * p.h * 4; cap(to) < n {
		to = make([]byte, n)
	} else {
		to = to[:n]
	}
	for y := range p.h {
		row := unsafe.Slice((*uint32)(unsafe.Pointer(&m[int(b.Offset)+y*int(b.Stride)])), p.w)
		out := unsafe.Slice((*uint32)(unsafe.Pointer(&to[y*p.w*4])), p.w)
		for x, v := range row {
			out[x] = v&0xff00ff00 | v>>16&0xff | v&0xff<<16
		}
	}
	return to
}

// put shows the picture of f, if it's here. The engine paints none again that
// it wasn't told is done with.
func (v *view) put(f wire.Frame) (Picture, bool) {
	pic := v.pictures[f.Kind][f.Picture%slots]
	if pic == nil || pic.number != f.Picture || f.Scale == 0 {
		v.done(f.Picture)
		return nil, false
	}
	p := &v.paper[f.Kind]
	if pic.buffer != nil {
		p.of.UpdateBuffer(pic.buffer, func(to []byte) []byte { return v.unfit(pic, to) })
	} else {
		p.of.Update(pic.of)
	}
	if p.shows != pic {
		v.leaves(p.shows)
		p.shows = pic
	}
	if pic.buffer != nil && Shown != nil {
		return &image.RGBA{Pix: pic.read(nil), Stride: pic.w * 4, Rect: image.Rect(0, 0, pic.w, pic.h)}, true
	}
	return pic.of, true
}

// unfit is that the app's renderer wants the pixels of a picture that's in the
// GPU, as it can't use it there. A capture of the window may too; if it goes on,
// the engine is to send them in memory.
func (v *view) unfit(pic *picture, to []byte) []byte {
	if pic.asked++; pic.asked == 3 && v.p != nil {
		fmt.Fprintln(os.Stderr, "agentyard: a page's picture can't be drawn from the GPU's memory: from now on they go through the computer's")
		v.p.send(command(wire.Memory, 0))
	}
	return pic.read(to)
}

// leaves is that a picture isn't shown any more.
func (v *view) leaves(p *picture) {
	if p == nil || v.p == nil {
		return
	}
	k, to := command(wire.Done, v.p.id), v.p.on
	k.ID = int(p.number)
	p.after(func() { to.send(k) })
}

func (v *view) done(number int32) {
	if v.p != nil {
		k := command(wire.Done, 0)
		k.ID = int(number)
		v.p.send(k)
	}
}

func (v *view) wipe(kind int) {
	p := &v.paper[kind]
	if p.shows != nil {
		p.of.Update(nothing)
		v.leaves(p.shows)
		p.shows = nil
	}
}

func (v *view) drop() {
	for kind := range v.pictures {
		for i := range v.pictures[kind] {
			v.pictures[kind][i].free()
			v.pictures[kind][i] = nil
		}
	}
}
