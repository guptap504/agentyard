package versions

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/detect"
)

func TestLookToolchains(t *testing.T) {
	const gh = "https://api.github.com/repos/"
	good := map[string]string{
		"https://go.dev/dl/?mode=json": `[
			{"version":"go1.99rc1","stable":false,"files":[]},
			{"version":"go1.98.0","stable":true,"files":[{"filename":"go1.98.0.linux-amd64.tar.gz"}]},
			{"version":"go1.97.2","stable":true,"files":[{"filename":"go1.97.2.linux-amd64.tar.gz"},{"filename":"go1.97.2.linux-arm64.tar.gz"}]}]`,
		"https://nodejs.org/dist/index.json": `[
			{"version":"v99.0.0","lts":false,"files":["linux-x64","linux-arm64"]},
			{"version":"v98.2.0","lts":"New","files":["linux-x64"]},
			{"version":"v98.1.0","lts":"New","files":["linux-x64","linux-arm64"]},
			{"version":"v98.0.0","lts":"New","files":["linux-x64","linux-arm64"]}]`,
		gh + "rust-lang/rust/releases/latest":        `{"tag_name":"1.999.0"}`,
		gh + "astral-sh/uv/releases/latest":          `{"tag_name":"0.999.0","assets":[{"name":"uv-x86_64-unknown-linux-gnu.tar.gz"},{"name":"uv-aarch64-unknown-linux-gnu.tar.gz"}]}`,
		gh + "conda-forge/miniforge/releases/latest": `{"tag_name":"99.1.1-0","assets":[{"name":"Miniforge3-99.1.1-0-Linux-x86_64.sh"},{"name":"Miniforge3-99.1.1-0-Linux-aarch64.sh"}]}`,
	}
	home, asked := t.TempDir(), 0
	pages := map[string]string{}
	get := func(_ context.Context, url string) ([]byte, error) {
		asked++
		if s, ok := pages[url]; ok {
			return []byte(s), nil
		}
		return nil, errors.New("offline")
	}
	now := time.Now()
	look := func() (*detect.Releases, error) {
		err := LookToolchains(t.Context(), home, get, now)
		return detect.LoadReleases(home), err
	}

	r, err := look()
	if err == nil || r.Rust != detect.RustDefault || r.UV != detect.UVVersion || !r.Looked.IsZero() {
		t.Fatalf("offline: %+v %v", r, err)
	}
	for url, s := range good {
		pages[url] = s
	}
	pages[gh+"astral-sh/uv/releases/latest"] = `{"tag_name":"0.999.0","assets":[]}` // its files aren't up yet
	if r, err = look(); err == nil || r.UV != detect.UVVersion || r.Rust != "1.999.0" || !r.Looked.IsZero() {
		t.Fatalf("one without files: %+v %v", r, err)
	}
	pages[gh+"astral-sh/uv/releases/latest"] = good[gh+"astral-sh/uv/releases/latest"]
	r, err = look()
	if err != nil || r.UV != "0.999.0" || r.Miniforge != "99.1.1-0" || r.Go["1.97"] != "1.97.2" || r.Go["1.98"] != "" ||
		r.NodeDefault != 98 || r.Node[98] != "98.1.0" || r.Node[99] != "" {
		t.Fatalf("%+v %v", r, err)
	}

	n := asked
	now = now.Add(23 * time.Hour)
	if _, err := look(); err != nil || asked != n {
		t.Fatalf("looked twice in a day: %v", err)
	}
	now = now.Add(2 * time.Hour)
	for url := range pages {
		pages[url] = strings.Repeat("<html>", 3)
	}
	if again, err := look(); err == nil || asked == n || again.UV != r.UV || again.Node[98] != r.Node[98] || again.Go["1.97"] != "1.97.2" {
		t.Fatalf("garbled pages: %+v %v", again, err)
	}
	if b, _ := os.ReadFile(filepath.Join(home, detect.ReleasesFile)); strings.Contains(string(b), "html") {
		t.Fatal("wrote what a publisher answered")
	}
}
