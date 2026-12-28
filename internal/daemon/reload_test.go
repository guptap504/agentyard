package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// A write that lands while mesh.yaml is being read is seen at the next look.
func TestStampOfAFileWrittenMeanwhile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "mesh.yaml")
	write := func(s string) {
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("self: a\n")
	stamp, data, err := stampWith(p, func(p string) ([]byte, error) {
		b, err := os.ReadFile(p)
		write("self: another\n")
		return b, err
	})
	if err != nil || string(data) != "self: a\n" {
		t.Fatalf("read %q: %v", data, err)
	}
	if stamp.unchanged(p) {
		t.Error("what was written meanwhile passes for what was read")
	}
	stamp, data, err = stampOf(p)
	if err != nil || string(data) != "self: another\n" || !stamp.unchanged(p) {
		t.Errorf("the next look: %q, unchanged %v, %v", data, stamp.unchanged(p), err)
	}
}
