package wire

// Frame says which picture shows a page now. A picture itself (an
// IOSurface or a texture of Direct3D, which stays in the GPU's memory) is passed the first time it's used.
type Frame struct {
	Page    int32
	Kind    int32 // FramePage…
	Picture int32
	// Where an open drop-down is, and either's size, in points.
	X, Y, W, H int32
	// Windows: the picture's size in pixels, which is more than is painted of
	// it, and how many of them are in a point.
	Wide, High int32
	Scale      float32
}

// Kinds of frame.
const (
	FramePage   = iota // the page
	FramePopup         // its open drop-down list
	FrameNoMore        // the list closed
)
