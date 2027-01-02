package matrix

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/uitest/auto"
)

// TestControlsKey is the keyboard's way out of a terminal, on the real app
// and by keys alone: from an agent's terminal the key puts it on the
// sidebar's button, Tab goes on through the sidebar and the header, and the
// key again gives it back to the terminal.
func TestControlsKey(t *testing.T) {
	w := newWorld(t, []string{mate})
	w.open()
	c := cell{Name: mate, Harness: usual, Isolation: "none", Login: "api_key"}
	if err := w.start(c); err != nil {
		w.picture(c.Name)
		t.Fatal(err)
	}
	const key, terminal = "CmdOrCtrl+Shift+S", "Terminal"
	press := func(k string) {
		t.Helper()
		if err := w.c.Key(k); err != nil {
			t.Fatal(err)
		}
		w.c.Idle(2 * time.Second)
	}
	at := func(want string) {
		t.Helper()
		got := ""
		if err := w.until(10*time.Second, "the keyboard at "+want, func() (bool, string) {
			got = w.keyboard()
			return got == want, "it's at " + got
		}); err != nil {
			w.picture("controls key")
			t.Fatal(err)
		}
	}
	if err := w.types(c.Name, ""); err != nil { // a click on its terminal
		t.Fatal(err)
	}
	at(terminal)
	press(key)
	at("Hide the sidebar")
	var stops []string
	for range 80 {
		press("Tab")
		stops = append(stops, w.keyboard())
		if stops[len(stops)-1] == terminal {
			break
		}
	}
	t.Logf("Tab from the sidebar's button stops at: %q", stops)
	for _, want := range []string{"Agents", "This computer: actions", mate, "Agent actions", "Menu", terminal} {
		if !slices.Contains(stops, want) {
			t.Errorf("Tab from there doesn't stop at %q", want)
		}
	}
	// There, one further, and back.
	press(key)
	at("Hide the sidebar")
	press("Tab")
	if got := w.keyboard(); got == terminal || got == "" || got == "Hide the sidebar" {
		t.Errorf("after the key and Tab the keyboard is at %q", got)
	}
	press(key)
	at(terminal)
}

// view shows an app-wide page, unless it's shown.
func (w *world) view(title string) error {
	head := want{Role: "heading", Label: title}
	if nodes, err := w.c.Tree(); err != nil {
		return err
	} else if _, ok := see(nodes, head); ok {
		return nil
	}
	pick := title
	if title == "Peers" { // one of the settings' pages
		pick = "Settings: " + title
	}
	if err := w.palettePick(pick); err != nil {
		return err
	}
	_, err := w.find(head, 10*time.Second)
	return err
}

// keyboard is the label of what has the keyboard: of a terminal for any
// part of one, "" for nothing.
func (w *world) keyboard() string {
	var t struct {
		Focus string
		Nodes []auto.Node
	}
	if err := w.c.Call("tree", map[string]any{"window": 0}, &t); err != nil {
		return fmt.Sprint("? ", err)
	}
	by := map[string]auto.Node{}
	for _, n := range t.Nodes {
		by[n.ID] = n
	}
	n, ok := by[t.Focus]
	if !ok {
		return ""
	}
	for p := n; ok; p, ok = by[p.Parent] {
		if p.Label == "Terminal" {
			return p.Label
		}
	}
	return strings.TrimSpace(n.Label)
}
