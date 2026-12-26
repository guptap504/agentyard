package kit

import (
	"math"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/guptap504/agentyard/desktop/ui/icon"
)

func luminance(c s.Color) float64 {
	ch := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(c.R) + 0.7152*ch(c.G) + 0.0722*ch(c.B)
}

// Every kind of file has an icon and a colour, and the colour shows on what
// the icons are drawn on: the page, the sidebar, a dialog and the chosen
// row, in light and in dark (3:1, WCAG's for what isn't text).
func TestFileIconsShow(t *testing.T) {
	grounds := [2][]string{{"#ffffff", "#fafafa", "#f5f5f5"}, {"#0a0a0a", "#171717", "#262626"}}
	for k := range icon.FileKinds {
		if k.Icon() == nil {
			t.Errorf("kind %d has no icon", k)
		}
		if k != icon.FileOther && k != icon.FileDocker && k != icon.FileGit && k.Icon() == icon.File {
			t.Errorf("kind %d has the plain file's icon", k)
		}
		for dark, hex := range fileHues[k] {
			if hex == "" {
				t.Fatalf("kind %d has no colour", k)
			}
			c := luminance(s.Hex(hex))
			for _, g := range grounds[dark] {
				b := luminance(s.Hex(g))
				hi, lo := max(c, b), min(c, b)
				if r := (hi + 0.05) / (lo + 0.05); r < 3 {
					t.Errorf("kind %d, dark %d: %s on %s is %.2f:1", k, dark, hex, g, r)
				}
			}
		}
	}
	if icon.FileKind(200).Icon() != icon.File {
		t.Error("a kind there isn't has no icon")
	}
}
