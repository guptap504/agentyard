package editor_test

import (
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/desktop/core/coretest"
	"github.com/guptap504/agentyard/desktop/ui/keys"
	"github.com/guptap504/agentyard/desktop/uitest"
)

// Made-up files that have every kind of thing a theme colours.
const (
	goFile = `// Package tally counts words. It's made up, to look at.
package tally

import (
	"errors"
	"fmt"
	"strings"
)

const maxWords = 4096

var errEmpty = errors.New("tally: nothing to count")

// Counter keeps how often each word was seen.
type Counter struct {
	seen  map[string]int
	total int
	fold  bool // "Word" and "word" are one
}

func New(fold bool) *Counter {
	return &Counter{seen: map[string]int{}, fold: fold}
}

// Add counts the words of a line and says how many there were.
func (c *Counter) Add(line string) (int, error) {
	words := strings.Fields(line)
	if len(words) == 0 {
		return 0, errEmpty
	}
	for i, w := range words {
		if c.fold {
			w = strings.ToLower(w)
		}
		if c.total+i >= maxWords {
			return i, fmt.Errorf("tally: over %d words (%q is one too many)\n", maxWords, w)
		}
		c.seen[w]++
	}
	c.total += len(words)
	return len(words), nil
}

func (c *Counter) Top(n int) []string {
	out := make([]string, 0, n)
	for w, k := range c.seen {
		if k > 1 && len(out) < n {
			out = append(out, fmt.Sprintf("%s ×%d", w, k))
		}
	}
	return out[:min(n, len(out))]
}

func ratio(a, b float64) float64 {
	if b == 0 {
		return 0.0
	}
	return (a / b) * 100 // a percentage
}
`
	pyFile = `"""Made-up weather maths, to look at."""
from dataclasses import dataclass, field
import math

FREEZING = 273.15
UNITS = {"c": "°C", "f": "°F", "k": "K"}


@dataclass
class Reading:
    place: str
    kelvin: float
    tags: list[str] = field(default_factory=list)

    @property
    def celsius(self) -> float:
        return self.kelvin - FREEZING

    def show(self, unit: str = "c") -> str:
        if unit not in UNITS:
            raise ValueError(f"no unit {unit!r}\n")
        value = {"c": self.celsius, "f": self.celsius * 9 / 5 + 32, "k": self.kelvin}[unit]
        return f"{self.place}: {value:.1f}{UNITS[unit]}"


def mean(readings: list[Reading]) -> float | None:
    # Nothing to average is no temperature at all.
    if not readings:
        return None
    return sum(r.kelvin for r in readings) / len(readings)


def spread(readings):
    m = mean(readings)
    if m is None:
        return 0.0
    return math.sqrt(sum((r.kelvin - m) ** 2 for r in readings) / len(readings))


if __name__ == "__main__":
    rs = [Reading("Oslo", 268.4, ["cold"]), Reading("Cairo", 0x12F + 0.5), Reading("Lima", 2.92e2)]
    for r in rs:
        print(r.show("f"), [t.upper() for t in r.tags if len(t) > (1 + 2)])
    print(mean(rs) is not None and True, spread(rs))
`
	mdFile = `# Tally

A made-up page, *to look at*. It counts **words**, and that's all.

## Use it

1. Make a counter: ` + "`tally.New(true)`" + `
2. Give it lines
3. Ask for the [top words](https://example.com/top)

> Words are what ` + "`strings.Fields`" + ` says they are.

` + "```go" + `
c := tally.New(true)
n, err := c.Add("the cat and the hat")
fmt.Println(n, err, c.Top(3)) // 5 <nil> [the ×2]
` + "```" + `

### Limits

- at most ~~1024~~ 4096 words
- no <b>HTML</b>, no pictures

| word | count |
|------|------:|
| the  |     2 |
`
)

func looks(r *uitest.Rig) {
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Files["web"]["tally.go"] = goFile
		m.Files["web"]["weather.py"] = pyFile
		m.Files["web"]["TALLY.md"] = mdFile
		m.Files["web"]["long.go"] = strings.Repeat(goFile, 40)
	})
}

// allKinds adds a file of each kind that has an icon, and a second tally.go.
func allKinds(r *uitest.Rig) {
	looks(r)
	r.Daemon.Update(func(m *coretest.Mesh) {
		m.Files["web"]["pkg/tally/tally.go"] = goFile
		m.Files["web"]["pkg/tally/tally_test.go"] = "package tally\n"
		for _, f := range []string{"Dockerfile", ".gitignore", "go.mod", "go.sum", "app.ts", "main.js", "config.yaml", "index.html", "styles.css", "deploy.sh", "lib.rs", "logo.png", "notes.txt"} {
			m.Files["web"][f] = "made up\n"
		}
	})
}

// pick chooses an item of the editor's menu.
func pick(r *uitest.Rig, item ...string) {
	r.T.Helper()
	r.Click("Editor commands")
	if err := r.ChooseMenuItem(item...); err != nil {
		r.T.Fatal(err)
	}
	r.Settle()
}

// textWidth is how wide a file's text is on screen.
func textWidth(r *uitest.Rig, file string) float32 {
	r.T.Helper()
	x, ok := r.AccessByRole(ui.RoleTextField, file)
	if !ok {
		r.T.Fatalf("no text of %s on screen", file)
	}
	return x.Bounds.W
}

// The same made-up files in light and dark (AGENTYARD_SHOTS), a merge and
// the minimap.
func TestLooks(t *testing.T) {
	r := open(t, uitest.Options{Before: allKinds, StateDir: t.TempDir()})
	for r.HasText("Dismiss") || func() bool { _, ok := r.AccessByRole(ui.RoleButton, "Dismiss"); return ok }() {
		r.Click("Dismiss") // the toasts, which a page ends above
		r.Settle()
	}
	for _, f := range []struct {
		name string
		line int
	}{{"tally.go", 34}, {"weather.py", 22}, {"TALLY.md", 1}} {
		f, line := f.name, f.line
		show(r, f)
		r.Settle()
		r.Has("Ln 1, Col 1")
		for range line - 1 { // into what the line above the text names
			r.Key(0, ui.KeyDown)
		}
		r.Settle()
		r.Shots("editor-" + f)
	}
	// Two files of one name, one of them unsaved, and the folders unfolded.
	click(r, "pkg")
	r.Until("pkg", func() bool { return r.HasExactText("tally") })
	click(r, "tally")
	r.Until("pkg/tally", func() bool { return r.HasExactText("tally_test.go") })
	click(r, "tally.go") // the first of the two in the tree
	r.Has("Ln 1, Col 1")
	r.Type("// A draft.\n")
	r.Settle()
	r.Shots("editor-tabs")
	r.Press(keys.GoFile)
	r.Settle()
	r.Type("ta")
	r.Settle()
	r.Shots("editor-go-to-file")
	r.Key(0, ui.KeyEscape)
	r.Settle()
	show(r, "long.go")
	pick(r, "Minimap")
	if x, ok := r.AccessByRole(ui.RoleTextField, "long.go"); ok {
		for range 21 { // into the middle of a function, 400 lines down
			r.Scroll(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2}, 0, 400)
		}
		r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2})
	}
	r.Settle()
	r.Shots("editor-minimap")
	pick(r, "Minimap")
	// The agent rewrites a file that has unsaved changes: the merge.
	click(r, "pkg") // folded: the other tally.go
	r.Settle()
	click(r, "tally.go")
	r.Key(ui.Cmd, ui.KeyHome)
	r.Type("// Mine: a note on top.\n")
	r.Settle()
	write(r, "tally.go", strings.NewReplacer("maxWords = 4096", "maxWords = 1 << 12", "\treturn (a / b) * 100 // a percentage\n", "\treturn a / b\n",
		"fold  bool // \"Word\" and \"word\" are one", "fold  bool\n\tskip  []string // words that don't count").Replace(goFile))
	r.Has("Save the merge")
	r.Shots("editor-merge")
}

// The minimap is off until it's asked for, remembered as the wrap is, and
// gives way where the text has too little room.
func TestMinimap(t *testing.T) {
	dir := t.TempDir()
	r := open(t, uitest.Options{Mesh: calm(), Before: looks, StateDir: dir}, "long.go")
	full := textWidth(r, "long.go")
	pick(r, "Minimap")
	with := textWidth(r, "long.go")
	if with >= full || full-with > 120 {
		t.Fatalf("the text is %v wide, and %v beside the minimap", full, with)
	}
	// A click in it goes there, and leaves the keyboard with the text.
	x, _ := r.AccessByRole(ui.RoleTextField, "long.go")
	r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W + 43, Y: x.Bounds.Y + x.Bounds.H - 30})
	r.Settle()
	r.Has("Ln 1, Col 1")
	r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2})
	r.Settle()
	r.Hasnt("Ln 1, Col 1")
	line := 0
	for _, text := range r.Texts() {
		fmt.Sscanf(text, "Ln %d,", &line)
	}
	if line < 100 { // a row of it is a line of the text
		t.Errorf("a click near the minimap's end showed line %d", line)
	}
	r.Type("x")
	r.Settle()
	r.Has("unsaved")
	r.Key(ui.Cmd, ui.KeyZ)
	// Another file has one too, and the first still has its own.
	show(r, "tally.go")
	if got := textWidth(r, "tally.go"); got != with {
		t.Errorf("tally.go is %v wide, long.go %v", got, with)
	}
	// A text's part too narrow for one has none, and has it again with room.
	r.Resize(820, 840)
	r.Settle()
	narrow := textWidth(r, "tally.go")
	pick(r, "Minimap")
	if got := textWidth(r, "tally.go"); got != narrow || narrow >= 560 {
		t.Errorf("in a narrow window the text is %v wide with the minimap on, %v with it off", narrow, got)
	}
	pick(r, "Minimap")
	r.Resize(1320, 840)
	r.Settle()
	if got := textWidth(r, "tally.go"); got != with {
		t.Errorf("wide again, the text is %v wide, not %v", got, with)
	}
	// The palette has it too.
	r.Press(keys.Palette)
	r.Type("minimap")
	r.Settle()
	r.Has("Minimap: off")
	r.Key(0, ui.KeyEnter)
	r.Settle()
	if got := textWidth(r, "tally.go"); got != full {
		t.Errorf("without the minimap the text is %v wide, not %v", got, full)
	}
	pick(r, "Minimap")
	// The next start has it as it was left.
	again := open(t, uitest.Options{Before: looks, StateDir: dir}, "long.go")
	if got := textWidth(again, "long.go"); got != with {
		t.Errorf("after a restart the text is %v wide, not %v", got, with)
	}
	pick(again, "Minimap")
	if got := textWidth(open(t, uitest.Options{Before: looks, StateDir: dir}, "long.go"), "long.go"); got != full {
		t.Errorf("turned off, a restart has the text %v wide, not %v", got, full)
	}
}

// The caret glides to where a key moves it, and then the editor is at rest:
// with the minimap too it draws nothing but the caret's blink.
func TestRichIdle(t *testing.T) {
	r := open(t, uitest.Options{Before: looks, StateDir: t.TempDir()}, "long.go")
	pick(r, "Minimap")
	x, _ := r.AccessByRole(ui.RoleTextField, "long.go")
	r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2})
	r.Key(0, ui.KeyHome)
	r.Advance(time.Second)
	r.Settle()
	r.Key(0, ui.KeyRight) // a short move: a long one jumps
	if !r.FrameRequested() {
		t.Error("the caret jumps: it doesn't glide")
	}
	r.Advance(time.Second)
	r.Settle()
	if r.Animating() || r.FrameRequested() {
		t.Error("the editor draws while nothing happens")
	}
	before := r.Stats()
	r.Advance(10 * time.Second)
	got := r.Stats()
	if n := got.Frames - before.Frames; n > 22 { // the blink, twice a second
		t.Errorf("%d frames in 10 s at rest", n)
	}
	if n := got.Shaped - before.Shaped; n > 0 {
		t.Errorf("%d texts shaped at rest", n)
	}
	// The caret stops blinking after half a minute: then nothing at all.
	r.Advance(30 * time.Second)
	before = r.Stats()
	r.Advance(30 * time.Second)
	if n := r.Stats().Frames - before.Frames; n > 1 { // Advance's own
		t.Errorf("%d frames in 30 s with the caret at rest", n)
	}
}

// Hands all over an editor with its minimap: clicks, drags and the wheel on
// the minimap, typing, emptying and undoing the text, folds, wrap, the theme,
// the window's size, other files, and the agent writing the file meanwhile.
// Nothing breaks (uitest fails a test on a panic), the keyboard stays the
// text's, and what was typed can be undone. AGENTYARD_FUZZ=<steps> runs longer.
func TestMinimapHands(t *testing.T) {
	files := map[string]string{
		"empty.go": "", "one.go": "package one", "long.go": strings.Repeat(goFile, 40), "wide.json": `{"a":[` + strings.Repeat(`{"k":"v","n":[1,2,3]},`, 4000) + `{}]}`,
		"odd.py": "x = 1\r\n\tif x:\r\n\u202e\x00 = '\U0001f600 日本'\r\n" + strings.Repeat("(", 300) + "\n", "notes.md": mdFile,
	}
	names := []string{"empty.go", "one.go", "long.go", "wide.json", "odd.py", "notes.md"}
	steps, seeds := 120, uint64(4)
	if n, err := strconv.Atoi(os.Getenv("AGENTYARD_FUZZ")); err == nil {
		steps, seeds = n, 24
	}
	for seed := range seeds {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			rnd := rand.New(rand.NewPCG(seed, 11))
			r := open(t, uitest.Options{StateDir: t.TempDir(), Before: func(r *uitest.Rig) {
				r.Daemon.Update(func(m *coretest.Mesh) {
					maps.Copy(m.Files["web"], files)
				})
			}}, names...)
			r.Click(hideSide) // nothing but the minimap is right of the text
			pick(r, "Minimap")
			file := names[len(names)-1]
			field := func() (ui.AccessInfo, bool) { return r.AccessByRole(ui.RoleTextField, file) }
			for step := range steps {
				x, ok := field()
				if !ok { // a merge, or a preview
					switch {
					case r.HasText("Keep yours"):
						r.Click("Keep yours")
					case r.HasText("Edit"):
						r.Click("Edit")
					default:
						t.Fatalf("step %d: no text of %s on screen: %s", step, file, strings.Join(r.Texts(), " | "))
					}
					r.Settle()
					continue
				}
				in := ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H*rnd.Float32()}
				mini := func() ui.Point {
					return ui.Point{X: x.Bounds.X + x.Bounds.W + 8 + 70*rnd.Float32(), Y: x.Bounds.Y + x.Bounds.H*rnd.Float32()}
				}
				switch rnd.IntN(20) {
				case 0, 1:
					r.ClickAt(mini())
				case 2:
					r.Drag(mini(), mini())
				case 3:
					r.Scroll(mini(), 0, float32(rnd.IntN(4000)-1000))
				case 4:
					r.Scroll(in, float32(rnd.IntN(600)-100), float32(rnd.IntN(40000)-10000))
				case 5:
					r.ClickAt(in)
					r.Type("{[(\"mini\n\t")
				case 6:
					r.ClickAt(in)
					for range rnd.IntN(30) {
						r.Key(0, ui.KeyEnter)
					}
				case 7:
					r.ClickAt(in)
					r.Key(ui.Cmd, ui.KeyA)
					r.Key(0, ui.KeyBackspace)
				case 8:
					r.ClickAt(in)
					for range rnd.IntN(6) {
						r.Key(ui.Cmd, ui.KeyZ)
					}
				case 9:
					r.ClickAt(in)
					r.Key(ui.Cmd|ui.Shift, ui.KeyZ)
				case 10, 11, 12: // the menu's button needs a window wide enough to show it
					r.Resize(1320, 840)
					r.Settle()
					pick(r, [][]string{{"Folding", "Fold everything"}, {"Folding", "Unfold everything"}, {"Folding", "Fold"}, {"Wrap long lines"}, {"Minimap"}, {"Minimap"}}[rnd.IntN(6)]...)
				case 13:
					r.SetDark(rnd.IntN(2) == 0)
				case 14:
					r.Resize(float32(720+rnd.IntN(1000)), float32(480+rnd.IntN(600))) // from the window's least
				case 15:
					file = names[rnd.IntN(len(names))]
					r.Resize(1320, 840) // its tab may be out of a narrow window
					r.Settle()
					r.Click(file)
				case 16:
					r.ClickAt(in)
					r.Key(ui.Cmd, []ui.Key{ui.KeyEnd, ui.KeyHome, ui.KeyDown, ui.KeyUp}[rnd.IntN(4)])
					r.Key(0, []ui.Key{ui.KeyPageDown, ui.KeyPageUp}[rnd.IntN(2)])
				case 17:
					write(r, file, strings.Repeat("agent wrote this\n", rnd.IntN(3000)))
				case 18:
					r.Advance(time.Duration(rnd.IntN(40)) * time.Second)
				case 19:
					r.ClickAt(in)
					r.Type(strings.Repeat("x", rnd.IntN(3000)))
				}
				r.Settle()
			}
			// It still is an editor: what's typed goes into the text, and comes
			// out again.
			r.Resize(1320, 840)
			r.SetDark(false)
			r.Settle()
			for range 3 {
				if _, ok := field(); ok {
					break
				}
				if r.HasText("Keep yours") {
					r.Click("Keep yours")
				} else if r.HasText("Edit") {
					r.Click("Edit")
				}
				r.Settle()
			}
			x, ok := field()
			if !ok {
				t.Fatalf("no text of %s at the end: %s", file, strings.Join(r.Texts(), " | "))
			}
			r.ClickAt(ui.Point{X: x.Bounds.X + x.Bounds.W/2, Y: x.Bounds.Y + x.Bounds.H/2})
			if at := x.Bounds.X + x.Bounds.W + 40; at < 1320 { // the minimap is there: it takes no keys
				r.ClickAt(ui.Point{X: at, Y: x.Bounds.Y + 30})
			}
			r.Key(ui.Cmd, ui.KeyA)
			r.Type("typed last")
			r.Settle()
			r.SetClipboard("")
			r.Key(ui.Cmd, ui.KeyA)
			r.Key(ui.Cmd, ui.KeyC)
			if got := r.Clipboard(); got != "typed last" {
				t.Errorf("the text is %.80q after typing over all of it", got)
			}
			r.Key(ui.Cmd, ui.KeyZ)
			r.Settle()
			r.Key(ui.Cmd, ui.KeyA)
			r.Key(ui.Cmd, ui.KeyC)
			if got := r.Clipboard(); got == "typed last" {
				t.Error("undo didn't take the typing back")
			}
		})
	}
}
