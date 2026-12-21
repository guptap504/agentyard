package broker

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/wire"
)

// An agent draws on its own canvas, a file in its state dir, and reads
// back what's there, the app's changes included.
func TestCanvasTools(t *testing.T) {
	h := newHarness(t)
	h.up("backend")
	r := h.mustCall("backend", wire.MethodCanvasWrite, map[string]any{"add": []map[string]any{
		{"id": "api", "type": "rectangle", "x": 0, "y": 0, "text": "API"},
		{"id": "db", "type": "ellipse", "x": 300, "y": 0, "text": "DB"},
		{"id": "a1", "type": "arrow", "from": "api", "to": "db"},
	}})
	if r["version"] == nil || len(r["added"].([]any)) != 3 {
		t.Fatalf("write = %v", r)
	}
	dir := filepath.Join(h.dir, "state", "backend")
	// The app changes it meanwhile (it writes the file under the same lock).
	if _, err := canvas.Update(dir, func(s *canvas.Scene) error {
		_, err := s.Apply(canvas.Ops{Add: []canvas.Shape{{ID: "note", Type: "text", Text: ptrTo("from the user")}}}, h.clk.Now())
		return err
	}); err != nil {
		t.Fatal(err)
	}
	got := h.mustCall("backend", wire.MethodCanvasRead, map[string]any{})
	text, _ := got["text"].(string)
	for _, want := range []string{`rectangle api "API"`, `arrow a1 api -> db`, `text note "from the user"`} {
		if !strings.Contains(text, want) {
			t.Errorf("read lacks %q:\n%s", want, text)
		}
	}
	// A bad write changes nothing and says why.
	if _, err := h.call("backend", wire.MethodCanvasWrite, map[string]any{"add": []map[string]any{{"id": "api", "type": "rectangle"}}}); err == nil ||
		!strings.Contains(err.Error(), "already an element") {
		t.Fatalf("duplicate id: %v", err)
	}
	// Another agent's canvas is its own.
	other := h.mustCall("frontend", wire.MethodCanvasRead, map[string]any{"format": "json"})
	if other["shapes"] != nil {
		t.Fatalf("frontend sees %v", other["shapes"])
	}
}

func ptrTo[T any](v T) *T { return &v }
