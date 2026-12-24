package signin

import (
	"slices"
	"testing"

	"github.com/guptap504/agentyard/internal/harness"
)

// Variables are named as their machine's user knows them.
func TestGroupVariables(t *testing.T) {
	ps := append([]harness.Place{harness.FilePlace("/home/ann/.tool/login.json")}, harness.EnvPlaces("A_KEY", "B_KEY", "C_KEY", "D_KEY", "E_KEY")...)
	for goos, want := range map[string]string{
		"darwin":  "$A_KEY, $B_KEY, $C_KEY and 2 more in your login shell",
		"windows": "A_KEY, B_KEY, C_KEY and 2 more in the environment agentyard was started with",
	} {
		if got := Group(ps, "/home/ann", goos); !slices.Equal(got, []string{"~/.tool/login.json", want}) {
			t.Errorf("%s: %q", goos, got)
		}
	}
}
