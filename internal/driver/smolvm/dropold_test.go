package smolvm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/spec"
)

// After a rebuild, the seed smolvm made from the pack before goes; no other
// one does.
func TestDropOldSeed(t *testing.T) {
	cache := t.TempDir()
	pack := filepath.Join(t.TempDir(), "abc.smolmachine")
	plan := spec.TemplatePlan{Hash: "abc", Path: pack}
	old, new, other := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	seed := func(artifact string) string { return filepath.Join(SeedsDir(cache), "v1-"+artifact+"-20") }
	for _, a := range []string{old, new, other} {
		if err := os.MkdirAll(seed(a), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	imported := func(content, digest string) { // smolvm makes a machine from it
		t.Helper()
		if err := os.WriteFile(pack+".tmp", []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(pack+".tmp", pack); err != nil {
			t.Fatal(err)
		}
		if digest == "" {
			return
		}
		key, err := DigestKey(pack)
		if err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Join(SeedsDir(cache), ".digests"), 0o755)
		os.WriteFile(filepath.Join(SeedsDir(cache), ".digests", key), []byte(digest), 0o644)
	}
	c := New(t.TempDir())
	drop := func(want ...string) {
		t.Helper()
		if err := c.dropOld(t.Context(), cache, plan); err != nil {
			t.Fatal(err)
		}
		seeds, err := Seeds(cache)
		if err != nil || len(seeds) != len(want) {
			t.Fatalf("%v %v, not %v", seeds, err, want)
		}
		for i, s := range seeds {
			if s.Artifact != want[i] {
				t.Fatalf("%v, not %v", seeds, want)
			}
		}
	}
	imported("1", old)
	drop(old, new, other)
	drop(old, new, other)
	imported("22", "") // rebuilt; no machine made from it yet
	drop(new, other)
	drop(new, other)
	imported("333", new)
	drop(new, other)
	drop(new, other)
}
