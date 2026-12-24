package monkey

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/app"
	"github.com/guptap504/agentyard/desktop/ui/keys"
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
