package canvas

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// save merges els into dir's canvas, as the app's save does.
func save(dir string, els []Element, files map[string]any) (*Scene, error) {
	return Update(dir, func(sc *Scene) error {
		sc.Elements = Merge(sc.Elements, els)
		for id, f := range files {
			sc.Files[id] = f
		}
		return nil
	})
}

func stroke(i int, deleted bool) Element {
	return Element{"id": "e" + strconv.Itoa(i), "type": "freedraw", "version": 2.0, "versionNonce": 1.0,
		"isDeleted": deleted, "updated": float64(time.Now().UnixMilli())}
}

// A canvas that had its fill of elements, most of them erased, still takes
// new ones, and never at the cost of one that's shown.
func TestErasingMakesRoom(t *testing.T) {
	dir := t.TempDir()
	var els []Element
	for i := range MaxElements {
		els = append(els, stroke(i, i >= 10))
	}
	if _, err := save(dir, els, nil); err != nil {
		t.Fatal(err)
	}
	// The page sends all it has, erased ones too.
	sc, err := save(dir, append(els, stroke(MaxElements, false)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(sc.Live()); n != 11 {
		t.Errorf("%d elements shown, want 11", n)
	}
	for i := range MaxElements { // full of what's shown: it says so
		els[i] = stroke(i, false)
		els[i]["version"] = 3.0
	}
	if _, err := save(dir, append(els, stroke(MaxElements, false)), nil); err == nil {
		t.Error("more than it may have were saved")
	}
	if sc, err := Load(dir); err != nil || len(sc.Live()) != 11 {
		t.Errorf("after a refused save: %v", err)
	}
}

func TestErasedPicturesMakeRoom(t *testing.T) {
	dir := t.TempDir()
	picture := func(i int, deleted bool) (Element, map[string]any) {
		id := "f" + strconv.Itoa(i)
		return Element{"id": "p" + strconv.Itoa(i), "type": "image", "fileId": id, "version": 2.0, "isDeleted": deleted},
			map[string]any{id: map[string]any{"mimeType": "image/png", "dataURL": "data:image/png;base64," + strings.Repeat("A", 3<<20)}}
	}
	for i := range 2 {
		e, f := picture(i, i == 0)
		if _, err := save(dir, []Element{e}, f); err != nil {
			t.Fatal(err)
		}
	}
	e, f := picture(2, false)
	sc, err := save(dir, []Element{e}, f)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Files) != 2 || sc.Files["f1"] == nil || sc.Files["f2"] == nil {
		t.Errorf("%d pictures kept", len(sc.Files))
	}
}

// What's drawn on a canvas whose file broke meanwhile is saved, and the
// broken file is kept.
func TestBrokenFileIsPutAside(t *testing.T) {
	for _, junk := range []string{"", "{", `{"type":"cad"}`, `{"type":"excalidraw","elements":{}}`, strings.Repeat("x", MaxBytes+1)} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, File), []byte(junk), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := save(dir, []Element{stroke(1, false)}, nil); err != nil {
			t.Errorf("%.20q: %v", junk, err)
			continue
		}
		if sc, err := Load(dir); err != nil || len(sc.Live()) != 1 {
			t.Errorf("%.20q: loaded: %v", junk, err)
		}
		m, _ := filepath.Glob(filepath.Join(dir, "canvas-broken-*"))
		if len(m) != 1 {
			t.Fatalf("%.20q: put aside: %v", junk, m)
		}
		if b, _ := os.ReadFile(m[0]); string(b) != junk {
			t.Errorf("%.20q isn't kept whole", junk)
		}
	}
}

// A picture of a kind that isn't kept is said to be, each time.
func TestPictureNotKept(t *testing.T) {
	sc := New()
	sc.Elements = []Element{{"id": "p", "type": "image", "fileId": "svg"}}
	if n := sc.Sanitize(); len(n) != 1 || !strings.Contains(n[0], "1 picture") {
		t.Errorf("notes %q", n)
	}
}
