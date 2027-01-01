package results

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var at = time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)

func store(t *testing.T) (*Store, string) {
	t.Helper()
	home := t.TempDir()
	return Open(home, func() time.Time { at = at.Add(time.Second); return at }), home
}

// put publishes files, name and text by turns.
func put(s *Store, agent string, m Meta, files ...string) (Result, error) {
	up := ""
	for i := 0; i < len(files); i += 2 {
		var err error
		if up, err = s.Add(agent, up, files[i], []byte(files[i+1])); err != nil {
			return Result{}, err
		}
	}
	return s.Publish(agent, up, m)
}

func must(t *testing.T, r Result, err error) Result {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestPublishUpdateReadDelete(t *testing.T) {
	s, home := store(t)
	r, err := put(s, "web", Meta{Title: "  A\nreport ", Note: "first"}, "index.md", "# hi", "a/b.png", "PNG")
	must(t, r, err)
	if r.ID != "r-1" || r.Title != "A report" || r.Last().Kind != Markdown || r.Last().Main != 0 || !r.New() {
		t.Fatalf("published %+v", r)
	}
	r, err = put(s, "web", Meta{Update: "r-1", Note: "shorter"}, "page.html", "<p>")
	must(t, r, err)
	if len(r.Versions) != 2 || r.Last().N != 2 || r.Last().Kind != Page || r.Title != "A report" {
		t.Fatalf("updated %+v", r)
	}
	for _, c := range []struct {
		v, f int
		want string
	}{{0, 0, "<p>"}, {2, 0, "<p>"}, {1, 1, "PNG"}, {1, 0, "# hi"}} {
		if b, n, err := s.Read("r-1", c.v, c.f, 0); err != nil || string(b) != c.want || n != int64(len(c.want)) {
			t.Errorf("read v%d file %d = %q, %d, %v", c.v, c.f, b, n, err)
		}
	}
	if b, _, err := s.Read("r-1", 1, 0, 2); err != nil || string(b) != "hi" {
		t.Errorf("read on = %q, %v", b, err)
	}
	if b, _, err := s.Read("r-1", 1, 0, 99); err != nil || len(b) != 0 {
		t.Errorf("read past the end = %q, %v", b, err)
	}
	if r, err := s.See("r-1", 99); err != nil || r.Seen != 2 || r.New() {
		t.Errorf("seen = %+v, %v", r, err)
	}
	// Another daemon on the same folder has it all.
	s = Open(home, s.now)
	if all, err := s.List(); err != nil || len(all) != 1 || all[0].Seen != 2 {
		t.Fatalf("list = %+v, %v", all, err)
	}
	if _, err := s.Delete("r-1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Read("r-1", 0, 0, 0); !errors.Is(err, ErrNone) {
		t.Errorf("read a deleted one: %v", err)
	}
	// Its number isn't given out again: its agent may still know it.
	if r, err := put(s, "web", Meta{Title: "x"}, "a.txt", "a"); err != nil || r.ID != "r-2" {
		t.Errorf("after a delete: %s, %v", r.ID, err)
	}
}

func TestOnlyItsOwn(t *testing.T) {
	s, _ := store(t)
	must(t, Result{}, errors.Join(func() error { _, err := put(s, "web", Meta{Title: "x"}, "a.txt", "a"); return err }()))
	if _, err := put(s, "api", Meta{Update: "r-1"}, "a.txt", "mine now"); err == nil {
		t.Error("an agent changed another's result")
	}
	up, _ := s.Add("web", "", "a.txt", []byte("a"))
	if _, err := s.Publish("api", up, Meta{Title: "x"}); err == nil {
		t.Error("an agent published another's files")
	}
	if _, err := s.Add("api", up, "b.txt", nil); err == nil {
		t.Error("an agent added to another's files")
	}
}

func TestNamesAndIDsThatLeadElsewhere(t *testing.T) {
	s, home := store(t)
	for _, name := range []string{"", ".", "..", "../x", "/etc/passwd", "a/../b", "a//b", `..\x`, `C:\x`, "c:x", "a\x00b", "a\nb", "a/", string([]byte{0xff}), strings.Repeat("n", 401)} {
		if _, err := s.Add("web", "", name, nil); err == nil {
			t.Errorf("took a file named %q", name)
		}
	}
	os.WriteFile(filepath.Join(home, "result.json"), []byte(`{"id":"..","versions":[{"n":1}]}`), 0o600)
	for _, id := range []string{"", "..", "../..", "r-0", "r-1/../..", "r-", "last", "new-1", `r-1\..`} {
		if _, _, err := s.Read(id, 0, 0, 0); !errors.Is(err, ErrNone) {
			t.Errorf("read %q: %v", id, err)
		}
		if _, err := s.Delete(id); !errors.Is(err, ErrNone) {
			t.Errorf("deleted %q: %v", id, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "result.json")); err != nil {
		t.Error("a file outside is gone")
	}
	r, err := put(s, "web", Meta{Title: "x"}, "a.txt", "a")
	must(t, r, err)
	for _, c := range [][3]int{{9, 0, 0}, {-1, 0, 0}, {0, -1, 0}, {0, 1, 0}, {0, 0, -1}} {
		if _, _, err := s.Read("r-1", c[0], c[1], int64(c[2])); !errors.Is(err, ErrNone) {
			t.Errorf("read %v: %v", c, err)
		}
	}
}

func TestWhichFileShowsAndHow(t *testing.T) {
	s, _ := store(t)
	for _, c := range []struct {
		main  string
		files string // names, with commas
		want  string
		kind  Kind
	}{
		{"", "a.PNG", "a.PNG", Picture},
		{"", "style.css,index.html", "index.html", Page},
		{"", "a.svg", "a.svg", Page},
		{"b.csv", "a.md,b.csv", "b.csv", Table},
		{"./b.pdf", "a.md,b.pdf", "b.pdf", PDF},
		{"", "a.md,b.md", "", ""},
		{"c.md", "a.md,b.md", "", ""},
		{"", "main.go", "main.go", Text},
		{"", "README.md,x.png", "README.md", Markdown},
	} {
		var files []string
		for n := range strings.SplitSeq(c.files, ",") {
			files = append(files, n, "text")
		}
		r, err := put(s, "web", Meta{Title: "x", Main: c.main}, files...)
		if c.want == "" {
			if err == nil {
				t.Errorf("%s: published, showing %s", c.files, r.Last().Files[r.Last().Main].Name)
			}
			continue
		}
		if err != nil || r.Last().Files[r.Last().Main].Name != c.want || r.Last().Kind != c.kind {
			t.Errorf("%s: %+v, %v", c.files, r, err)
		}
	}
	// What isn't text isn't shown as text, whatever its name.
	for _, body := range []string{"a\x00b", "\xff\xfe", strings.Repeat("x", maxText+1)} {
		if r, err := put(s, "web", Meta{Title: "x"}, "a.csv", body); err != nil || r.Last().Kind != Other {
			t.Errorf("%.5q is %s, %v", body, r.Last().Kind, err)
		}
	}
}

func TestLimits(t *testing.T) {
	s, home := store(t)
	big := bytes.Repeat([]byte("x"), MaxPart)
	if _, err := s.Add("web", "", "a", append(big, 'x')); err == nil {
		t.Error("took a part that's too long")
	}
	up, err := s.Add("web", "", "a.bin", big)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i < MaxBytes/MaxPart; i++ {
		if up, err = s.Add("web", up, "a.bin", big); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = s.Add("web", up, "b.bin", []byte("x")); err == nil {
		t.Error("took over the limit")
	}
	up = ""
	for i := range MaxFiles {
		if up, err = s.Add("web", up, fmt.Sprint(i), nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Add("web", up, "more", nil); err == nil {
		t.Error("took a file too many")
	}
	if _, err := s.Add("web", up, "3", nil); err == nil {
		t.Error("took a file twice")
	}
	// Old versions go, and keep their numbers.
	r, err := put(s, "api", Meta{Title: "x"}, "a.txt", "1")
	must(t, r, err)
	for i := 2; i <= MaxVersions+3; i++ {
		if r, err = put(s, "api", Meta{Update: r.ID}, "a.txt", fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	if len(r.Versions) != MaxVersions || r.Versions[0].N != 4 {
		t.Errorf("%d versions from %d", len(r.Versions), r.Versions[0].N)
	}
	if b, _, err := s.Read(r.ID, 4, 0, 0); err != nil || string(b) != "4" {
		t.Errorf("the oldest kept = %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(home, "results", r.ID, "v3")); !os.IsNotExist(err) {
		t.Error("an old version's files stayed")
	}
	// Those begun and left don't pile up, nor stay after a restart.
	for range maxOpen + 5 {
		if _, err := s.Add("idle", "", "a", nil); err != nil {
			t.Fatal(err)
		}
	}
	left := func() int { m, _ := filepath.Glob(filepath.Join(home, "results", "new-*")); return len(m) }
	if n := left(); n > maxOpen+1 { // idle's and web's
		t.Errorf("%d are left", n)
	}
	s = Open(home, s.now)
	if n := left(); n != 0 {
		t.Errorf("%d are left after a restart", n)
	}
	if _, err := s.Publish("web", up, Meta{Title: "x"}); !errors.Is(err, errLate) {
		t.Errorf("published what a restart threw away: %v", err)
	}
}

func TestBrokenRecordsAndManyAtOnce(t *testing.T) {
	s, home := store(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			if _, err := put(s, "web", Meta{Title: fmt.Sprint(i)}, "a.txt", fmt.Sprint(i), "index.html", "x"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	for id, text := range map[string]string{"r-1": "{", "r-2": `{"id":"r-9","versions":[{"n":1}]}`, "r-3": `{"id":"r-3"}`} {
		os.WriteFile(filepath.Join(home, "results", id, record), []byte(text), 0o600)
	}
	os.WriteFile(filepath.Join(home, "results", "last"), []byte("what"), 0o600)
	all, err := s.List()
	if err != nil || len(all) != 5 {
		t.Fatalf("%d results, %v", len(all), err)
	}
	if r, err := put(s, "web", Meta{Title: "x"}, "a.txt", "a"); err != nil || r.ID != "r-9" {
		t.Errorf("next = %s, %v", r.ID, err)
	}
	if got := oneLine(strings.Repeat("é", 200), maxTitle); len(got) > maxTitle || !strings.HasSuffix(got, "é…") {
		t.Errorf("cut to %q", got)
	}
}
