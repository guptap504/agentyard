package editor

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"
)

// The edits make the one text the other, whatever they are, and leave alone
// the lines between them.
func TestChanges(t *testing.T) {
	apply := func(from string, es []editor.Edit) string {
		var b strings.Builder
		at := 0
		for _, e := range es {
			b.WriteString(from[at:e.Start] + e.Text)
			at = e.End
		}
		return b.String() + from[at:]
	}
	r := rand.New(rand.NewPCG(1, 2))
	some := func() string {
		out := []string{}
		for range r.IntN(8) {
			out = append(out, []string{"", "a", "b", "é", "èa", "long line", "}", "\t}"}[r.IntN(8)])
		}
		return strings.Join(out, "\n")
	}
	for range 20000 {
		from, to := some(), some()
		if got := apply(from, changes(from, to)); got != to {
			t.Fatalf("%q to %q gives %q", from, to, got)
		}
	}
	from := "1\n2\n3\n4\n5\n"
	es := changes(from, "one\n2\n3\n4\nfive\n")
	if len(es) != 2 || es[0].End > 1 || es[1].Start < 8 {
		t.Errorf("%+v", es)
	}
}

// Two long texts with nothing in common don't hold up the window.
func TestChangesOfLongTexts(t *testing.T) {
	var a, b strings.Builder
	for i := range 40000 {
		fmt.Fprintln(&a, "a", i)
		fmt.Fprintln(&b, "b", i)
	}
	began := time.Now()
	changes(a.String(), b.String())
	if d := time.Since(began); d > time.Second {
		t.Error(d)
	} else {
		t.Log(d, a.Len())
	}
}
