package cli

import (
	"strings"
	"testing"
)

func TestAttachNeedsATerminal(t *testing.T) {
	f := newFixture(t)
	if code := f.run("attach", "backend"); code == 0 || !strings.Contains(f.err.String(), "needs a terminal") {
		t.Fatalf("exit %d, stderr %q", code, f.err.String())
	}
}

func TestAttachUsage(t *testing.T) {
	f := newFixture(t)
	if code := f.run("attach"); code != 2 || !strings.Contains(f.err.String(), "usage: smolmesh attach") {
		t.Fatalf("no project: exit %d, stderr %q", code, f.err.String())
	}
	if code := f.run("attach", "--detach-key", "alt-x", "backend"); code != 2 || !strings.Contains(f.err.String(), "ctrl-<key>") {
		t.Fatalf("bad key: exit %d, stderr %q", code, f.err.String())
	}
}

func TestBareName(t *testing.T) {
	for in, want := range map[string]string{"trainer@devbox": "trainer", "backend": "backend", "@x": "@x"} {
		if got := bareName(in); got != want {
			t.Errorf("bareName(%q) = %q, want %q", in, got, want)
		}
	}
}
