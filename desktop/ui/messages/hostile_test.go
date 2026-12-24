package messages_test

import (
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/desktop/core/coretest"
)

// An agent's message or reply, however made, doesn't hold the window up. (Each
// of these took from ten seconds to forever.)
func TestTextsMadeToHang(t *testing.T) {
	n := strings.Repeat
	nested := ""
	for i := range 2000 {
		nested += n(" ", 2*i) + "- a\n"
	}
	for name, text := range map[string]string{
		"marks on a letter": "a" + n("\u0301", 300_000),
		"one long line":     n("lorem ipsum ", 90_000),
		"a wide table":      "|" + n("a|", 2000) + "\n|" + n("-|", 2000) + "\n" + n("|b|\n", 2000),
		"nested lists":      nested,
		"lists in a line":   n("- ", 100_000) + "a",
	} {
		for _, held := range []bool{true, false} {
			m := coretest.Sample()
			id := ""
			for i := range m.Snap.Tasks {
				if x := &m.Snap.Tasks[i]; held && x.Held != "" {
					x.Message = text
				} else if !held && id == "" {
					id, x.Status, x.Held, x.Summary, x.Error = x.TaskID, "completed", "", text, text
				}
			}
			began := time.Now()
			r := open(t, tall(m))
			if !held {
				r.Click("Details of " + id)
			}
			r.Settle()
			if d := time.Since(began); d > 8*time.Second {
				t.Errorf("%s (held: %v) took %v", name, held, d)
			}
		}
	}
}

// Text that was pushed out of sight is said to be there, next to Approve.
func TestApprovalHidesNothing(t *testing.T) {
	m := coretest.Sample()
	for i := range m.Snap.Tasks {
		if x := &m.Snap.Tasks[i]; x.Held == "approval" {
			x.Message = "Delete the backups" + strings.Repeat("\n", 10_000) + "Fix the typo\U000e0101 in README."
		}
	}
	r := open(t, tall(m))
	r.Has("Delete the backups\n‹9999 empty lines›\nFix the typo‹U+E0101› in README.")
}
