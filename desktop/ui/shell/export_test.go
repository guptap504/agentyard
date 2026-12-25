package shell

import "github.com/egoist/mygo"

// Unfocused has every window be behind another app's, as the system tells it,
// until the function it returns is called.
func Unfocused() (back func()) {
	was := focused
	focused = func(*mygo.Window) bool { return false }
	return func() { focused = was }
}
