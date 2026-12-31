package apptest

import (
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/internal/fake"
	"github.com/egoist/mygo/internal/platform"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMain(m *testing.M) { os.Exit(Run(m)) }

// A page that has the keyboard lets go of it when the content moves the
// focus elsewhere, as a dialog over the page does, and gets it back with the
// focus (agentyard).
func TestPageKeyboardFollowsFocus(t *testing.T) {
	Reset()
	var win *mygo.Window
	var field *ui.TextInputElement
	open := ui.NewSignal(false)
	show, hidden := ui.NewSignal(false), ui.NewSignal(false)
	var web ui.Element
	back := false
	onMain(func() {
		win = mygo.NewWindow(mygo.WindowOptions{Width: 400, Height: 300, Content: ui.View(func() {
			ui.AfterFrame(func() {
				if back {
					back = false
					web.Focus()
				}
			})
			ui.Column().Children(func() {
				ui.DynamicOn(show.Get, func(on bool) {
					if on {
						v, err := win.NewWebView(mygo.WebViewOptions{URL: "https://x.test"})
						if err != nil {
							t.Error(err)
							return
						}
						web = ui.WebView(v).Hidden(hidden.Get).Style(s.Height(200), s.Width(300))
					}
				})
				field = ui.TextInput(ui.NewSignal(""))
			})
			ui.Dialog(open, func(ui.Element) { ui.Button("OK").Focus() })
		})})
	})
	settle := func() {
		for range 4 {
			time.Sleep(40 * time.Millisecond)
			onMain(func() {})
		}
	}
	settle()
	onMain(func() { win.Update(func() { show.Set(true) }) })
	settle()
	var page *fake.WebView
	var f *fake.Surface
	onMain(func() {
		ws := backend().Windows()
		f = ws[len(ws)-1].Surface().(*fake.Surface)
		page = f.WebViews()[0]
		if f.Press(100, 100) != page {
			t.Error("the press missed the page")
		}
	})
	has := func(want bool, when string) {
		t.Helper()
		settle()
		onMain(func() {
			if page.Focused != want {
				t.Errorf("%s: the page has the keyboard: %v", when, page.Focused)
			}
		})
	}
	has(true, "pressed")
	onMain(func() { page.UnhandledKey(platform.ModCtrl, platform.KeyK) })
	has(true, "a key it left unhandled")
	onMain(func() { win.Update(func() { open.Set(true) }) })
	has(false, "under a dialog")
	onMain(func() { win.Update(func() { open.Set(false) }) })
	has(true, "after the dialog")
	onMain(func() { win.Update(func() { field.Focus() }) })
	has(false, "the field has the focus")
	onMain(func() { win.Update(func() { web.Focus() }) })
	has(true, "given the focus")
	onMain(func() { win.Update(func() { hidden.Set(true) }) })
	has(false, "hidden")
	// In the frame that shows it again, before the page is back in the window.
	onMain(func() { win.Update(func() { hidden.Set(false); back = true }) })
	has(true, "given the focus as it's shown again")
	// Left and shown again with nothing else focused meanwhile.
	onMain(func() { win.Update(func() { hidden.Set(true) }) })
	has(false, "hidden again")
	onMain(func() { win.Update(func() { hidden.Set(false); back = true }) })
	has(true, "shown again, for the second time")
}
