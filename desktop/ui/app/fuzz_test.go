package app

import (
	pathpkg "path"
	"strings"
	"testing"
)

// A path that a program printed opens a file of the project or nothing.
func FuzzProjectFile(f *testing.F) {
	f.Add("src/a.go:12:3", "", "~/code/web", "/Users/me")
	f.Add(`..\..\x:1`, `C:\Users\me\code\web`, `~\code\web`, `C:\Users\me`)
	f.Add("/home/ann/code/web/../../x", "", "~/code/web", "")
	f.Add("0", "", "~/\xc4", "")
	f.Add("/workspace/../etc/passwd", "~/x", "/", "")
	f.Fuzz(func(t *testing.T, p, dir, project, home string) {
		rel, line := projectFile(p, dir, project, home)
		if line < 0 {
			t.Errorf("line %d", line)
		}
		if rel == "" {
			return
		}
		if strings.HasPrefix(rel, "/") || rel == ".." || strings.HasPrefix(rel, "../") || pathpkg.Clean(rel) != rel {
			t.Errorf("%q in %q opens %q", p, dir, rel)
		}
	})
}
