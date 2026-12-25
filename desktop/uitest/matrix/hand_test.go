package matrix

import (
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/guptap504/agentyard/desktop/uitest/auto"
)

// The person at the app: everything here is a click or a key at a place on
// screen, on something that can be seen there. scrollIntoView stands for the
// wheel.

// want is what to look for on screen: Label is all of the label, unless it
// ends in "…", which stands for any more.
type want struct {
	Role, Label string
	In          string // the label of a group, dialog or list around it
	Last        bool   // the last one that fits, else the first
}

func (x want) String() string {
	s := fmt.Sprintf("%s %q", x.Role, x.Label)
	if x.In != "" {
		s += fmt.Sprintf(" in %q", x.In)
	}
	return s
}

func fits(label, want string) bool {
	if start, ok := strings.CutSuffix(want, "…"); ok && want != "…" {
		return strings.HasPrefix(label, start)
	}
	return label == want
}

// see finds x among the elements in the window.
func see(nodes []auto.Node, x want) (auto.Node, bool) {
	by := map[string]auto.Node{}
	for _, n := range nodes {
		by[n.ID] = n
	}
	var found []auto.Node
	for _, n := range nodes {
		if x.Role != "" && n.Role != x.Role || !fits(n.Label, x.Label) || n.Bounds.Width <= 0 || n.Bounds.Height <= 0 {
			continue
		}
		in := x.In == ""
		for p, ok := by[n.Parent]; ok && !in; p, ok = by[p.Parent] {
			in = fits(p.Label, x.In)
		}
		if in {
			found = append(found, n)
		}
	}
	if len(found) == 0 {
		return auto.Node{}, false
	}
	if x.Last {
		return found[len(found)-1], true
	}
	return found[0], true
}

// find waits for x to be there.
func (w *world) find(x want, long time.Duration) (auto.Node, error) {
	var n auto.Node
	err := w.until(long, "seeing "+x.String(), func() (bool, string) {
		nodes, err := w.c.Tree()
		if err != nil {
			return false, err.Error()
		}
		var ok bool
		n, ok = see(nodes, x)
		return ok, "it isn't there"
	})
	return n, err
}

// gone waits until x isn't there any more.
func (w *world) gone(x want, long time.Duration) error {
	return w.until(long, x.String()+" gone", func() (bool, string) {
		nodes, err := w.c.Tree()
		if err != nil {
			return false, err.Error()
		}
		_, there := see(nodes, x)
		return !there, "it's still there"
	})
}

// click finds x, scrolls to it if need be, and clicks its middle.
func (w *world) click(x want) error { return w.clicks(x, 1, "left") }

func (w *world) clicks(x want, n int, button string) error {
	var at auto.Node
	err := w.until(20*time.Second, "clicking "+x.String(), func() (bool, string) {
		nodes, err := w.c.Tree()
		if err != nil {
			return false, err.Error()
		}
		var ok bool
		if at, ok = see(nodes, x); !ok {
			return false, "it isn't there"
		}
		if at.Is("disabled") {
			return false, "it's disabled"
		}
		if at.Is("offscreen") || !w.whole(nodes, at) {
			_ = w.c.Act(at.ID, "scrollIntoView", "")
			w.c.Idle(time.Second)
			return false, "it's out of sight"
		}
		return true, ""
	})
	if err != nil {
		return err
	}
	ev := map[string]any{"type": "click", "x": at.Bounds.X + at.Bounds.Width/2, "y": at.Bounds.Y + at.Bounds.Height/2, "clicks": n}
	if button != "left" {
		ev["button"] = button
	}
	if err := w.c.Input(ev); err != nil {
		return fmt.Errorf("clicking %s: %w", x, err)
	}
	w.c.Idle(time.Second)
	return nil
}

// whole says that n's middle isn't scrolled out of the list or page it's in.
func (w *world) whole(nodes []auto.Node, n auto.Node) bool {
	y := n.Bounds.Y + n.Bounds.Height/2
	by := map[string]auto.Node{}
	for _, x := range nodes {
		by[x.ID] = x
	}
	for p, ok := by[n.Parent]; ok; p, ok = by[p.Parent] {
		if strings.HasPrefix(strings.ToLower(p.Role), "scroll") && (y < p.Bounds.Y || y > p.Bounds.Y+p.Bounds.Height) {
			return false
		}
	}
	return true
}

// fill clicks a field, takes what's in it out, and types text.
func (w *world) fill(x want, text string) error {
	if err := w.click(x); err != nil {
		return err
	}
	if err := w.c.Key("CmdOrCtrl+A"); err != nil {
		return err
	}
	if err := w.c.Key("Backspace"); err != nil {
		return err
	}
	if text != "" {
		if err := w.c.Input(map[string]any{"type": "text", "text": text}); err != nil {
			return err
		}
	}
	w.c.Idle(time.Second)
	n, err := w.find(x, 5*time.Second)
	if err == nil && n.Value != text {
		err = fmt.Errorf("typed %q in %s, and it has %q", text, x, n.Value)
	}
	return err
}

// choose opens a list and clicks one of its entries.
func (w *world) choose(list want, entry string) error {
	if err := w.click(list); err != nil {
		return err
	}
	return w.click(want{Role: "listItem", Label: entry, Last: true})
}

// has says whether x is on screen now.
func (w *world) has(x want) bool {
	nodes, err := w.c.Tree()
	if err != nil {
		return false
	}
	_, ok := see(nodes, x)
	return ok
}

// texts is every text on screen, for reading what the app says.
func (w *world) texts() string {
	nodes, _ := w.c.Tree()
	var out []string
	for _, n := range nodes {
		if t := n.Label; t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return strings.Join(out, "\n")
}

// said is the toasts, alerts and errors on screen.
func (w *world) said() string {
	nodes, _ := w.c.Tree()
	var out []string
	for _, n := range nodes {
		if (n.Role == "alert" || n.Role == "status" || n.Role == "alertDialog") && n.Label != "" {
			out = append(out, n.Label)
		}
	}
	return strings.Join(out, " | ")
}

var notName = regexp.MustCompile(`[^a-zA-Z0-9.-]+`)

// picture keeps what's on screen, as a picture and as text.
func (w *world) picture(name string) {
	name = notName.ReplaceAllString(name, "-")
	_ = w.c.Picture(w.in("shots", name+".png"))
	nodes, _ := w.c.Tree()
	var b strings.Builder
	for _, n := range nodes {
		fmt.Fprintf(&b, "%s %q %v %.0f,%.0f %.0f×%.0f %q\n", n.Role, n.Label, n.States, n.Bounds.X, n.Bounds.Y, n.Bounds.Width, n.Bounds.Height, n.Value)
	}
	_ = os.WriteFile(w.in("shots", name+".txt"), []byte(b.String()), 0o600)
}

// clear leaves the window with no dialog: what a step that failed left open.
func (w *world) clear() {
	for range 6 {
		nodes, err := w.c.Tree()
		if err != nil {
			return
		}
		open := slices.ContainsFunc(nodes, func(n auto.Node) bool {
			return n.Role == "dialog" || n.Role == "alertDialog" || n.Role == "menu"
		})
		if !open {
			return
		}
		_ = os.WriteFile(w.in("t", "answer"), []byte("0"), 0o600) // a native question: its first button
		time.Sleep(100 * time.Millisecond)
		_ = w.c.Key("Escape")
		w.c.Idle(time.Second)
	}
}

// answer has the next native question answered with its button n.
func (w *world) answer(n int) error {
	at := w.in("t", "answer")
	if err := os.WriteFile(at, fmt.Append(nil, n), 0o600); err != nil {
		return err
	}
	return w.until(5*time.Second, "the answer being read", func() (bool, string) {
		_, err := os.Stat(at)
		return os.IsNotExist(err), "the app doesn't take it"
	})
}

// asked is every native question so far.
func (w *world) asked() string {
	b, _ := os.ReadFile(w.in("t", "answer.log"))
	return string(b)
}

var isWindows = runtime.GOOS == "windows"

// near is the first text that starts with start inside n or just after it.
func (w *world) near(nodes []auto.Node, n auto.Node, start string) string {
	if t := n.Description; strings.HasPrefix(t, start) {
		return t
	}
	for _, x := range nodes {
		if x.Parent == n.ID && strings.HasPrefix(x.Label, start) {
			return x.Label
		}
	}
	return ""
}
