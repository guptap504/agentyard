package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Turning the forward off recalls nothing: it says that the token the
// machine has goes on until it expires.
func TestForwardOffSaysWhatStays(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.env.dir(), "mesh.yaml"), []byte("version: 1\nself: here\nhosts:\n  devbox: { url: ssh://devbox, forward_login: true }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := f.run("host", "forward", "devbox", "off"); code != 0 || !strings.Contains(f.out.String(), "devbox gets no new tokens") || !strings.Contains(f.out.String(), "until it expires") {
		t.Errorf("%d %q %q", code, f.out, f.err)
	}
}
