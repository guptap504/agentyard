package wire

// Frame says which picture shows a page now. A picture itself (an
// IOSurface, a texture of Direct3D or a DMA-BUF, which stay in the GPU's
// memory, or shared memory) is passed the first time it's used.
type Frame struct {
	Page    int32
	Kind    int32 // FramePage…
	Picture int32
	// Where an open drop-down is, and either's size, in points.
	X, Y, W, H int32
	// Windows, Linux: the picture's size in pixels, which is more than is
	// painted of it, and how many of them are in a point.
	Wide, High int32
	Scale      float32
	// Linux: how a DMA-BUF is laid out. Without a Stride the picture is in
	// shared memory, as RGBA.
	Stride, Offset uint32
	Modifier       [2]uint32 // DRM's, the lower half first
}

// Kinds of frame.
const (
	FramePage   = iota // the page
	FramePopup         // its open drop-down list
	FrameNoMore        // the list closed
)
