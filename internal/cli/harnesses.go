package cli

import (
	"cmp"
	"strings"

	"github.com/guptap504/agentyard/internal/harness"
)

// The CLI's words for the harnesses agentyard has adapters for.

// harnessList is them, the default first and with def after its name:
// "one (default), two or three".
func harnessList(def string) string {
	names := harness.Names()
	if len(names) == 0 {
		return ""
	}
	names[0] += " " + def
	return orList(names)
}

// orList is names as a choice: "a, b or c".
func orList(names []string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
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

// withHarnesses fills a usage text's {harnesses}, {other} and {skills}. It asks every
// harness, so it's for when the text is shown, not for a variable: each hook
// starts this program, and only needs its own.
func withHarnesses(s string) string {
	return strings.NewReplacer("{harnesses}", harnessList("(default)"), "{other}", otherHarness(), "{skills}", skillReaders()).Replace(s)
}

func guestUsage() string { return withHarnesses(guestUsageText) }

// keyHint is an example of a reference to an API key of the harness of.
func keyHint(of string) string {
	a, ok := harness.Get(of)
	if !ok {
		a = loginHarness()
	}
	return cmp.Or(a.Auth().KeyHint, "keychain:my-key")
}
