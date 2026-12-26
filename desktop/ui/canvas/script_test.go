package canvas

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// The page is told every key of the app but Find, on each platform: finding
// in the files too, which on macOS is on the same letter.
func TestPageKnowsTheKeys(t *testing.T) {
	for _, m := range []keys.Map{{Mac: true}, {}} {
		var got struct{ Keys []key }
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(script(m, true), "window.agentyard = "), ";")), &got); err != nil {
			t.Fatal(err)
		}
		want := -1
		m.Each(func(keys.Action, ui.Modifiers, ui.Key) { want++ })
		if len(got.Keys) != want {
			t.Errorf("mac %v: %d keys, want %d", m.Mac, len(got.Keys), want)
		}
		for i, k := range got.Keys {
			find := k.Key == "f" && k.Shift != m.Mac // ⌘F and Ctrl+Shift+F; ⌘⇧F finds in the files
			if k.Key == "" && k.Code == "" || find || k.Meta == k.Ctrl {
				t.Errorf("mac %v: key %d is %+v", m.Mac, i, k)
			}
		}
	}
}
