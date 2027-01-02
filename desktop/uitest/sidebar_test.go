package uitest

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/internal/registry"
	"github.com/guptap504/agentyard/internal/state"
)

// edgeAt is where the sidebar ends: its handle's middle, and it checks that
// what's beside it begins there, and the button to hide it is in it.
func edgeAt(t *testing.T, r *Rig) float32 {
	t.Helper()
	side, view := rect(t, r, "Agents"), rect(t, r, "Terminal")
	at := side.X + side.W
	if side.X != 0 || view.X != at+1 {
		t.Errorf("the sidebar is from %v to %v, and the view from %v", side.X, at, view.X)
	}
	if b := rect(t, r, "Hide the sidebar"); b.X+b.W != at-8 {
		t.Errorf("the sidebar ends at %v, and its button at %v", at, b.X+b.W)
	}
	r.MoveTo(ui.Point{X: at, Y: 300})
	if c := r.Cursor(); c != s.CursorResizeEW {
		t.Errorf("the pointer on the edge at %v is %v", at, c)
	}
	r.MoveTo(ui.Point{X: 600, Y: 300})
	return at
}

func drag(r *Rig, from, to float32) {
	r.Drag(ui.Point{X: from, Y: 300}, ui.Point{X: to, Y: 300})
	r.Settle()
}

func wantEdge(t *testing.T, r *Rig, what string, want float32) {
	t.Helper()
	if at := edgeAt(t, r); at != want {
		t.Errorf("%s: the sidebar is %v wide, want %v", what, at, want)
	}
}

func TestSidebarWidth(t *testing.T) {
	dir := t.TempDir()
	r := New(t, Options{StateDir: dir})
	r.Go("api")
	wantEdge(t, r, "at first", app.SidebarUsual)
	r.Shots("sidebar-usual")
	drag(r, app.SidebarUsual, 330)
	wantEdge(t, r, "dragged", 330)
	drag(r, 330, 1200)
	wantEdge(t, r, "dragged past the widest", app.SidebarMax)
	r.Shots("sidebar-widest")
	drag(r, app.SidebarMax, 5)
	wantEdge(t, r, "dragged past the narrowest", app.SidebarMin)
	r.Shots("sidebar-narrowest")

	again := New(t, Options{StateDir: dir})
	again.Go("api")
	wantEdge(t, again, "after a start", app.SidebarMin)

	r.ClickCount(ui.Point{X: app.SidebarMin, Y: 300}, 2)
	r.Settle()
	wantEdge(t, r, "after a double click", app.SidebarUsual)
}

// Each step of a drag shows at once: nothing slides after the pointer.
func TestSidebarKeepsUpWithThePointer(t *testing.T) {
	r := New(t)
	r.Go("api")
	r.Press(keys.ToggleSidebar) // it slid before
	r.Advance(time.Second)
	r.Press(keys.ToggleSidebar)
	r.Advance(time.Second)
	p := ui.Point{X: app.SidebarUsual, Y: 300}
	r.MoveTo(p)
	r.Tester.Press(p, 0)
	for _, x := range []float32{300, 340.5, 290, 420} {
		r.MoveTo(ui.Point{X: x, Y: 300})
		r.Frame()
		if b, v := rect(t, r, "Hide the sidebar"), rect(t, r, "Terminal"); b.X != x-36 || v.X != x+1 {
			t.Errorf("the pointer at %v: the button at %v, the view at %v", x, b.X, v.X)
		}
	}
	r.Release(ui.Point{X: 420, Y: 300})
}

func TestSidebarWidthByKeyboard(t *testing.T) {
	r := New(t)
	r.Go("api")
	r.Press(keys.Controls) // from the terminal, to the sidebar's button
	for range 60 {
		if focused(r) == "Sidebar width" {
			break
		}
		r.KeyPress(0, ui.KeyTab)
		r.Settle()
	}
	if f := focused(r); f != "Sidebar width" {
		t.Fatalf("Tab didn't come to the sidebar's edge, but to %q", f)
	}
	r.Shots("sidebar-edge-focused")
	r.KeyPress(0, ui.KeyRight)
	r.Settle()
	wantEdge(t, r, "Right", app.SidebarUsual+10)
	for range 50 {
		r.KeyPress(0, ui.KeyLeft)
	}
	r.Settle()
	wantEdge(t, r, "Left, often", app.SidebarMin)
	if n, ok := r.AccessByRole(ui.RoleSplitter, "Sidebar width"); !ok || n.Value != strconv.Itoa(int(app.SidebarMin)) {
		t.Errorf("a screen reader gets %+v", n)
	}
	r.Press(keys.Controls)
	r.Settle()
	if f := focused(r); f != "Terminal" {
		t.Errorf("from the edge the keyboard went to %q", f)
	}
}

func TestSidebarWidthNonsense(t *testing.T) {
	for stored, want := range map[string]float32{
		"0": app.SidebarMin, "-300": app.SidebarMin, "1e30": app.SidebarMax, "1e99": app.SidebarUsual, `"wide"`: app.SidebarUsual,
		"null": app.SidebarMin, "[300]": app.SidebarUsual, "NaN": app.SidebarUsual, "300": 300,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "prefs.json"), []byte(`{"sidebar-width": `+stored+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		r := New(t, Options{StateDir: dir})
		r.Go("api")
		wantEdge(t, r, stored, want)
	}
}

// A narrow window takes from the sidebar, and gives it back.
func TestSidebarInANarrowWindow(t *testing.T) {
	for name, c := range map[string]struct {
		bar  ui.TitleBar
		w    float32
		want float32
	}{"mac": {MacBar, 760, 259}, "windows": {WindowsBar, 900, 261}} {
		r := New(t, Options{TitleBar: c.bar})
		r.Go("api")
		drag(r, app.SidebarUsual, 450)
		r.Resize(c.w, 460)
		r.Settle()
		wantEdge(t, r, name+", narrow", c.want)
		if m := rect(t, r, "Menu"); m.X+m.W > c.w-c.bar.Right {
			t.Errorf("%s: Menu ends at %v, under the window's buttons", name, m.X+m.W)
		}
		r.Shots("sidebar-small-window-" + name)

		// Hidden and shown while it's narrow.
		r.Press(keys.ToggleSidebar)
		r.Advance(time.Second)
		if v := rect(t, r, "Terminal"); v.X != 0 {
			t.Errorf("%s: the view begins at %v with the sidebar hidden", name, v.X)
		}
		r.MoveTo(ui.Point{X: c.want, Y: 300})
		if r.Cursor() == s.CursorResizeEW {
			t.Errorf("%s: the hidden sidebar's edge can be dragged", name)
		}
		r.Press(keys.ToggleSidebar)
		r.Advance(time.Second)
		wantEdge(t, r, name+", shown again", c.want)

		r.Resize(1320, 840)
		r.Settle()
		wantEdge(t, r, name+", wide again", 450)
		if got := core.Pref[float32](r.Core, "sidebar-width", 0); got != 450 {
			t.Errorf("%s: %v is remembered", name, got)
		}

		// Full screen has no buttons of the window's.
		r.SetTitleBar(ui.TitleBar{})
		r.Settle()
		wantEdge(t, r, name+", full screen", 450)
	}
}

// It slides from and to the width it has, all of it together.
func TestSidebarSlidesAtEveryWidth(t *testing.T) {
	for _, w := range []float32{app.SidebarMin, 333, app.SidebarMax} {
		r := New(t)
		r.Go("api")
		drag(r, app.SidebarUsual, w)
		r.Tester.Click("Hide the sidebar")
		r.Frame()
		r.Advance(80 * time.Millisecond)
		if v := rect(t, r, "Terminal"); v.X <= 0 || v.X >= w {
			t.Errorf("%v: under way the view is at %v", w, v.X)
		}
		r.Shots("sidebar-hidden-" + strconv.Itoa(int(w)))
		r.Advance(time.Second)
		if v := rect(t, r, "Terminal"); v.X != 0 {
			t.Errorf("%v: hidden, the view is at %v", w, v.X)
		}
		r.Tester.Click("Show the sidebar")
		r.Frame()
		r.Advance(80 * time.Millisecond)
		if v := rect(t, r, "Terminal"); v.X <= 0 || v.X >= w {
			t.Errorf("%v: on its way back the view is at %v", w, v.X)
		}
		r.Advance(time.Second)
		wantEdge(t, r, "shown again", w)
	}
}

// The narrowest still has of each row what it's for, and the widest has names
// whole that were cut off: an agent's, a subagent's and a machine's.
func TestSidebarRowsAtEveryWidth(t *testing.T) {
	const long = "customer-billing-and-invoices"
	for name, bar := range map[string]ui.TitleBar{"mac": MacBar, "windows": WindowsBar} {
		m := coretest.Sample()
		m.AddInstances(3)
		for i := range m.Snap.Cards {
			if c := &m.Snap.Cards[i]; c.Address == "billing" {
				c.Address, c.Name = long, long
				c.State, c.Silent = state.Working, &registry.Silence{Since: time.Now().Add(-20 * time.Minute), Tool: "Bash"}
			}
		}
		r := New(t, Options{Mesh: m, TitleBar: bar})
		r.Go("api")
		// row is how wide the long name is, and the sidebar's texts that are
		// cut off.
		row := func() (wide float32, cut []string) {
			boxes, _ := r.Boxes()
			for _, b := range boxes {
				if b.Text == "" || b.Rect.X >= r.App.SidebarWidth.Peek() {
					continue
				}
				if b.Text == long {
					wide = b.Rect.W
				}
				if b.Ellipsis || b.LostX > 1.5 {
					cut = append(cut, b.Text)
				}
			}
			return wide, cut
		}
		drag(r, app.SidebarUsual, app.SidebarMin)
		if w, cut := row(); w < 40 || !slices.Equal(cut, []string{long}) {
			t.Errorf("%s: at the narrowest the long name has %v, and cut off are %q", name, w, cut)
		}
		r.Shots("sidebar-rows-narrowest-" + name)
		drag(r, app.SidebarMin, app.SidebarMax)
		if _, cut := row(); len(cut) > 0 {
			t.Errorf("%s: at the widest %q are cut off", name, cut)
		}
		r.Shots("sidebar-rows-widest-" + name)
	}
}
