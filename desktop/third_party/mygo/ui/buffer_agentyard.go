package ui

import (
	"sync/atomic"

	"github.com/egoist/mygo/internal/scene"
	"github.com/egoist/mygo/internal/videobridge"
)

// (agentyard): a picture that another process drew with the GPU, on Linux.

// Buffer is a DMA-BUF of one plane, of blue, green, red and alpha.
type Buffer struct {
	FD             int // open while a bitmap shows it, and until it's released
	Stride, Offset uint32
	Modifier       uint64 // DRM's
	W, H           int
	// Hold is called as a frame reads it, and Release once the GPU drew that
	// frame, from any goroutine.
	Hold, Release func()

	id uint64
}

var buffers atomic.Uint64

// NewBuffer has renderers import b once, however often it's shown.
func NewBuffer(b Buffer) *Buffer {
	b.id = 1<<63 | buffers.Add(1) // apart from those of ui.Video's decoders
	return &b
}

type bufferHolder struct{ *Buffer }

func (h bufferHolder) Hold()    { h.Buffer.Hold() }
func (h bufferHolder) Release() { h.Buffer.Release() }

// UpdateBuffer shows buf in place of the bitmap's picture. A renderer that can't
// import it, or draws on the CPU, asks for its pixels, RGBA, which may be nil.
func (b *Bitmap) UpdateBuffer(buf *Buffer, pixels func(dst []byte) []byte) {
	s := &scene.Surface{Format: scene.SurfaceBGRA, DMABUF: &scene.DMABUF{Modifier: buf.Modifier, ID: buf.id, Holder: bufferHolder{buf}}}
	s.DMABUF.Planes[0] = scene.DMABUFPlane{FD: buf.FD, Offset: buf.Offset, Stride: buf.Stride}
	b.showPicture(VideoPicture{&videobridge.Picture{Surface: s, W: buf.W, H: buf.H, RGBA: pixels}})
}

// bufferLayouts asks the renderer, where there's one that takes buffers.
var bufferLayouts func() (node string, modifiers []uint64)

// BufferLayouts are the layouts (DRM's format modifiers) of a Buffer that
// windows show without a copy, and the GPU (its render node) it has to be from.
// There are none where windows don't.
func BufferLayouts() (node string, modifiers []uint64) {
	if bufferLayouts == nil {
		return "", nil
	}
	return bufferLayouts()
}
