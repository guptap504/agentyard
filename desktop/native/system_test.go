package native

import "testing"

func TestStartFolder(t *testing.T) {
	for _, x := range [][4]string{
		{"linux", "", "/home/you", "/home/you"}, {"linux", "/src", "/home/you", "/src"}, {"darwin", "", "/Users/you", ""},
	} {
		if got := startFolder(x[0], x[1], x[2]); got != x[3] {
			t.Errorf("startFolder(%q, %q) = %q", x[0], x[1], got)
		}
	}
}
