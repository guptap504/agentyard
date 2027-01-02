package term

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
)

// grid is a screen of text, a rune a cell; a row that ends in ↩ was wrapped by
// the terminal.
type grid struct {
	width int
	rows  []string
	wraps []bool
}

func newGrid(width int, text string) *grid {
	g := &grid{width: width}
	for row := range strings.SplitSeq(text, "\n") {
		row, wraps := strings.CutSuffix(row, "↩")
		n := len([]rune(row))
		if n > width {
			panic(fmt.Sprintf("%q is %d cells", row, n))
		}
		g.rows, g.wraps = append(g.rows, row+strings.Repeat(" ", width-n)), append(g.wraps, wraps)
	}
	return g
}

func (g *grid) Size() (int, int) { return g.width, len(g.rows) }
func (g *grid) RowText(row int) (string, []int) {
	if row < 0 || row >= len(g.rows) {
		return "", nil
	}
	cols := make([]int, g.width)
	for i := range cols {
		cols[i] = i
	}
	return g.rows[row], cols
}
func (g *grid) Wraps(row int) bool            { return row >= 0 && row < len(g.wraps) && g.wraps[row] }
func (g *grid) Hyperlink(col, row int) string { return "" }

// each calls fn with the first cell of every match of at in the screen.
func (g *grid) each(t *testing.T, at string, fn func(col, row int)) {
	t.Helper()
	n := 0
	for r, text := range g.rows {
		if before, _, ok := strings.Cut(text, at); ok {
			fn(len([]rune(before)), r)
			n++
		}
	}
	if n == 0 {
		t.Errorf("%q isn't on the screen:\n%s", at, strings.Join(g.rows, "\n"))
	}
}

// What agents printed, as they laid it out: every piece of a path is the whole
// path. The recordings are of the real programs against a model that always
// says the same (Claude Code 2.1.358, Codex 0.179.0, OpenCode), at four widths.
func TestFindInAgentsScreens(t *testing.T) {
	const site = "/private/tmp/claude-501/-Users-me-Documents-projects-web-client/3ea44b9b-4fa0-403f-85c7-3d0b22587472/scratchpad/site/"
	want := []string{
		site + "tech-1440.png",
		site + "tech-light-1440.png",
		"desktop/ui/app/term.go:231",
		"internal/cli/up.go:12:5",
		"/private/tmp/some folder/my picture.png",
		"https://example.com/a/very/long/address/that/goes/on/and/on/and/on/for/more/than/one/line/of/the/terminal?with=a&query=1#and-a-part",
		"~/notes/todo.md",
	}
	files, err := filepath.Glob("testdata/links/*.txt")
	if err != nil || len(files) < 12 {
		t.Fatalf("%d recordings: %v", len(files), err)
	}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".txt")
		t.Run(name, func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var width int
			if _, err := fmt.Sscan(name[strings.LastIndexByte(name, '-')+1:], &width); err != nil {
				t.Fatal(err)
			}
			g := newGrid(width, strings.TrimRight(string(b), "\n"))
			// Every cell of the answer, from the first path to the last, is of
			// the one it should be of or of none.
			from, to := -1, -1
			for r, row := range g.rows {
				if strings.Contains(row, "Dark, 1440") {
					from = r
				}
				if strings.Contains(row, "todo.md") {
					to = r
				}
			}
			seen := map[string]string{}
			for r := from; r <= to; r++ {
				for c := range width {
					l, _, spans := find(g, c, r)
					if l == "" || seen[l] != "" {
						continue
					}
					var shown strings.Builder
					for _, s := range spans {
						shown.WriteString(string([]rune(g.rows[s.Row])[s.Col0:s.Col1]))
					}
					seen[l] = shown.String()
				}
			}
			for _, w := range want {
				bare := strings.ReplaceAll(w, " ", "")
				if strings.ReplaceAll(seen[w], " ", "") != bare {
					t.Errorf("no %s (shown %q)", w, seen[w])
				}
				delete(seen, w)
			}
			for l, shown := range seen {
				t.Errorf("found %q in %q", l, shown)
			}
			if t.Failed() {
				t.Log("\n" + strings.Join(g.rows[from:to+1], "\n"))
			}
		})
	}
}

// What's at an @ in a screen: the link, and what else it may be.
func TestFindLink(t *testing.T) {
	wide := strings.Repeat("x", 30)
	for _, c := range []struct {
		width      int
		text, at   string
		want, more string
	}{
		// On one row, as the terminal finds them.
		{60, "Updated internal/app/embed.go:51 and more", "embed", "internal/app/embed.go:51", ""},
		{60, "  ⎿  Read /Users/me/repo/main.go (12 lines)", "repo", "/Users/me/repo/main.go", ""},
		{60, "see ./notes/todo.txt.", "todo", "./notes/todo.txt", ""},
		{60, "open ~/Downloads/clip.mp4", "clip", "~/Downloads/clip.mp4", ""},
		{60, "main.go:250:3: undefined: x", "main", "main.go:250:3", ""},
		{60, "(src/a.go)", "src", "src/a.go", ""},
		{60, "write(notes.md)", "notes", "notes.md", ""},
		{60, "just words here", "words", "", ""},
		{60, "version 1.2.3 ok", "1.2", "", ""},
		{60, "error: src/main.go:42:5: failed", "main", "src/main.go:42:5", ""},
		{60, "at (./src/main.ts(12,3))", "main", "./src/main.ts:12:3", ""},
		{60, "src/app.ts(12): error TS2304", "app", "src/app.ts:12", ""},
		{60, "see ~/work/中文.go#L8C2", "中文", "~/work/中文.go:8:2", ""},
		{60, "文件 src/日本.go:4 有错", "日本", "src/日本.go:4", ""},
		{60, "已保存新版图标 (assets/branding/terminal-icon.png)，使用新版", "terminal", "assets/branding/terminal-icon.png", ""},
		{60, "terminal-icon.prompt.txt)也已保存。", "prompt", "terminal-icon.prompt.txt", ""},
		{60, "已保存（assets/branding/中文.png），继续", "中文", "assets/branding/中文.png", ""},
		{60, "已保存 (assets/icon_(copy).png)，继续", "icon", "assets/icon_(copy).png", ""},
		{60, "(../README.md),", "README", "../README.md", ""},
		{60, "Makefile:4", "Make", "Makefile:4", ""},
		{60, "目录 /tmp/project/", "project", "/tmp/project/", ""},
		{60, "src/a.go:12:code", "a.go", "src/a.go:12", ""},
		{60, "--out=build/app.js", "app", "build/app.js", ""},
		{60, "PATH=/usr/bin:/sbin", "usr", "/usr/bin", ""},
		{60, "PATH=/usr/bin:/sbin", "sbin", "/sbin", ""},
		{60, "PATH=/usr/bin:/sbin", "PATH", "", ""},
		{60, "don't open src/a.go, it's broken", "src", "src/a.go", ""},
		{60, "don't open src/a.go, it's broken", "broken", "", ""},
		{60, "meet at 12:30 today", "12", "", ""},
		{60, `D:\dev\main.go:12:3 is it`, "dev", `D:\dev\main.go:12:3`, ""},
		{60, `hello\nworld and \d+`, "nworld", "", ""},
		{60, "https://example.com/a的说明", "exam", "https://example.com/a", ""},
		{60, "(see https://example.com/a_(b).)", "exam", "https://example.com/a_(b)", ""},

		// More than it did.
		{60, "in `/tmp/x y/a b.png`: done", "b.png", "/tmp/x y/a b.png", "b.png"},
		{60, `"C:\Program Files\x\a.pdf" it is`, "Files", `C:\Program Files\x\a.pdf`, ""},
		{60, "“/tmp/a b.pdf”", "tmp", "/tmp/a b.pdf", "/tmp/a"},
		{60, `/tmp/my\ pictures/a\(1\).png now`, "pictures", "/tmp/my pictures/a(1).png", ""},
		{60, "run `go test ./core/open.go` now", "core", "./core/open.go", ""},
		{60, "run `/bin/cat /etc/hosts` now", "hosts", "/etc/hosts", ""},
		{60, "run `git add src/a.go` now", "a.go", "src/a.go", ""},
		{60, "run `git add src/a.go` now", "add", "", ""},
		{60, `it is "my picture.png" now`, "my", "my picture.png", ""},
		{60, `File "src/main.py":12`, "main", "src/main.py:12", ""},
		{60, "**/tmp/a.png**", "tmp", "/tmp/a.png", ""},
		{60, "Local: localhost:5173/login.", "5173", "localhost:5173/login", ""},
		{60, "slack://open?team=1 and", "open", "slack://open?team=1", ""},
		{60, "file:///tmp/ü.png", "tmp", "file:///tmp/ü.png", ""},
		{60, "src/a.go#L4-L9", "a.go", "src/a.go:4", ""},

		// Wrapped by the terminal.
		{21, "see /tmp/aaaa/bbbb/cc↩\ncc/dd.png and", "dd.png", "/tmp/aaaa/bbbb/cccc/dd.png", ""},
		{21, "see /tmp/aaaa/bbbb/cc↩\ncc/dd.png and", "aaaa", "/tmp/aaaa/bbbb/cccc/dd.png", ""},

		// Cut at the width by the program.
		{50, "  - Here: /tmp/" + wide + "/aaa\n    bbb/c.png and more", "c.png", "/tmp/" + wide + "/aaabbb/c.png", "bbb/c.png"},
		// A sentence that goes on below a whole path isn't part of it...
		{49, "  It is /tmp/" + wide + "/a.png\n  which is new", "tmp", "/tmp/" + wide + "/a.png", "/tmp/" + wide + "/a.pngwhich"},
		{49, "  It is /tmp/" + wide + "/a.png\n  which is new", "which", "", ""},
		// ...nor is the next one of a list.
		{46, "/tmp/" + wide + "/aaa.png\n/tmp/" + wide + "/aaa.txt", "aaa.png", "/tmp/" + wide + "/aaa.png", ""},
		{46, "/tmp/" + wide + "/aaaaaaa\n/tmp/" + wide + "/bbbbbbb", "aaaaaaa", "/tmp/" + wide + "/aaaaaaa", ""},
		{80, "src/\ndocs/readme.md", "src", "src/", ""},
		{80, "src/\ndocs/readme.md", "docs", "docs/readme.md", ""},
		{80, "a-b-\nc/d.md", "c/d", "c/d.md", ""},
		// Between borders.
		{60, "│ File                    │ What                           │\n│ /tmp/aaaa/bbbbbbbbbbbbb │ A picture of it, in the folder │\n│ ccc/d.png               │ tmp                            │", "d.png", "/tmp/aaaa/bbbbbbbbbbbbbccc/d.png", "ccc/d.png"},
		// A name in quotes that goes on after a space.
		{50, "  It is \"/tmp/" + wide + "/my\n  picture.png\" now", "picture", "/tmp/" + wide + "/my picture.png", "picture.png"},
	} {
		g := newGrid(c.width, c.text)
		g.each(t, c.at, func(col, row int) {
			got, or, spans := find(g, col, row)
			if got != c.want {
				t.Errorf("%q in\n%s\nis %q, want %q", c.at, c.text, got, c.want)
			}
			if (c.more == "") != (len(or) == 0) && c.more != "" || c.more != "" && !slices.Contains(or, c.more) {
				t.Errorf("%q in\n%s\nmay be %q, want %q", c.at, c.text, or, c.more)
			}
			if got != "" && !slices.ContainsFunc(spans, func(s terminal.LinkSpan) bool { return s.Row == row && s.Col0 <= col && col < s.Col1 }) {
				t.Errorf("%q in\n%s\nisn't of its own cells: %v", c.at, c.text, spans)
			}
		})
	}
}

// A screen of anything never breaks it, and a link is of the cell clicked.
func FuzzFindLink(f *testing.F) {
	f.Add("see /tmp/a-\n  b/c.png │ `x y/z.md`", 24, 5, 0)
	f.Add("https://a.b/c?d=\n  e&f \"/a b/c\":12", 20, 3, 1)
	f.Add("“‘«`'\"/\\ /a\\ b:1:2:#L3", 30, 12, 0)
	f.Fuzz(func(t *testing.T, text string, width, col, row int) {
		if width < 1 || width > 300 || len(text) > 4000 {
			return
		}
		g := &grid{width: width}
		for line := range strings.SplitSeq(strings.ToValidUTF8(text, "?"), "\n") {
			for rs := []rune(line); ; rs = rs[width:] {
				if len(rs) <= width {
					g.rows, g.wraps = append(g.rows, string(rs)+strings.Repeat(" ", width-len(rs))), append(g.wraps, false)
					break
				}
				g.rows, g.wraps = append(g.rows, string(rs[:width])), append(g.wraps, true)
			}
		}
		l, or, spans := find(g, col, row)
		if l == "" {
			return
		}
		if strings.ContainsAny(l, "\n\x00") || len(or) > 8 {
			t.Errorf("found %q, or %q", l, or)
		}
		if !slices.ContainsFunc(spans, func(s terminal.LinkSpan) bool { return s.Row == row && s.Col0 <= col && col < s.Col1 }) {
			t.Errorf("%q isn't where the click was: %v", l, spans)
		}
	})
}

// TestRecordLinks writes what a recorded program left on the screen
// (LINKS_REC=file.ansi, LINKS_WIDTH) as testdata: run it by hand.
func TestRecordLinks(t *testing.T) {
	from, to := os.Getenv("LINKS_REC"), os.Getenv("LINKS_TO")
	if from == "" {
		t.Skip("LINKS_REC=<what a program wrote> LINKS_TO=<testdata/links/name-width.txt>")
	}
	b, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	var width int
	if _, err := fmt.Sscan(regexp.MustCompile(`-(\d+)\.txt$`).FindStringSubmatch(to)[1], &width); err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	defer w.Close()
	term, err := terminal.New(terminal.Options{Conn: struct {
		io.Reader
		io.Writer
		io.Closer
	}{r, io.Discard, r}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	term.Resize(width, 50)
	term.Feed(b)
	var out []string
	for y := range term.Viewport().Rows {
		out = append(out, strings.TrimRight(term.RowText(y), " "))
	}
	if err := os.WriteFile(to, []byte(strings.Join(out, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}
