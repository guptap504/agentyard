package update

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

// agentyard's repository holds other releases than the app's: the terminal's
// libraries are a pre-release of their own tag, which may be the newest. No
// check may take it for the app, with prereleases on or off.
func TestLibraryReleaseIsNoUpdate(t *testing.T) {
	const (
		latest = "https://github.com/guptap504/agentyard/releases/latest/download/update-linux-amd64.json"
		lib    = `{"tag_name":"libghostty-vt-22f100c63670","prerelease":true}`
	)
	for _, tt := range []struct{ name, releases, pre string }{
		{"the library alone", lib, ""},
		{"the library newest", lib + `,{"tag_name":"v0.9.0"}`, "v0.9.0"},
		{"a beta of the app too", lib + `,{"tag_name":"v0.10.0-rc.1","prerelease":true},{"tag_name":"v0.9.0"}`, "v0.10.0-rc.1"},
		{"another library, by mistake a full release", `{"tag_name":"libghostty-vt-ffffffffffff"},` + lib + `,{"tag_name":"v0.9.0"}`, "v0.9.0"},
	} {
		get := func(context.Context, string) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("[" + tt.releases + "]")), nil
		}
		// Off: GitHub's "latest", which is never a pre-release or a draft.
		if feed, err := ResolveFeed(context.Background(), latest, get); err != nil || feed != latest {
			t.Errorf("%s: the feed is %q, %v", tt.name, feed, err)
		}
		feed, err := ResolvePrereleaseFeed(context.Background(), latest, get)
		if tt.pre == "" {
			if !errors.Is(err, ErrNotPublished) {
				t.Errorf("%s: with prereleases: %q, %v", tt.name, feed, err)
			}
		} else if want := "https://github.com/guptap504/agentyard/releases/download/" + tt.pre + "/update-linux-amd64.json"; err != nil || feed != want {
			t.Errorf("%s: with prereleases: %q, %v; want %q", tt.name, feed, err, want)
		}
	}
}
