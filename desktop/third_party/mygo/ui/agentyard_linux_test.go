package ui_test

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/internal/linux"
	"github.com/egoist/mygo/ui"
)

// This binary, run again, is an app whose window has a field, and loses the
// keyboard to another window and gets it back.
func init() {
	if os.Getenv("AGENTYARD_TEST_INPUT_FOCUS") == "" {
		return
	}
	mygo.App.WhenReady(func() {
		var field *ui.TextInputElement
		w := mygo.NewWindow(mygo.WindowOptions{Title: "a", Width: 400, Height: 300, Content: ui.View(func() {
			field = ui.TextInput(ui.NewSignal(""))
		})})
		has := linux.TestInputFocus(w.NativeHandle())
		var other *mygo.Window
		for i, do := range []func(){
			func() { w.Update(func() { field.Focus() }); w.Focus() },
			func() { fmt.Println("at first", w.IsFocused(), has()) },
			func() {
				other = mygo.NewWindow(mygo.WindowOptions{Title: "b", Width: 300, Height: 200, Content: ui.View(func() {})})
			},
			func() { other.Focus() },
			func() { fmt.Println("away", w.IsFocused(), has()); other.Close() },
			func() { w.Focus() },
			func() { fmt.Println("back", w.IsFocused(), has()); os.Exit(0) },
		} {
			time.AfterFunc(time.Duration(i+1)*600*time.Millisecond, func() { w.Update(do) })
		}
	})
	fmt.Println(mygo.App.Run())
	os.Exit(4)
}

// A window that gets the keyboard back gives it to its field's input method
// too.
func TestInputMethodAfterAnotherWindow(t *testing.T) {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		t.Skip("no display")
	}
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), "AGENTYARD_TEST_INPUT_FOCUS=1")
	b, err := c.Output()
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	said := string(b)
	if !strings.Contains(said, "at first true") || !strings.Contains(said, "away false") || !strings.Contains(said, "back true") {
		t.Skipf("this desktop didn't move the keyboard between the windows:\n%s", said)
	}
	if want := "at first true true\naway false false\nback true true\n"; said != want {
		t.Errorf("said\n%swant\n%s", said, want)
	}
}
