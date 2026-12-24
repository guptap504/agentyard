package term

import (
	"net/url"
	"strings"
	"testing"
)

// Only the web and mail open from a link a program printed.
func FuzzOpenable(f *testing.F) {
	for _, s := range []string{"https://a.b/c", "HTTP://x", "file:///etc/passwd", "mailto:a@b", "javascript:1", "https:/x", "C:\\x", "a.go:12", " https://x", "x-apple:y"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		hasScheme(s)
		out := openable(s)
		if out == "" {
			return
		}
		u, err := url.Parse(out)
		if l := strings.ToLower(out); err != nil || !strings.HasPrefix(l, "http://") && !strings.HasPrefix(l, "https://") && !strings.HasPrefix(l, "mailto:") {
			t.Errorf("%q opens as %v", s, u)
		}
	})
}
