package monkey

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
	"github.com/guptap504/agentyard/internal/control"
)

// A long folder gives way to the tab beside it.
func TestLongFolderBesideChanges(t *testing.T) {
	r := rig(t, 1000, 700, func(m *coretest.Mesh) {
		for i := range m.Snap.Cards {
			if m.Snap.Cards[i].Name == "web" {
				p := "/Users/me/a-folder-with-quite-a-long-name-for-a-project"
				m.Snap.Cards[i].Path = &p
			}
		}
	})
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	for _, b := range look(r.Tester).boxes {
		if b.Text == "Changes" && (b.Cut || b.Ellipsis) {
			t.Error("Changes is cut off")
		}
	}
	r.Shots("long-folder")
}

// The palette's scroll bar has its own room, right of the shortcuts.
func TestPaletteScrollBar(t *testing.T) {
	r := rig(t, 1000, 700, nil)
	r.Press(keys.Palette)
	r.Settle()
	list, ok := r.Find("Keyboard shortcuts")
	key, ok2 := r.Find(r.App.Keys.Label(keys.Shortcuts))
	if !ok || !ok2 {
		t.Fatal("no row, or no shortcut in it")
	}
	if room := list.X + list.W - key.X - key.W; room < 12 {
		t.Errorf("%.0f right of the shortcut", room)
	}
	r.Shots("palette")
}

// The narrowest window still says which file a diff is of.
func TestDiffNameNarrow(t *testing.T) {
	r := rig(t, 760, 620, nil)
	r.Go("web")
	r.App.ShowPane("web", app.Editor)
	r.Settle()
	r.Click("Changes")
	r.Settle()
	var file string
	for _, b := range look(r.Tester).boxes {
		if b.Clicks && strings.Contains(b.Name, ".ts") {
			file = b.Name
			break
		}
	}
	if file == "" {
		t.Fatal("no changed file")
	}
	r.Click(file)
	r.Until("the diff", func() bool { _, ok := r.AccessNamed("Previous change"); return ok })
	r.Shots("diff-narrow")
	v, in := look(r.Tester), -1
	for i, b := range v.boxes {
		if strings.HasPrefix(b.Name, "Diff of ") {
			in = i
		}
		if in >= 0 && b.Text != "" && strings.HasSuffix(v.boxes[in].Name, b.Text) {
			if b.Shown.W < 40 {
				t.Errorf("%q has %.0f", b.Text, b.Shown.W)
			}
			return
		}
	}
	t.Error("no name over the diff")
}

// A drop-down stays in the window as what opened it is scrolled away.
func TestDropDownStaysInWindow(t *testing.T) {
	r := rig(t, 900, 560, nil)
	r.App.AddProject.Set(&app.AddProject{})
	r.Settle()
	scroll := func(dy float32) {
		r.Scroll(ui.Point{X: 300, Y: 250}, 0, dy)
		r.Settle()
	}
	if err := r.Focus("More options"); err != nil {
		t.Fatal(err)
	}
	r.Key(0, ui.KeyEnter)
	r.Settle()
	at, _ := r.AccessNamed("Runs")
	for range 40 {
		if at, _ = r.AccessNamed("Runs"); at.Bounds.Y > 200 && at.Bounds.Y < 350 {
			break
		}
		scroll(60)
	}
	before := len(look(r.Tester).layers)
	r.ClickAt(at.Bounds.Center())
	r.Settle()
	if len(look(r.Tester).layers) != before+1 {
		t.Fatal("no list opened")
	}
	r.Shots("dropdown")
	for _, dy := range []float32{300, 300, -900, -900} {
		r.Scroll(ui.Point{X: 300, Y: 120}, 0, dy) // beside the list, which scrolls itself
		r.Settle()
		for _, p := range look(r.Tester).problems() {
			t.Errorf("scrolled %.0f: %s", dy, p)
		}
		v := look(r.Tester)
		if len(v.layers) != before+1 {
			t.Fatalf("scrolled %.0f: the list is gone", dy)
		}
		// Under the corner for messages, which is always the last.
		if b := v.boxes[v.layers[before-1].Box].Rect; b.H < 50 || b.Y < 0 || b.Y+b.H > 560 {
			t.Errorf("scrolled %.0f: the list is at %v", dy, b)
		}
	}
	if now, _ := r.AccessNamed("Runs"); now.Bounds.Y < 560 {
		t.Errorf("what opened it is still at %v", now.Bounds)
	}
}

// All the sidebar's foot can say at once, in the lowest window: it scrolls,
// and the agents keep a row.
func TestSidebarFootInALowWindow(t *testing.T) {
	dir := t.TempDir()
	left(dir, "web", "lost", "README.md")
	r := uitest.New(t, uitest.Options{Mesh: meshes["older daemon"](), Width: 760, Height: 460, StateDir: dir, TitleBar: uitest.MacBar})
	r.Daemon.Update(func(m *coretest.Mesh) {
		d := *m.Snap.Daemon
		d.MeshError = strings.Repeat("line 12: did not find expected key. ", 20)
		m.Snap.Daemon, m.Snap.Paused = &d, &control.PauseInfo{All: true}
		m.Snap.Warnings = []string{strings.Repeat("mesh.yaml has a problem. ", 8)}
	})
	r.App.Awake.Set(core.AwakeChanged{Reason: "web works"})
	r.Settle()
	r.Key(0, ui.KeyEscape) // the restore dialog
	r.Settle()
	for i := range 3 {
		if i == 1 {
			r.Sys.InstallUpdate()
			r.Until("installed", func() bool { return r.App.Update.Peek().Installed })
		}
		clean(t, r, "the foot")
	}
	r.Shots("foot")
}
