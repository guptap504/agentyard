package canvas

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/ui/keys"
)

// The page is told every key of the app, on each platform, but those that
// are its own: Find, and the text's size, with which it zooms the drawing.
// Finding in the files is the app's, though on macOS it's on Find's letter.
func TestPageKnowsTheKeys(t *testing.T) {
	for _, m := range []keys.Map{{Mac: true}, {}} {
		var got struct{ Keys []key }
		if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(script(m, true), "window.agentyard = "), ";")), &got); err != nil {
			t.Fatal(err)
		}
		want := 0
		m.Each(func(a keys.Action, _ ui.Modifiers, _ ui.Key) {
			if !keys.PageKeeps(a) {
				want++
			}
		})
		if len(got.Keys) != want || want < 30 {
			t.Errorf("mac %v: %d keys, want %d", m.Mac, len(got.Keys), want)
		}
		for i, k := range got.Keys {
			find := k.Key == "f" && k.Shift != m.Mac // ⌘F and Ctrl+Shift+F
			size := k.Code == "Equal" || k.Code == "Minus" || k.Code == "Digit0" || k.Key == "=" || k.Key == "+" || k.Key == "-" || k.Key == "0"
			if k.Key == "" && k.Code == "" || find || size || k.Meta == k.Ctrl {
				t.Errorf("mac %v: key %d is %+v", m.Mac, i, k)
			}
		}
	}
}
