package crash

import (
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
)

const caught = `goroutine 1 [running]:
runtime/debug.Stack()
	/opt/go/src/runtime/debug/stack.go:26 +0x64
github.com/guptap504/agentyard/internal/crash.do.func1()
	/Users/jane doe/src/agentyard/internal/crash/crash.go:80 +0x44
panic({0x1050?, 0x14000?})
	/opt/go/src/runtime/panic.go:783 +0x120
runtime.panicIndex(0x3)
	/opt/go/src/runtime/panic.go:115 +0x8
github.com/guptap504/agentyard/desktop/ui/editor.(*Pane).open(0x14000123, {0x1, 0x2})
	C:\Users\jane\agentyard\desktop\ui\editor\pane.go:42 +0x1c
github.com/egoist/mygo/ui.(*Button).press(...)
	github.com/egoist/mygo/ui/button.go:9
main.run()
	github.com/guptap504/agentyard/desktop/main.go:120 +0x2c
created by github.com/guptap504/agentyard/internal/crash.Go in goroutine 7
	github.com/guptap504/agentyard/internal/crash/crash.go:101 +0x50
`

func TestFrames(t *testing.T) {
	want := []Frame{
		{"github.com/guptap504/agentyard/desktop/ui/editor.(*Pane).open", "desktop/ui/editor/pane.go:42"},
		{"github.com/egoist/mygo/ui.(*Button).press", "desktop/third_party/mygo/ui/button.go:9"},
		{"main.run", "desktop/main.go:120"},
		{"github.com/guptap504/agentyard/internal/crash.Go", "internal/crash/crash.go:101"},
	}
	if got := Frames([]byte(caught), 9); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
	if got := Frames([]byte(strings.ReplaceAll(caught, "\n", "\r\n")), 2); !reflect.DeepEqual(got, want[:2]) {
		t.Errorf("with Windows' line ends: %+v", got)
	}
}

func TestFramesOfTheGoroutineAtFault(t *testing.T) {
	trace := "fatal error: concurrent map writes\n\ngoroutine 9 [running]:\ngithub.com/guptap504/agentyard/internal/link.(*Link).up(0x1)\n\t/x/link.go:5 +0x1\n\n" +
		"goroutine 1 [chan receive]:\nmain.main()\n\t/x/main.go:8 +0x1\n"
	want := []Frame{{"github.com/guptap504/agentyard/internal/link.(*Link).up", "internal/link/link.go:5"}}
	if got := Frames([]byte(trace), 9); !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}
}

func TestFramesOfNothing(t *testing.T) {
	for _, s := range []string{"", "\n", "\t", "panic(", "a\n\t", "\npanic(\n\t", "x(\n\t\n", "/.\n\t:"} {
		Frames([]byte(s), 5)
	}
	if got := Frames(debug.Stack(), 5); len(got) == 0 || got[len(got)-1].Func == "" {
		t.Errorf("of a real stack: %+v", got)
	}
}
