package shell

import "testing"

// Another start of the app can come before this one is ready.
func TestToFrontBeforeReady(t *testing.T) {
	h := &Host{}
	h.ToFront()
	h.Reopen()
	if h.Window() != nil {
		t.Error("a window without an app")
	}
}
