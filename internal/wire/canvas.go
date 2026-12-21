package wire

import "slices"

// The canvas tools: every agent has a canvas, an Excalidraw scene the
// user sees as a tab beside its terminal, and reads and changes it with
// these (internal/canvas has the scene and the compact shapes).
const (
	MethodCanvasRead  = "canvas_read"
	MethodCanvasWrite = "canvas_write"
)

// CanvasMethods are the canvas tools.
var CanvasMethods = []string{MethodCanvasRead, MethodCanvasWrite}

// IsCanvas reports whether method is a canvas tool.
func IsCanvas(method string) bool { return slices.Contains(CanvasMethods, method) }

// CanvasReadParams is canvas_read: format "text" (the default: a line a
// shape) or "json" (the shapes, as canvas_write takes them).
type CanvasReadParams struct {
	Format string `json:"format,omitempty"`
}
