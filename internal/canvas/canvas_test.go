package canvas

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)

func diagram(t *testing.T) *Scene {
	t.Helper()
	sc := New()
	_, err := sc.Apply(Ops{Add: []Shape{
		{ID: "api", Type: "rectangle", X: new(float64(100)), Y: new(float64(80)), Text: new("API server"), Fill: new("#a5d8ff")},
		{ID: "db", Type: "ellipse", X: new(float64(500)), Y: new(float64(80)), Text: new("Postgres")},
		{ID: "a1", Type: "arrow", From: new("api"), To: new("db"), Text: new("SQL")},
	}}, now)
	if err != nil {
		t.Fatal(err)
	}
	return sc
}

func TestApplyBuildsBoundElements(t *testing.T) {
	sc := diagram(t)
	api, _ := sc.Get("api")
	lbl, ok := sc.Get("api-label")
	if !ok || lbl.str("containerId") != "api" || lbl.str("text") != "API server" {
		t.Fatalf("label: %v", lbl)
	}
	bound := fmt.Sprint(api["boundElements"])
	if !strings.Contains(bound, "api-label") || !strings.Contains(bound, "a1") {
		t.Fatalf("api's boundElements: %s", bound)
	}
	a1, _ := sc.Get("a1")
	if b := a1["startBinding"].(map[string]any); b["elementId"] != "api" {
		t.Fatalf("start binding: %v", b)
	}
	// It starts at api's right edge and ends at db's left one.
	if x := a1.num("x"); x != api.num("x")+api.num("width")+8 {
		t.Fatalf("arrow starts at x=%v", x)
	}
	if got := sc.Describe(); !strings.Contains(got, `rectangle api "API server" at (100,80) 170x80 fill #a5d8ff`) ||
		!strings.Contains(got, `arrow a1 api -> db "SQL"`) || strings.Contains(got, "api-label") {
		t.Fatalf("describe:\n%s", got)
	}
}

func TestUpdateMovesWhatHangsOnIt(t *testing.T) {
	sc := diagram(t)
	before := sc.SceneVersion()
	a1, _ := sc.Get("a1")
	x0 := a1.num("x")
	if _, err := sc.Apply(Ops{Update: []Shape{{ID: "api", X: new(float64(0)), Text: new("API v2")}}}, now); err != nil {
		t.Fatal(err)
	}
	a1, _ = sc.Get("a1")
	lbl, _ := sc.Get("api-label")
	if a1.num("x") == x0 || lbl.str("text") != "API v2" || lbl.num("x") > 80 {
		t.Fatalf("arrow x %v (was %v), label %q at %v", a1.num("x"), x0, lbl.str("text"), lbl.num("x"))
	}
	if sc.SceneVersion() <= before {
		t.Fatal("the version didn't go up")
	}
	if _, err := sc.Apply(Ops{Update: []Shape{{ID: "api", Type: "ellipse"}}}, now); err == nil {
		t.Fatal("a type change went through")
	}
}

func TestDeleteTakesLabelAndBindings(t *testing.T) {
	sc := diagram(t)
	if _, err := sc.Apply(Ops{Delete: []string{"db"}}, now); err != nil {
		t.Fatal(err)
	}
	if _, ok := sc.Get("db-label"); ok {
		t.Fatal("db's label survived it")
	}
	a1, _ := sc.Get("a1")
	if a1["endBinding"] != nil {
		t.Fatal("the arrow is still bound to db")
	}
	// The tombstone stays, so the deletion wins a merge.
	tomb := sc.byID()["db"]
	if tomb == nil || !tomb.Deleted() {
		t.Fatal("no tombstone")
	}
	// The id may be used again: the new element wins over the tombstone
	// in a merge, whichever side holds which.
	old := Element{}
	maps.Copy(old, tomb)
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "db", Type: "rectangle", Text: new("DB again")}}}, now); err != nil {
		t.Fatal(err)
	}
	for _, m := range [][]Element{Merge(sc.Elements, []Element{old}), Merge([]Element{old}, sc.Elements)} {
		for _, e := range m {
			if e.ID() == "db" && e.Deleted() {
				t.Fatal("the tombstone won over the new db")
			}
		}
	}
}

func el(id string, v, n int64) Element {
	return Element{"id": id, "version": float64(v), "versionNonce": float64(n)}
}

func TestMergeIsExcalidrawsRule(t *testing.T) {
	cur := []Element{el("a", 3, 50), el("b", 1, 10), el("c", 2, 7)}
	in := []Element{el("a", 2, 1), el("b", 2, 99), el("c", 2, 5), el("d", 1, 1)}
	for _, got := range [][]Element{Merge(cur, in), Merge(in, cur)} {
		m := map[string]Element{}
		for _, e := range got {
			m[e.ID()] = e
		}
		if len(got) != 4 || m["a"].Version() != 3 || m["b"].Version() != 2 || m["c"].Nonce() != 5 || m["d"] == nil {
			t.Fatalf("merge: %v", got)
		}
	}
	tomb := el("b", 3, 1)
	tomb["isDeleted"] = true
	if got := Merge(cur, []Element{tomb}); !got[1].Deleted() {
		t.Fatal("a newer deletion lost")
	}
}

func TestMergeOrdersByIndex(t *testing.T) {
	a, b, c := el("a", 1, 1), el("b", 1, 1), el("c", 1, 1)
	a["index"], b["index"] = "a2", "a0"
	got := Merge([]Element{a, c}, []Element{b})
	var ids []string
	for _, e := range got {
		ids = append(ids, e.ID())
	}
	if strings.Join(ids, ",") != "b,a,c" {
		t.Fatalf("order %v", ids)
	}
}

// The app and the broker write the same file: neither loses the other's
// change.
func TestUpdateUnderLockLosesNothing(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Go(func() {
			_, err := Update(dir, func(sc *Scene) error {
				_, err := sc.Apply(Ops{Add: []Shape{{ID: fmt.Sprintf("n%d", i), Type: "rectangle", X: new(float64(i) * 200), Y: new(float64(0))}}}, now)
				return err
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	sc, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(sc.Live()); n != 20 {
		t.Fatalf("%d elements, want 20", n)
	}
	data, _ := os.ReadFile(filepath.Join(dir, File))
	var raw map[string]any
	if json.Unmarshal(data, &raw) != nil || raw["type"] != "excalidraw" {
		t.Fatalf("not an excalidraw file: %.80s", data)
	}
}

func TestSymlinkIsNeverFollowed(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	os.WriteFile(secret, []byte(`{"type":"excalidraw","elements":[]}`), 0o600)
	if err := os.Symlink(secret, filepath.Join(dir, File)); err != nil {
		t.Skip(err)
	}
	if _, err := Update(dir, func(sc *Scene) error {
		_, err := sc.Apply(Ops{Add: []Shape{{ID: "x", Type: "text", Text: new("hi")}}}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(secret); !strings.Contains(string(b), `"elements":[]`) {
		t.Fatal("the write went through the symlink")
	}
}

func TestParseRefusesWhatIsntAScene(t *testing.T) {
	for _, in := range []string{`{"type":"other"}`, `[1,2]`, `{"type":"excalidraw","elements":"x"}`} {
		if _, err := Parse([]byte(in)); err == nil {
			t.Errorf("%s parsed", in)
		}
	}
	if _, err := Parse([]byte(`{"type":"excalidraw","elements":[` + strings.Repeat(`{"id":"x"},`, MaxElements) + `{"id":"y"}]}`)); err == nil {
		t.Error("too many elements parsed")
	}
}

func TestSanitize(t *testing.T) {
	sc, err := Parse([]byte(`{"type":"excalidraw","elements":[
		{"id":"l","type":"rectangle","link":"javascript:alert(1)"},
		{"id":"ok","type":"rectangle","link":"https://example.com/x"},
		{"id":"e","type":"embeddable","link":"https://evil.example"}],
		"files":{"f1":{"mimeType":"image/svg+xml","dataURL":"data:image/svg+xml;base64,PHN2Zz4="},
		         "f2":{"mimeType":"image/png","dataURL":"data:image/png;base64,iVBOR"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	notes := sc.Sanitize()
	if len(notes) != 3 {
		t.Fatalf("notes %v", notes)
	}
	l, _ := sc.Get("l")
	ok, _ := sc.Get("ok")
	e, _ := sc.Get("e")
	if l["link"] != nil || ok["link"] != "https://example.com/x" || e.Type() != "rectangle" || sc.Files["f1"] != nil || sc.Files["f2"] == nil {
		t.Fatalf("after: %v", sc.Elements)
	}
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "z", Type: "text", Text: new("x"), Link: new("file:///etc/passwd")}}}, now); err == nil {
		t.Fatal("a file: link was written")
	}
}

func TestIndicesAreExcalidraws(t *testing.T) {
	for in, want := range map[string]string{"": "a0", "a0": "a1", "a9": "aA", "az": "b00", "b0z": "b10", "a0V": "a1", "Zz": "a0"} {
		if got := keyAfter(in); got != want {
			t.Errorf("keyAfter(%q) = %q, want %q", in, got, want)
		}
	}
	sc := diagram(t)
	prev := ""
	for _, e := range sc.Elements {
		k := e.str("index")
		if k == "" || k <= prev {
			t.Fatalf("index %q after %q", k, prev)
		}
		prev = k
	}
}

// The agent changes one shape while the user, in the app, moves another:
// each keeps the other's change.
func TestAgentUpdateKeepsUsersEdit(t *testing.T) {
	dir := t.TempDir()
	if _, err := Update(dir, func(sc *Scene) error {
		_, err := sc.Apply(Ops{Add: []Shape{
			{ID: "api", Type: "rectangle", X: new(float64(0)), Y: new(float64(0)), Text: new("API")},
			{ID: "note", Type: "rectangle", X: new(float64(0)), Y: new(float64(300)), Text: new("a note")},
		}}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The app's copy, before the agent's change.
	app, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	// The agent renames api.
	if _, err := Update(dir, func(sc *Scene) error {
		_, err := sc.Apply(Ops{Update: []Shape{{ID: "api", Text: new("API v2")}}}, now)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// The user moves the note in the app (Excalidraw bumps its version),
	// and the app saves its whole copy: api in it is the old one.
	for _, e := range app.Elements {
		if e.ID() == "note" {
			e["x"], e["version"], e["versionNonce"] = 500.0, float64(e.Version()+3), float64(nonce())
		}
	}
	merged, err := Update(dir, func(sc *Scene) error {
		sc.Elements = Merge(sc.Elements, app.Elements)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := merged.Get("note"); n.num("x") != 500 {
		t.Error("the user's move was lost")
	}
	if l, _ := merged.Get("api-label"); l.str("text") != "API v2" {
		t.Errorf("the agent's rename was lost: %q", l.str("text"))
	}
}
