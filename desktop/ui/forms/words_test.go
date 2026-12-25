package forms_test

import (
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/forms"
)

func TestUpper(t *testing.T) {
	for in, want := range map[string]string{"": "", "downloading it": "Downloading it", "macOS on Apple silicon": "macOS on Apple silicon", "smolvm 1.45.1": "smolvm 1.45.1", "élan": "Élan"} {
		if got := forms.Upper(in); got != want {
			t.Errorf("Upper(%q) = %q, want %q", in, got, want)
		}
	}
}
