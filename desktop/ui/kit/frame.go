package kit

import "github.com/egoist/mygo/ui"

// NextFrame runs fn once, after the next frame is laid out and shown: for
// what waits for the layout of what a handler or a Watch just changed, as
// scrolling to a row that was made, or giving the keyboard to what came on
// screen. It asks for that frame.
//
// ui.AfterFrame is not that: it runs after every frame for as long as what
// made it lasts, and one made in a handler, which belongs to nothing, for as
// long as the window does. A scroll or a focus there happens again after each
// frame, against the user, and each click adds one more.
//
// Call it on the main thread, where a window is current: in a handler, a
// Watch or a view. Made in a Watch or a view that goes before the frame, it
// doesn't run.
func NextFrame(fn func()) {
	c := ui.Current()
	// A loop of one frame: it runs before the frame lays out, and what it
	// posts after the frame is done.
	ui.OnFrame(func(ui.Frame) bool {
		c.Post(fn)
		return false
	})
}
