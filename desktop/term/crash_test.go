package term

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/internal/crash"
)

// A panic in what the terminal does with a program's output ends that attach
// and no more: it says so, tries again, and has the whole screen back.
func TestPanicInTheOutput(t *testing.T) {
	quick(t)
	var heard atomic.Int32
	ui.OnPanic(func(*ui.PanicError) { heard.Add(1) })
	crash.Handle(func(*crash.Error, bool) { heard.Add(1) })
	t.Cleanup(func() { ui.OnPanic(nil); crash.Handle(nil) })
	f := newFake(t)
	var broke atomic.Bool
	r := start(t, f, func(o *Options) {
		title := o.OnTitle
		o.OnTitle = func(s string) {
			if s == "boom" && broke.CompareAndSwap(false, true) {
				panic("a bug in the title")
			}
			title(s)
		}
	})
	r.live()
	f.program("before \x1b]2;boom\x1b\\after")
	r.wait("another attach", func() bool { return get(f, func() int { return f.attaches }) >= 2 && r.State() == Live })
	r.frame()
	if !strings.Contains(r.Text(), "before after") {
		t.Errorf("text %q", r.Text())
	}
	if heard.Load() != 1 {
		t.Errorf("heard of %d panics", heard.Load())
	}
	r.Paste("x") // no lock is held
	if got := r.sent("x"); got != "x" {
		t.Errorf("sent %q", got)
	}
}
