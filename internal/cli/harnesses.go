package cli

import (
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The CLI's words for the harnesses agentyard has adapters for.

// harnessList is them, the default first: "claude (default) or agy",
// with def after the default's name.
func harnessList(def string) string {
	names := harness.Names()
	if len(names) == 0 {
		return ""
	}
	names[0] += " " + def
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " or " + names[len(names)-1]
}

// otherHarness is a harness other than the default, for examples (the
// default's name if there's no other).
func otherHarness() string {
	if all := harness.All(); len(all) > 1 {
		return all[1].Info().Name
	}
	return harness.DefaultName()
}

// modelHints are the harnesses' example model ids: "sonnet or …".
func modelHints() string {
	var hints []string
	for _, a := range harness.All() {
		if h := a.Info().ModelHint; h != "" {
			hints = append(hints, h)
		}
	}
	return strings.Join(hints, " or ")
}

// withHarnesses fills a usage text's {harnesses} and {other}. It asks every
// harness, so it's for when the text is shown, not for a variable: each hook
// starts this program, and only needs its own.
func withHarnesses(s string) string {
	return strings.NewReplacer("{harnesses}", harnessList("(default)"), "{other}", otherHarness()).Replace(s)
}

func guestUsage() string { return withHarnesses(guestUsageText) }
