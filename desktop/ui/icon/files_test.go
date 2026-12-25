package icon_test

import (
	"strings"
	"testing"

	"github.com/guptap504/agentyard/desktop/ui/icon"
)

func TestFileKindOf(t *testing.T) {
	for name, want := range map[string]icon.FileKind{
		"main.go": icon.FileGo, "go.mod": icon.FileGo, "go.sum": icon.FileLock, "a/b/c/weather.py": icon.FilePython,
		"app.js": icon.FileJavaScript, "App.tsx": icon.FileTypeScript, "x.d.ts": icon.FileTypeScript, "package.json": icon.FileJSON,
		"package-lock.json": icon.FileLock, "ci.yml": icon.FileConfig, "Cargo.toml": icon.FileConfig, "Cargo.lock": icon.FileLock,
		"README.md": icon.FileMarkdown, "README.MD": icon.FileMarkdown, "index.html": icon.FileHTML, "site.css": icon.FileCSS,
		"run.sh": icon.FileShell, "lib.rs": icon.FileRust, "Dockerfile": icon.FileDocker, "api.dockerfile": icon.FileDocker,
		".gitignore": icon.FileGit, "src/.gitkeep": icon.FileGit, "logo.PNG": icon.FileImage, "logo.svg": icon.FileImage, "yarn.lock": icon.FileLock,
		// What isn't plainly one of them is none.
		"": icon.FileOther, "go": icon.FileOther, ".go": icon.FileOther, "main.go ": icon.FileOther, "main.go\u202e": icon.FileOther,
		"main.go\x00": icon.FileOther, "main.g\u043e": icon.FileOther, "dockerfile": icon.FileOther, "DOCKERFILE": icon.FileOther,
		"Dockerfile.dev": icon.FileOther, "main.go/": icon.FileOther, "x.go/notes": icon.FileOther, "a.tar.gz": icon.FileOther,
		"photo.png.exe": icon.FileOther, "evil\u202egnp.exe": icon.FileOther, "LICENSE": icon.FileOther, "notes.txt": icon.FileOther,
		"x." + strings.Repeat("G", 1<<20): icon.FileOther, strings.Repeat("a/", 1<<16) + "b.py": icon.FilePython, "x.\xff\xfe": icon.FileOther,
		"x.İ": icon.FileOther, "x.GO": icon.FileGo, "..": icon.FileOther, "a..go": icon.FileGo, "a.": icon.FileOther,
	} {
		if got := icon.FileKindOf(name); got != want {
			t.Errorf("%.40q is kind %d, want %d", name, got, want)
		}
	}
}

func BenchmarkFileKindOf(b *testing.B) {
	names := []string{"src/components/App.tsx", "README.md", "Dockerfile", "x/y/z/data.bin", "go.sum", "noext"}
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		icon.FileKindOf(names[i%len(names)])
	}
}
