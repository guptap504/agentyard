package app

import "testing"

func TestProjectFile(t *testing.T) {
	const home = "/Users/me"
	for _, c := range []struct {
		path, dir, project, home string
		want                     string
		line                     int
	}{
		{"src/App.tsx:12:3", "", "~/code/web", home, "src/App.tsx", 12},
		{"./App.tsx:7:", "/Users/me/code/web/src", "~/code/web", home, "src/App.tsx", 7},
		{"../README.md", "/workspace/src", "~/code/web", home, "README.md", 0},
		{"/workspace/go.mod", "", "~/code/web", home, "go.mod", 0},
		{"/Users/me/code/web/a b.txt", "", "~/code/web", home, "a b.txt", 0},
		{"~/code/web/x", "/tmp", "~/code/web", home, "x", 0},
		{"/home/ann/code/web/x.go:3", "", "~/code/web", "", "x.go", 3},
		{`src\main.go:9`, `C:\Users\me\code\web`, `~\code\web`, `C:\Users\me`, "src/main.go", 9},
		{`C:\Users\me\code\web\src\main.go`, "", "~/code/web", `C:\Users\me`, "src/main.go", 0},
		{"../other/x", "/workspace", "~/code/web", home, "", 0},
		{"/etc/passwd", "", "~/code/web", home, "", 0},
		{"/home/x/y/code/web/x.go", "", "~/code/web", "", "", 0},
		{"/Users/me/code/website/x", "", "~/code/web", home, "", 0},
		{"/workspace", "", "~/code/web", home, "", 0},
	} {
		got, line := projectFile(c.path, c.dir, c.project, c.home)
		if got != c.want || line != c.line {
			t.Errorf("%q in %q of %q: %q line %d, want %q line %d", c.path, c.dir, c.project, got, line, c.want, c.line)
		}
	}
}
