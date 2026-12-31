package guest

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/results"
	"github.com/guptap504/agentyard/internal/testkit"
	"github.com/guptap504/agentyard/internal/wire"
	"time"
)

// result_publish through a real broker: text, a file, a folder, a new
// version, and what's refused.
func TestPublishThroughARealBroker(t *testing.T) {
	dir := testkit.ShortDir(t)
	sock, _ := startRealBroker(t, dir, broker.Options{})
	e := newMCPEnvAt(t, sock)
	work := t.TempDir()
	write := func(name string, body []byte) string {
		p := filepath.Join(work, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ok := func(args map[string]any) (l wire.ResultLine) {
		t.Helper()
		r := e.mustCall(wire.MethodResultPublish, args, nil, "")
		if err := json.Unmarshal([]byte(text(r)), &l); r.IsError || err != nil {
			t.Fatalf("publish %v: %s", args, text(r))
		}
		return l
	}
	no := func(args map[string]any, why string) {
		t.Helper()
		if r := e.mustCall(wire.MethodResultPublish, args, nil, ""); !r.IsError || !strings.Contains(text(r), why) {
			t.Errorf("publish %v: %s; want %q", args, text(r), why)
		}
	}
	if l := ok(map[string]any{"title": "Plan", "text": "# Plan"}); l.ID != "r-1" || l.Kind != "markdown" || l.Seen {
		t.Errorf("text = %+v", l)
	}
	// Over a part, so that it comes in several.
	big := bytes.Repeat([]byte("0123456789"), results.MaxPart/10+7)
	if l := ok(map[string]any{"title": "Dump", "path": write("dump.bin", append([]byte{0}, big...))}); l.Kind != "file" {
		t.Errorf("a file = %+v", l)
	}
	site := filepath.Join(work, "site")
	write("site/index.html", []byte("<img src=img/a.png>"))
	write("site/img/a.png", []byte("PNG"))
	write("site/empty.css", nil)
	write("site/.env", []byte("SECRET=1"))
	write("site/.git/config", []byte("x"))
	write("site/node_modules/x/index.js", []byte("x"))
	if err := os.Symlink("/etc", filepath.Join(site, "etc")); err != nil {
		t.Log(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(site, "hosts")); err != nil {
		t.Log(err)
	}
	if l := ok(map[string]any{"update": "r-1", "path": site, "note": "now a page"}); l.ID != "r-1" || l.Version != 2 || l.Kind != "page" || l.Title != "Plan" {
		t.Errorf("a folder = %+v", l)
	}
	st := results.Open(dir, time.Now)
	all, err := st.List()
	if err != nil || len(all) != 2 {
		t.Fatalf("%d results, %v", len(all), err)
	}
	var names []string
	for _, f := range all[0].Last().Files {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, " "); got != "empty.css img/a.png index.html" {
		t.Errorf("the folder's files: %s", got)
	}
	var got []byte
	for int64(len(got)) < all[1].Last().Files[0].Size {
		b, _, err := st.Read(all[1].ID, 0, 0, int64(len(got)))
		if err != nil || len(b) == 0 {
			t.Fatal(err)
		}
		got = append(got, b...)
	}
	if !bytes.Equal(got[1:], big) {
		t.Error("the big file isn't what was sent")
	}

	no(map[string]any{"title": "x"}, "either text")
	no(map[string]any{"title": "x", "text": "a", "path": "b"}, "either text")
	no(map[string]any{"text": "a"}, "title")
	no(map[string]any{"title": "x", "path": filepath.Join(work, "none.md")}, "none.md")
	no(map[string]any{"title": "x", "text": "a", "update": "r-99"}, "no result r-99")
	os.Mkdir(filepath.Join(work, "bare"), 0o755)
	no(map[string]any{"title": "x", "path": filepath.Join(work, "bare")}, "no files")
	write("two/a.md", []byte("a"))
	write("two/b.md", []byte("b"))
	no(map[string]any{"title": "x", "path": filepath.Join(work, "two")}, "say with main")
	if err := os.Truncate(write("huge.bin", nil), results.MaxBytes+1); err != nil {
		t.Fatal(err)
	}
	no(map[string]any{"title": "x", "path": filepath.Join(work, "huge.bin")}, "over 100 MB")

	r := e.mustCall(wire.MethodResultList, nil, nil, "")
	var ls []wire.ResultLine
	if err := json.Unmarshal([]byte(text(r)), &ls); err != nil || len(ls) != 2 || ls[0].ID != "r-1" || ls[0].Shows != "index.html" {
		t.Errorf("list: %s", text(r))
	}
}
