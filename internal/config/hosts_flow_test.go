package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Whatever a host's address and ssh arguments hold, the file has just that
// after it, and the comment beside the entry stays.
func TestSetHostAnything(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mesh.yaml")
	os.WriteFile(path, []byte("version: 1\nhosts:\n  dev: { url: ssh://me@old } # {mine}, don't touch\n"), 0o600)
	odd := []string{"-i", "~/a, b/{key}", `say "x" 'y'`, "two  spaces", "-o", "ProxyCommand=nc %h #1", "yes", "22", "", "a: b", "日本", strings.Repeat("long word ", 60) + "end"}
	for range 2 {
		h := Host{Name: "dev", URL: "ssh://me@dev", Agentyard: "~/{x}, y", Home: "C:\\Users\\Ada #1", SSHArgs: odd}
		if err := SetHost(path, "/home/u", h); err != nil {
			t.Fatal(err)
		}
		m, err := LoadMesh(path, "/home/u")
		if err != nil {
			t.Fatal(err)
		}
		if g := m.Host("dev"); g.URL != h.URL || g.Agentyard != h.Agentyard || g.Home != h.Home || !slices.Equal(g.SSHArgs, odd) {
			t.Errorf("got %+v", g)
		}
	}
	if b, _ := os.ReadFile(path); !strings.HasSuffix(string(b), "} # {mine}, don't touch\n") {
		t.Errorf("%s", b)
	}
}
