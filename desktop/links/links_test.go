package links

import "testing"

// Code that surely is a link or a path shows as one; what may be anything else
// with a dot or a slash doesn't.
func TestCode(t *testing.T) {
	for code, want := range map[string]string{
		"src/app.go:12":               "src/app.go:12",
		"src/app.ts(12,3)":            "src/app.ts:12:3",
		"app.go":                      "app.go",
		"/private/tmp/a/b-1440.png":   "/private/tmp/a/b-1440.png",
		"/tmp/some folder/a b.png":    "/tmp/some folder/a b.png",
		`/tmp/some\ folder/a.png`:     "/tmp/some folder/a.png",
		`C:\Users\me\a b.pdf`:         `C:\Users\me\a b.pdf`,
		"~/notes/today":               "~/notes/today",
		"./build/out/":                "./build/out/",
		"/workspace/dist/":            "/workspace/dist/",
		"https://example.com/a?b=c#d": "https://example.com/a?b=c#d",
		"localhost:5173":              "localhost:5173",
		"file:///tmp/a.png":           "file:///tmp/a.png",
		// Not surely.
		"":                     "",
		" ":                    "",
		"`":                    "",
		"/help":                "",
		"~/":                   "",
		"and/or":               "",
		"application/json":     "",
		"owner/repo":           "",
		"ctx.Done":             "",
		"os.Open()":            "",
		"v1.2.3":               "",
		"web:80":               "",
		"12:30":                "",
		"a := b/c":             "",
		"go test ./core/a.go":  "",
		"cat /etc/hosts":       "",
		"git add src/a.go":     "",
		"go run main.go":       "",
		"docs/my notes.md":     "docs/my notes.md",
		"see https://a.b/c":    "",
		"x = \"/tmp/a.png\"":   "",
		"<div/>":               "",
		"s/a/b/":               "",
		"/tmp/a.png and b.png": "/tmp/a.png and b.png", // it can't be told from a name
	} {
		got, ok := Code(code)
		if ok && got != want || ok != (want != "") {
			t.Errorf("%q is %q, %v; want %q", code, got, ok, want)
		}
	}
}

func FuzzCode(f *testing.F) {
	f.Add("/tmp/a b.png:12")
	f.Add("“x/y.go”#L3")
	f.Fuzz(func(t *testing.T, code string) {
		if got, ok := Code(code); ok && got == "" {
			t.Errorf("%q is a link to nothing", code)
		}
	})
}
