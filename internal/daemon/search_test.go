package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/guptap504/agentyard/internal/control"
)

func paths(f control.FileFound) string {
	var out []string
	for _, m := range f.Matches {
		out = append(out, m.Path)
	}
	return strings.Join(out, " ")
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

// testSearchOverTheLink is TestLinkedDaemons' part for "Find in Files": A
// searches y's folder on B, in the files git lists there and no others.
func testSearchOverTheLink(t *testing.T, ctx context.Context, a, b *Daemon, repo string) {
	t.Helper()
	y := filepath.Join(repo, "y")
	write(t, filepath.Join(y, ".gitignore"), "ignored.txt\n/build/\n")
	write(t, filepath.Join(y, "ignored.txt"), "a needle that git ignores\n")
	write(t, filepath.Join(y, "build", "out.txt"), "needle\n")
	write(t, filepath.Join(y, "src", "app.txt"), "one\nthe Needle is here\n")
	write(t, filepath.Join(y, "new file.txt"), "needle, not added yet\n")
	write(t, filepath.Join(repo, "x", "secret"), "x's needle\n")
	for _, p := range []control.FileParams{{Host: "b", Agent: "y"}, {Agent: "y@b"}} {
		got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: p, Query: control.FileQuery{Text: "needle"}, Session: "s", Fresh: true})
		if err != nil || paths(got) != "new file.txt src/app.txt" || got.More || got.Part {
			t.Fatalf("search %+v: %q %+v %v", p, paths(got), got, err)
		}
		if m := got.Matches[1]; m.Line != 2 || m.Col != 4 || m.Text[m.Start:m.End] != "Needle" {
			t.Errorf("search %+v: %+v", p, m)
		}
	}
	// A file made since is found by a search that starts anew, and at the
	// latest once the list is a few seconds old.
	write(t, filepath.Join(y, "src", "later.txt"), "needle\n")
	if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Query: control.FileQuery{Text: "needle", Case: true}, Fresh: true}); err != nil || paths(got) != "new file.txt src/later.txt" {
		t.Errorf("a file made since: %q %v", paths(got), err)
	}
	// What can't be searched for is said, and is no error; too little is
	// nothing.
	if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Query: control.FileQuery{Text: "need(", Regexp: true}}); err != nil || !strings.Contains(got.Bad, "missing closing )") || got.Matches == nil {
		t.Errorf("not a regular expression: %+v %v", got, err)
	}
	for _, session := range []string{"", "s"} {
		if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Query: control.FileQuery{Text: "n"}, Session: session}); err != nil || len(got.Matches) != 0 || got.Bad != "" {
			t.Errorf("one letter: %+v %v", got, err)
		}
	}
	// Here, by name: x is A's own, and nothing of it is found from y.
	if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "x"}, Query: control.FileQuery{Text: "x's"}, Fresh: true}); err != nil || paths(got) != "secret" {
		t.Errorf("x on a: %q %v", paths(got), err)
	}
	if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Query: control.FileQuery{Text: "x's"}, Fresh: true}); err != nil || len(got.Matches) != 0 {
		t.Errorf("x's secret from y: %+v %v", got, err)
	}
	// Not on a host mesh.yaml lacks, nor y's on A; B takes no hop on from
	// the link, and no session that's too long a name.
	for _, p := range []control.FileParams{{Host: "nowhere", Agent: "y"}, {Agent: "y"}, {Host: "b", Agent: "x"}} {
		if got, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: p, Query: control.FileQuery{Text: "needle"}}); err == nil {
			t.Errorf("search %+v: %+v", p, got)
		}
	}
	for _, raw := range []string{`{"agent":"x@a","query":{"text":"needle"}}`, `{"host":"a","agent":"x","query":{"text":"needle"}}`, `{"agent":"y","query":{"text":"needle"},"session":"` + strings.Repeat("s", maxSession+1) + `"}`, `{"agent":"y","query":"needle"}`, `[]`} {
		if got, err := b.searchFromLink(ctx, "a", []byte(raw)); err == nil {
			t.Errorf("b took %s: %+v", raw, got)
		}
	}
	if _, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Session: strings.Repeat("s", maxSession+1)}); err == nil {
		t.Error("a session with too long a name")
	}
	// A machine whose agentyard is from before this (0.9.0) doesn't know
	// the method: it says so at once, and what to do.
	methodFileSearch = "file_search_as_0.9.0_knows_it"
	defer func() { methodFileSearch = control.MethodFileSearch }()
	start := time.Now()
	_, err := a.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "y@b"}, Query: control.FileQuery{Text: "needle"}, Session: "s"})
	if err == nil || err.Error() != "b's agentyard is older than this one: update b in Machines to search its files" || time.Since(start) > 5*time.Second {
		t.Errorf("an older machine, after %v: %v", time.Since(start), err)
	}
}

// A session's next search ends the one before it; another session's doesn't,
// nor the same name from another host.
func TestSearchSessions(t *testing.T) {
	var s searches
	ctx := t.Context()
	one, doneOne := s.begin(ctx, "app")
	other, doneOther := s.begin(ctx, "another app")
	linked, doneLinked := s.begin(ctx, "b\x00app")
	none, doneNone := s.begin(ctx, "")
	two, doneTwo := s.begin(ctx, "app")
	if one.Err() == nil {
		t.Error("the search before it goes on")
	}
	if other.Err() != nil || linked.Err() != nil || none.Err() != nil || two.Err() != nil {
		t.Error("it ended a search that isn't its session's")
	}
	doneOne() // late: the newer search is still the session's
	three, doneThree := s.begin(ctx, "app")
	if two.Err() == nil || three.Err() != nil {
		t.Error("the first one's end let go of the second")
	}
	for _, done := range []func(){doneTwo, doneThree, doneOther, doneLinked, doneNone} {
		done()
	}
	if len(s.by) != 0 {
		t.Errorf("%d sessions kept", len(s.by))
	}
	if three.Err() == nil || none.Err() == nil {
		t.Error("a search that's done has its context still")
	}
}

// testSearchThroughTheControlSocket is the app's way to it, in a folder that
// is no repo: the folders tools fill are passed over.
func testSearchThroughTheControlSocket(t *testing.T, ctx context.Context, c *control.Client, folder string) {
	t.Helper()
	write(t, filepath.Join(folder, "node_modules", "dep", "index.js"), "package main, says a dependency\n")
	write(t, filepath.Join(folder, "docs", "notes.md"), "# Notes\nthe Package Main is in main.go\n")
	search := func(q control.FileQuery, session string) control.FileFound {
		t.Helper()
		got, err := c.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: "backend"}, Query: q, Session: session, Fresh: true})
		if err != nil {
			t.Fatalf("%+v: %v", q, err)
		}
		return got
	}
	if got := search(control.FileQuery{Text: "package main"}, "app"); paths(got) != "docs/notes.md main.go" || got.Files != 2 {
		t.Errorf("found in %q, of %d files", paths(got), got.Files)
	}
	if got := search(control.FileQuery{Text: "package main", Case: true}, "app"); paths(got) != "main.go" {
		t.Errorf("with its case: %q", paths(got))
	}
	if got := search(control.FileQuery{Text: `^pack.ge \w+ //`, Regexp: true}, ""); paths(got) != "main.go" {
		t.Errorf("a regular expression: %q", paths(got))
	}
	if got := search(control.FileQuery{Text: `*a`, Regexp: true}, ""); !strings.Contains(got.Bad, "missing argument to repetition operator") {
		t.Errorf("not a regular expression: %+v", got)
	}
	for _, agent := range []string{"lead", "nope", "backend@elsewhere", ""} {
		if got, err := c.FileSearch(ctx, control.FileSearchParams{FileParams: control.FileParams{Agent: agent}, Query: control.FileQuery{Text: "package"}}); err == nil {
			t.Errorf("searched %q: %+v", agent, got)
		}
	}
	// The app lets go of a search: the call ends.
	gone, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.FileSearch(gone, control.FileSearchParams{FileParams: control.FileParams{Agent: "backend"}, Query: control.FileQuery{Text: "package"}}); !errors.Is(err, context.Canceled) {
		t.Errorf("a search let go of: %v", err)
	}
}
