package projectfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

// tree makes a folder of files (path with forward slashes → content) and
// gives it with its names, sorted.
func tree(t testing.TB, files map[string]string) (*FS, []string) {
	t.Helper()
	dir := t.TempDir()
	var names []string
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	f, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return f, names
}

func find(t testing.TB, f *FS, names []string, q Query) Found {
	t.Helper()
	got, err := f.Search(t.Context(), names, q)
	if err != nil {
		t.Fatalf("%+v: %v", q, err)
	}
	sound(t, got)
	return got
}

// sound checks what every answer must hold to.
func sound(t testing.TB, got Found) {
	t.Helper()
	if got.Matches == nil {
		t.Error("no list of matches: the app's JSON would be null")
	}
	if len(got.Matches) > MaxMatches {
		t.Errorf("%d matches", len(got.Matches))
	}
	for _, m := range got.Matches {
		switch {
		case !utf8.ValidString(m.Text):
			t.Errorf("%s:%d: text that isn't UTF-8: %q", m.Path, m.Line, m.Text)
		case m.Start < 0 || m.End < m.Start || m.End > len(m.Text) || !utf8.ValidString(m.Text[m.Start:m.End]):
			t.Errorf("%s:%d: match %d to %d of %q", m.Path, m.Line, m.Start, m.End, m.Text)
		case len(m.Text) > 3*MaxLineText+8:
			t.Errorf("%s:%d: a text of %d bytes", m.Path, m.Line, len(m.Text))
		case m.Line < 1 || m.Col < 0 || m.Len < 0:
			t.Errorf("%s: line %d, column %d, length %d", m.Path, m.Line, m.Col, m.Len)
		case strings.ContainsFunc(m.Text, func(r rune) bool { return r < 0x20 || r == 0x7f }):
			t.Errorf("%s:%d: control characters in %q", m.Path, m.Line, m.Text)
		}
	}
}

// at writes matches as "path:line:col text", the match in brackets.
func at(got Found) string {
	var out []string
	for _, m := range got.Matches {
		out = append(out, fmt.Sprintf("%s:%d:%d %s[%s]%s", m.Path, m.Line, m.Col, m.Text[:m.Start], m.Text[m.Start:m.End], m.Text[m.End:]))
	}
	return strings.Join(out, "\n")
}

func TestSearch(t *testing.T) {
	f, names := tree(t, map[string]string{
		"main.go":            "package main\n\nfunc Main() {\n\tprintln(\"main\")\n}\n",
		"docs/read me.md":    "# Agentyard\r\nThe MAIN thing\r\nlast line, no end: main",
		"src/naïve café.txt": "a naïve café\nNAÏVE\nna\n",
		"with bom.txt":       "\xef\xbb\xbfmain first\nsecond main\n",
		"empty.txt":          "",
	})
	for _, c := range []struct {
		name string
		q    Query
		want string
	}{
		{"small letters find any case", Query{Text: "main"}, `docs/read me.md:2:4 The [MAIN] thing
docs/read me.md:3:19 last line, no end: [main]
main.go:1:8 package [main]
main.go:3:5 func [Main]() {
main.go:4:10  println("[main]")
with bom.txt:1:0 [main] first
with bom.txt:2:7 second [main]`},
		{"a capital asks for its case", Query{Text: "Main"}, `main.go:3:5 func [Main]() {`},
		{"the case, asked for", Query{Text: "main", Case: true}, `docs/read me.md:3:19 last line, no end: [main]
main.go:1:8 package [main]
main.go:4:10  println("[main]")
with bom.txt:1:0 [main] first
with bom.txt:2:7 second [main]`},
		{"a whole word", Query{Text: "na", Word: true}, `src/naïve café.txt:3:0 [na]`},
		{"a whole word beside signs", Query{Text: "main", Word: true, Case: true}, `docs/read me.md:3:19 last line, no end: [main]
main.go:1:8 package [main]
main.go:4:10  println("[main]")
with bom.txt:1:0 [main] first
with bom.txt:2:7 second [main]`},
		{"letters beyond ASCII, any case", Query{Text: "naïve"}, "src/naïve café.txt:1:2 a [naïve] café\nsrc/naïve café.txt:2:0 [NAÏVE]"},
		{"and their case", Query{Text: "NAÏVE"}, "src/naïve café.txt:2:0 [NAÏVE]"},
		{"a regular expression", Query{Text: `^func \w+\(`, Regexp: true}, `main.go:3:0 [func Main(]) {`},
		{"one that ends a line, whose end is \\r\\n", Query{Text: `thing$`, Regexp: true}, `docs/read me.md:2:9 The MAIN [thing]`},
		{"one with a capital", Query{Text: `M\w+`, Regexp: true}, "docs/read me.md:2:4 The [MAIN] thing\nmain.go:3:5 func [Main]() {"},
		{"one whose \\W is no capital", Query{Text: `\Wmain\W`, Regexp: true}, "docs/read me.md:2:3 The[ MAIN ]thing\nmain.go:3:4 func[ Main(]) {\nmain.go:4:9  println([\"main\"])"},
		{"nor its \\pL, its flags and its groups' names", Query{Text: `(?U)(?P<Name>\pL+)\x{20}main\PL`, Regexp: true}, "docs/read me.md:2:0 [The MAIN ]thing\nmain.go:3:0 [func Main(]) {"},
		{"one as a whole word", Query{Text: `ma|main`, Regexp: true, Word: true, Case: true}, `docs/read me.md:3:19 last line, no end: [main]
main.go:1:8 package [main]
main.go:4:10  println("[main]")
with bom.txt:1:0 [main] first
with bom.txt:2:7 second [main]`},
		{"one that matches nothing of a line", Query{Text: `^$`, Regexp: true}, "main.go:2:0 []"},
		{"signs", Query{Text: `("`}, `main.go:4:8  println[("]main")`},
		{"nothing", Query{Text: "zebra"}, ""},
	} {
		if got := at(find(t, f, names, c.q)); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	got := find(t, f, names, Query{Text: "main"})
	if got.Files != 5 || got.Of != 5 || got.More || got.Part || got.Large != 0 {
		t.Errorf("%+v", got)
	}
}

// What can't be searched for is said in words, and is no error.
func TestSearchQueries(t *testing.T) {
	f, names := tree(t, map[string]string{"a.txt": "i x\nfoo(\n日本語\n"})
	for _, c := range []struct {
		q   Query
		bad string
		n   int
	}{
		{Query{}, "", 0},
		{Query{Text: "   \t"}, "", 0},
		{Query{Text: "x"}, "", 0},               // one letter: too little
		{Query{Text: "x", Word: true}, "", 1},   // but a word of one
		{Query{Text: "本"}, "", 1},               // or a character that is a word
		{Query{Text: ".", Regexp: true}, "", 0}, // as short
		{Query{Text: "foo(", Regexp: true}, "missing closing ): foo(", 0},
		{Query{Text: "foo("}, "", 1},
		{Query{Text: `\`, Regexp: true, Word: true}, "trailing backslash", 0},
		{Query{Text: "a{2000}", Regexp: true}, "invalid repeat count: {2000}", 0},
		{Query{Text: "((a{100}){100}){100}", Regexp: true}, "", 0}, // refused somehow
		{Query{Text: strings.Repeat(".{1000}", 100), Regexp: true}, "", 0},
		{Query{Text: strings.Repeat("x", MaxQuery+1)}, "too long", 0},
		{Query{Text: "a\nb"}, "within a line", 0},
		{Query{Text: "a\x00b"}, "within a line", 0},
		{Query{Text: "caf\xe9"}, "isn't text", 0},
		{Query{Text: `[[:alpha:]`, Regexp: true}, "missing closing ]", 0},
		{Query{Text: `(?P<n>`, Regexp: true}, "", 0},
		{Query{Text: `\C`, Regexp: true}, "invalid escape sequence", 0},
		{Query{Text: `x**`, Regexp: true}, "invalid nested repetition operator", 0},
		{Query{Text: `(?<=a)b`, Regexp: true}, "", 0}, // no lookbehind in RE2
		{Query{Text: `)(`, Regexp: true, Word: true}, "unexpected )", 0},
	} {
		got := find(t, f, names, c.q)
		if !strings.Contains(got.Bad, c.bad) || len(got.Matches) != c.n {
			t.Errorf("%q: bad %q (want %q), %d matches (want %d)", c.q.Text, got.Bad, c.bad, len(got.Matches), c.n)
		}
		if c.bad == "" && c.n == 0 && got.Bad == "" && !c.q.Short() && c.q.Regexp {
			t.Errorf("%q: neither searched nor refused", c.q.Text)
		}
		if strings.Contains(got.Bad, "error parsing") {
			t.Errorf("%q: %q", c.q.Text, got.Bad)
		}
	}
}

// A regular expression is RE2's: one that takes other engines for ever (2^32
// steps for these lines) takes time in step with the text.
func TestSearchRegexpIsBounded(t *testing.T) {
	f, names := tree(t, map[string]string{
		"lines.txt": strings.Repeat("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa!\n", 2000),
		"long.txt":  strings.Repeat("x", 3<<20) + "needle\n",
	})
	hostile := []string{`(a+)+$`, `(a*)*b`, `(a|aa)+$`, `(.*a){20}`, `^(([a-z])+.)+[A-Z]([a-z])+$`, `(x+x+)+y`, strings.Repeat("a?", 300) + strings.Repeat("a", 300)}
	for _, expr := range hostile {
		start := time.Now()
		got := find(t, f, names, Query{Text: expr, Regexp: true})
		if d := time.Since(start); d > SearchTime || got.Part { // half of it where nothing slows it, as the race detector does
			t.Errorf("%.40s took %v (out of time: %v)", expr, d, got.Part)
		}
	}
	// It looks at the start of a line that long; a plain text is found
	// anywhere in it.
	if got := find(t, f, names, Query{Text: `needle`, Regexp: true, Case: true}); len(got.Matches) != 0 {
		t.Errorf("3 MB into a line, by a regular expression: %s", at(got))
	}
	got := find(t, f, names, Query{Text: `needle`})
	if len(got.Matches) != 1 || got.Matches[0].Col != 3<<20 || got.Matches[0].Len != 6 || !strings.HasPrefix(got.Matches[0].Text, "…") || len(got.Matches[0].Text) > MaxLineText+8 {
		t.Errorf("3 MB into a line: %+v", got.Matches)
	}
	// The largest of them on the longest lines there are: megabytes of text
	// that nearly match. The time it's given is the time it takes, and a
	// line more: 5 s of it on a slow machine with -race. All 600 would take
	// minutes.
	long := strings.Repeat("a", maxRegexpLine*2) + "!\n"
	f, names = tree(t, map[string]string{"1.txt": strings.Repeat(long, 300), "2.txt": strings.Repeat(long, 300)})
	for _, expr := range append(hostile, strings.Repeat("a?", 450)+"b", `(?:a{0,300}){3}b`) {
		start := time.Now()
		got, err := f.search(t.Context(), names, Query{Text: expr, Regexp: true}, 200*time.Millisecond)
		if d := time.Since(start); err != nil || d > 20*time.Second {
			t.Errorf("%.40s: given 200 ms, it took %v: %v", expr, d, err)
		}
		if got.Bad == "" && !got.Part && len(got.Matches) == 0 && time.Since(start) > time.Second {
			t.Errorf("%.40s: out of time, unsaid", expr)
		}
	}
}

func TestSearchLinesAreCut(t *testing.T) {
	wide := strings.Repeat("é", 400)
	f, names := tree(t, map[string]string{
		"start.txt":  "needle " + wide + "\n",
		"middle.txt": wide + " needle " + wide + "\n",
		"end.txt":    wide + " needle",
		"huge.txt":   strings.Repeat("needle", 1000),
		"tabs.txt":   "\t\tneedle\x1b[31m\x07 red\x7f\u0085\n",
		"runes.txt":  strings.Repeat("日本語", 200) + "needle" + strings.Repeat("語", 200),
	})
	got := find(t, f, names, Query{Text: "needle"})
	if len(got.Matches) != 6 {
		t.Fatalf("%d matches", len(got.Matches))
	}
	for _, m := range got.Matches {
		if m.Text[m.Start:m.End] != "needle" {
			t.Errorf("%s: the match is %q", m.Path, m.Text[m.Start:m.End])
		}
		if m.Path != "tabs.txt" && len(m.Text) > MaxLineText+8 {
			t.Errorf("%s: %d bytes of text", m.Path, len(m.Text))
		}
	}
	by := map[string]Match{}
	for _, m := range got.Matches {
		by[m.Path] = m
	}
	if m := by["start.txt"]; m.Start != 0 || !strings.HasSuffix(m.Text, "…") || strings.HasPrefix(m.Text, "…") {
		t.Errorf("at the start: %q", m.Text)
	}
	if m := by["middle.txt"]; m.Col != 801 || !strings.HasPrefix(m.Text, "…é") || !strings.HasSuffix(m.Text, "é…") {
		t.Errorf("in the middle: %d %q", m.Col, m.Text)
	}
	if m := by["end.txt"]; !strings.HasPrefix(m.Text, "…") || !strings.HasSuffix(m.Text, " needle") {
		t.Errorf("at the end: %q", m.Text)
	}
	if m := by["tabs.txt"]; m.Text != "  needle [31m  red  " || m.Col != 2 {
		t.Errorf("control characters: %q, column %d", m.Text, m.Col)
	}
	// A match longer than what's shown is cut too.
	long := find(t, f, names, Query{Text: `(needle)+`, Regexp: true})
	if m := long.Matches[1]; m.Path != "huge.txt" || m.Len != 6000 || m.End-m.Start > MaxLineText || !strings.HasSuffix(m.Text, "…") {
		t.Errorf("a long match: %+v", m)
	}
}

// Files that aren't text, aren't UTF-8, or are too large.
func TestSearchOddFiles(t *testing.T) {
	utf16 := []byte{0xff, 0xfe}
	for _, r := range "needle in UTF-16\n" {
		utf16 = append(utf16, byte(r), 0)
	}
	f, names := tree(t, map[string]string{
		"binary.bin":   "needle\x00\x01\x02needle\n",
		"late nul.bin": strings.Repeat("needle\n", 5000) + "\x00",
		"utf16.txt":    string(utf16),
		"latin1.txt":   "caf\xe9 needle \xff\xfe\nna\xefve needle\n",
		"cut.txt":      "needle \xe6\x97", // ends inside a character
		"crlf.txt":     "one\r\nneedle\r\n\r\nneedle two\r\n",
		"cr.txt":       "old mac\rneedle\rlines\r",
		"blank.txt":    "\n\n\n",
		"just bom.txt": "\xef\xbb\xbf",
	})
	// One that the editor couldn't open isn't searched, and is counted.
	big := filepath.Join(f.root, "big.txt")
	if err := os.WriteFile(big, append(bytes.Repeat([]byte("x"), MaxEncoded), "needle\n"...), 0o644); err != nil {
		t.Fatal(err)
	}
	// One line of 50 MB, not written out.
	fh, err := os.Create(filepath.Join(f.root, "one line.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if err := fh.Truncate(50 << 20); err != nil {
		t.Fatal(err)
	}
	fh.Close()
	// As large as is searched: 12 MB of one line, the text at its end.
	edge := filepath.Join(f.root, "edge.txt")
	if err := os.WriteFile(edge, append(bytes.Repeat([]byte("y"), MaxEncoded-6), "needle"...), 0o644); err != nil {
		t.Fatal(err)
	}
	names = append(names, "big.txt", "one line.txt", "edge.txt")
	slices.Sort(names)
	got := find(t, f, names, Query{Text: "needle"})
	want := `crlf.txt:2:0 [needle]
crlf.txt:4:0 [needle] two
cut.txt:1:0 [needle] ` + "\ufffd\ufffd" + `
edge.txt
latin1.txt:1:5 caf` + "\ufffd" + ` [needle] ` + "\ufffd\ufffd" + `
latin1.txt:2:6 na` + "\ufffd" + `ve [needle]`
	var lines []string
	for l := range strings.SplitSeq(at(got), "\n") {
		if strings.HasPrefix(l, "edge.txt:1:") {
			l = "edge.txt"
		}
		if !strings.HasPrefix(l, "cr.txt") {
			lines = append(lines, l)
		}
	}
	if s := strings.Join(lines, "\n"); s != want {
		t.Errorf("got\n%s\nwant\n%s", s, want)
	}
	// Lines that end with \r alone are one line to us, as to the editor's
	// count of them; the match is still found and shown.
	if i := slices.IndexFunc(got.Matches, func(m Match) bool { return m.Path == "cr.txt" }); i < 0 || got.Matches[i].Text != "old mac needle lines" {
		t.Errorf("\\r alone: %s", at(got))
	}
	if got.Large != 2 || got.Of != len(names) {
		t.Errorf("%d too large of %d", got.Large, got.Of)
	}
	// The same through a regular expression.
	if re := find(t, f, names, Query{Text: "need.e", Regexp: true}); len(re.Matches) != len(got.Matches)-1 { // less edge.txt, 12 MB into a line
		t.Errorf("by a regular expression: %s", at(re))
	}
}

// Nothing outside the folder is read, by a link or by a name; a link in it
// isn't followed either, so a line shows once.
func TestSearchStaysInside(t *testing.T) {
	dir, outside := project(t)
	os.WriteFile(filepath.Join(dir, "src", "notes.txt"), []byte("hunter2 is in here too\n"), 0o644)
	symlink(t, filepath.Join(outside, "secret"), filepath.Join(dir, "out"))
	symlink(t, outside, filepath.Join(dir, "outdir"))
	symlink(t, filepath.Join("src", "notes.txt"), filepath.Join(dir, "in"))
	symlink(t, "src", filepath.Join(dir, "indir"))
	symlink(t, "nowhere", filepath.Join(dir, "dangling"))
	symlink(t, "loop", filepath.Join(dir, "loop"))
	f := open(t, dir)
	names := []string{
		"out", "outdir/secret", "in", "indir/notes.txt", "dangling", "loop", "src/notes.txt",
		"../outside/secret", filepath.ToSlash(filepath.Join(outside, "secret")), "src/../../outside/secret", "/etc/passwd",
		"src", ".", "", "gone.txt", "src/gone/x", "a\x00b", "nul\x00", strings.Repeat("long/", 2000) + "x",
		`..\outside\secret`, `C:\Windows\win.ini`, "//host/share/x", "src//notes.txt/",
	}
	got := find(t, f, names, Query{Text: "hunter2"})
	// indir/notes.txt is the same file through a link to its folder, which
	// stays in the project: no list of a project's files has such a name
	// (git lists the link, and a walk doesn't go through one).
	for _, m := range got.Matches {
		if m.Path != "src/notes.txt" && m.Path != "indir/notes.txt" {
			t.Errorf("found in %q: %q", m.Path, m.Text)
		}
		if !strings.Contains(m.Text, "in here too") {
			t.Errorf("read from outside: %q", m.Text)
		}
	}
	if len(got.Matches) == 0 {
		t.Error("the file in the project wasn't searched")
	}
	if got := find(t, f, names, Query{Text: "root", Regexp: true}); len(got.Matches) != 0 {
		t.Errorf("read /etc/passwd: %s", at(got))
	}
}

// Files go and change while they're searched.
func TestSearchWhileFilesChange(t *testing.T) {
	files := map[string]string{}
	for i := range 200 {
		files[fmt.Sprintf("f%03d.txt", i)] = strings.Repeat("some needle here\n", 50)
	}
	f, names := tree(t, files)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		r := rand.New(rand.NewPCG(1, 2))
		for {
			select {
			case <-stop:
				return
			default:
			}
			p := filepath.Join(f.root, names[r.IntN(len(names))])
			switch r.IntN(5) {
			case 0:
				os.Remove(p)
			case 1:
				os.WriteFile(p, bytes.Repeat([]byte("needle grows\n"), r.IntN(200_000)), 0o644)
			case 2:
				os.Truncate(p, int64(r.IntN(100)))
			case 3:
				os.Remove(p)
				os.Mkdir(p, 0o755)
			case 4:
				os.Remove(p)
				os.WriteFile(p, []byte("needle\x00"), 0o644)
			}
		}
	}()
	for range 30 {
		for _, q := range []Query{{Text: "needle"}, {Text: "n.edle", Regexp: true}, {Text: "NEEDLE", Case: true}} {
			got := find(t, f, names, q)
			for _, m := range got.Matches {
				if !strings.Contains(strings.ToLower(m.Text), "needle") {
					t.Fatalf("a match without the text: %+v", m)
				}
			}
		}
	}
	close(stop)
	<-done
}

// Thousands of lines match: the first MaxMatches come back, the same ones
// each time, in the files' order and each file's lines in theirs.
func TestSearchManyMatches(t *testing.T) {
	files := map[string]string{}
	for i := range 400 {
		var b strings.Builder
		for l := range 1 + i%40 {
			fmt.Fprintf(&b, "line %d\nneedle %d of file %d\n", l, l, i)
		}
		files[fmt.Sprintf("dir%d/f%03d.txt", i%7, i)] = b.String()
	}
	files["dir0/a huge one.txt"] = strings.Repeat("needle\n", 100_000)
	f, names := tree(t, files)
	var first string
	for i := range 20 {
		got := find(t, f, names, Query{Text: "needle"})
		if len(got.Matches) != MaxMatches || !got.More || got.Part {
			t.Fatalf("%d matches, more %v, part %v", len(got.Matches), got.More, got.Part)
		}
		if !slices.IsSortedFunc(got.Matches, func(a, b Match) int {
			if c := strings.Compare(a.Path, b.Path); c != 0 {
				return c
			}
			return a.Line - b.Line
		}) {
			t.Fatal("not by path, then line")
		}
		if s := at(got); i == 0 {
			first = s
		} else if s != first {
			t.Fatal("another answer to the same search")
		}
	}
	// As many as fit exactly aren't "more".
	few := map[string]string{"a.txt": strings.Repeat("needle\n", MaxMatches)}
	f, names = tree(t, few)
	if got := find(t, f, names, Query{Text: "needle"}); len(got.Matches) != MaxMatches || got.More {
		t.Errorf("%d matches, more %v", len(got.Matches), got.More)
	}
	os.WriteFile(filepath.Join(f.root, "a.txt"), []byte(strings.Repeat("needle\n", MaxMatches+1)), 0o644)
	if got := find(t, f, names, Query{Text: "needle"}); len(got.Matches) != MaxMatches || !got.More {
		t.Errorf("one over: %d matches, more %v", len(got.Matches), got.More)
	}
}

// corpus is a project of many files in which little matches.
func corpus(t testing.TB, n int) (*FS, []string) {
	files := map[string]string{}
	body := strings.Repeat("func handler(w http.ResponseWriter, r *http.Request) { return nil }\n", 300)
	for i := range n {
		files[fmt.Sprintf("pkg%02d/file%04d.go", i%50, i)] = body
	}
	return tree(t, files)
}

// A search that's cancelled ends at once, with nothing left running.
func TestSearchCancelled(t *testing.T) {
	f, names := corpus(t, 2000)
	before := runtime.NumGoroutine()
	for _, after := range []time.Duration{0, time.Microsecond, time.Millisecond, 5 * time.Millisecond} {
		for _, q := range []Query{{Text: "zebra"}, {Text: `z\w+a`, Regexp: true}} {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(after, cancel)
			start := time.Now()
			_, err := f.Search(ctx, names, q)
			cancel()
			if d := time.Since(start); d > 2*time.Second {
				t.Errorf("cancelled after %v, it went on for %v", after, d)
			}
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Errorf("%v", err)
			}
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := f.Search(ctx, names, Query{Text: "handler"}); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled before it began: %v", err)
	}
	for i := 0; runtime.NumGoroutine() > before; i++ {
		if i > 200 {
			buf := make([]byte, 1<<16)
			t.Fatalf("%d goroutines before, %d after:\n%s", before, runtime.NumGoroutine(), buf[:runtime.Stack(buf, true)])
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// Out of time, what it has is from the first files, whole, and it says so.
func TestSearchOutOfTime(t *testing.T) {
	files := map[string]string{}
	for i := range 3000 {
		files[fmt.Sprintf("f%04d.txt", i)] = strings.Repeat("filler line of text\n", 200) + fmt.Sprintf("needle %d\n", i)
	}
	f, names := tree(t, files)
	whole := find(t, f, names, Query{Text: "needle \\d+$", Regexp: true})
	if !whole.More || whole.Part {
		t.Fatalf("%+v", whole)
	}
	all, err := f.search(t.Context(), names, Query{Text: "nee+dle 1\\d*7$", Regexp: true}, time.Minute)
	if err != nil || all.Part || all.More || len(all.Matches) < 100 {
		t.Fatalf("%d matches, %v", len(all.Matches), err)
	}
	part := 0
	for _, limit := range []time.Duration{0, time.Nanosecond, 100 * time.Microsecond, time.Millisecond, 3 * time.Millisecond, 10 * time.Millisecond} {
		got, err := f.search(t.Context(), names, Query{Text: "nee+dle 1\\d*7$", Regexp: true}, limit)
		if err != nil {
			t.Fatalf("after %v: %v", limit, err)
		}
		sound(t, got)
		if !got.Part {
			continue // this machine did it all in time
		}
		part++
		if len(got.Matches) > len(all.Matches) || at(got) != at(Found{Matches: all.Matches[:len(got.Matches)]}) {
			t.Errorf("after %v: not the first of them:\n%s", limit, at(got))
		}
	}
	if part == 0 {
		t.Error("it never ran out of time")
	}
}

// naive is the search done the plain way, a line at a time.
func naive(names []string, files map[string]string, q Query) []string {
	fold := !q.Case && !hasCapital(q.Text, q.Regexp)
	expr := q.Text
	if !q.Regexp {
		expr = ""
		for _, r := range q.Text { // ASCII's letters find ASCII's
			switch l := regexp.QuoteMeta(string(r)); {
			case fold && 'a' <= r && r <= 'z':
				expr += "[" + l + strings.ToUpper(l) + "]"
			case fold && r >= utf8.RuneSelf:
				expr += "(?i:" + l + ")"
			default:
				expr += l
			}
		}
	} else if fold {
		expr = `(?i:` + expr + `)`
	}
	if q.Word {
		expr = `(?:^|[^\pL\pN\pM_])(` + expr + `)(?:$|[^\pL\pN\pM_])`
	} else {
		expr = `(` + expr + `)`
	}
	re := regexp.MustCompile(expr)
	var out []string
	for _, name := range names {
		text := files[name]
		if strings.Contains(text, "\x00") || text == "" {
			continue
		}
		lines := strings.Split(text, "\n")
		if lines[len(lines)-1] == "" {
			lines = lines[:len(lines)-1]
		}
		for i, line := range lines {
			if loc := re.FindStringSubmatchIndex(strings.TrimSuffix(line, "\r")); loc != nil {
				out = append(out, fmt.Sprintf("%s:%d:%d+%d", name, i+1, loc[2], loc[3]-loc[2]))
			}
		}
	}
	return out
}

// Whatever the files and the query, the lines found are those a plain search
// of each line finds.
func TestSearchAgainstPlain(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	words := []string{"foo", "Foo", "FOO", "bar", "foo_bar", "fooBar", "x", "i", "é", "été", "ÉTÉ", "日本", "a.b", "(", "$x", " ", "\t", "", "foofoo", "k", "ſ", "\r", "123", "_"}
	text := func() string {
		var b strings.Builder
		for range r.IntN(60) {
			for range r.IntN(8) {
				b.WriteString(words[r.IntN(len(words))])
				if r.IntN(3) > 0 {
					b.WriteByte(' ')
				}
			}
			switch r.IntN(10) {
			case 0:
				b.WriteString("\r\n")
			case 1:
			default:
				b.WriteByte('\n')
			}
		}
		if r.IntN(40) == 0 {
			b.WriteByte(0)
		}
		return b.String()
	}
	files := map[string]string{}
	for i := range 120 {
		files[fmt.Sprintf("d%d/f%03d", i%5, i)] = text()
	}
	f, names := tree(t, files)
	queries := []Query{}
	for _, w := range []string{"foo", "Foo", "FOO", "bar", "o_b", "oB", "é", "été", "ÉTÉ", "日本", "a.b", "(", "$x", "x ", "fo", "foofoo", "oo", "12", "_", "i", "x", "k", "s"} {
		for _, c := range []bool{false, true} {
			for _, word := range []bool{false, true} {
				queries = append(queries, Query{Text: w, Case: c, Word: word})
			}
		}
	}
	for _, e := range []string{`fo+`, `^foo`, `bar$`, `foo|foo_bar`, `\bfoo\b`, `[A-Z]+`, `\w+ \w+`, `é+`, `.`, `^$`, `x*`, `(foo)(bar)?`, `\d{2,}`, `[^a-z ]`, `\s$`, `foo\s+bar`, `(?i)BAR`, `\pL+`, `a\.b`} {
		for _, word := range []bool{false, true} {
			queries = append(queries, Query{Text: e, Regexp: true, Word: word}, Query{Text: e, Regexp: true, Word: word, Case: true})
		}
	}
	for _, q := range queries {
		if q.Short() {
			continue
		}
		got, err := f.search(t.Context(), names, q, time.Minute)
		if err != nil || got.Bad != "" {
			t.Fatalf("%+v: %v %s", q, err, got.Bad)
		}
		sound(t, got)
		var lines []string
		for _, m := range got.Matches {
			lines = append(lines, fmt.Sprintf("%s:%d:%d+%d", m.Path, m.Line, m.Col, m.Len))
		}
		want := naive(names, files, q)
		if len(want) > MaxMatches {
			if !got.More {
				t.Errorf("%+v: not said to have more", q)
			}
			want = want[:MaxMatches]
		}
		if !slices.Equal(lines, want) {
			for i := range min(len(lines), len(want)) {
				if lines[i] != want[i] {
					t.Errorf("%+v: match %d is %s, a plain search has %s", q, i, lines[i], want[i])
					break
				}
			}
			if len(lines) != len(want) {
				t.Errorf("%+v: %d lines, a plain search has %d", q, len(lines), len(want))
			}
		}
		// The texts in memory, as tests of the app search them.
		if mem := SearchTexts(names, func(n string) string { return files[n] }, q); at(mem) != at(got) {
			t.Errorf("%+v: in memory it finds\n%s", q, at(mem))
		}
	}
}

// Any bytes as a file and any text as a query: it holds to its bounds.
func FuzzSearchScan(f *testing.F) {
	f.Add([]byte("hello world\nHELLO\r\n"), "hello", false, false, false)
	f.Add([]byte("\xef\xbb\xbfna\xefve \xe6\x97\n"), "ve", true, true, false)
	f.Add([]byte(strings.Repeat("é", 300)+"x\n"), `é+x`, false, false, true)
	f.Add([]byte("a\x00b"), "a", false, true, false)
	f.Add([]byte("\r\r\n\n\r"), `^$`, false, false, true)
	f.Add([]byte(strings.Repeat("ab", 500)), `(ab)*`, false, true, true)
	f.Fuzz(func(t *testing.T, data []byte, text string, matchCase, word, re bool) {
		q := Query{Text: text, Case: matchCase, Word: word, Regexp: re}
		m, bad := q.compile()
		if m == nil {
			if bad != "" && (strings.Contains(bad, "\n") || len(bad) > 2*MaxQuery+200) {
				t.Errorf("said of %q: %q", text, bad)
			}
			return
		}
		var low []byte
		var stop atomic.Bool
		ms := m.scan("f", data, &low, 10, &stop)
		sound(t, Found{Matches: append([]Match{}, ms...)})
		lines := bytes.Count(data, []byte{'\n'}) + 1
		last := 0
		for _, x := range ms {
			if x.Line <= last || x.Line > lines {
				t.Errorf("line %d after %d, of %d", x.Line, last, lines)
			}
			last = x.Line
		}
		if len(ms) > 10 {
			t.Errorf("%d matches of 10 asked for", len(ms))
		}
	})
}

func BenchmarkSearch(b *testing.B) {
	f, names := corpus(b, 5000) // 100 MB in 5,000 files
	for _, q := range []Query{{Text: "zebra"}, {Text: "Zebra"}, {Text: "zebra", Word: true}, {Text: "return", Word: true, Case: true}, {Text: `z\w+a`, Regexp: true}, {Text: `Resp\w+Writer z`, Regexp: true}} {
		b.Run(fmt.Sprintf("%+v", q), func(b *testing.B) {
			for b.Loop() {
				if _, err := f.Search(b.Context(), names, q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
