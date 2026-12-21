package broker

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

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
	// A Mermaid flowchart is drawn and laid out; read shows it in text.
	r = h.mustCall("backend", wire.MethodCanvasWrite, map[string]any{"mermaid": "flowchart LR\n web[Web] -->|HTTPS| gw[Gateway]\n subgraph be [Backend]\n gw --> svc[Orders]\n end"})
	if len(r["added"].([]any)) != 6 {
		t.Fatalf("mermaid write = %v", r)
	}
	got = h.mustCall("backend", wire.MethodCanvasRead, nil)
	for _, want := range []string{`frame be "Backend"`, `  rectangle gw "Gateway"`, `arrow web->gw web -> gw "HTTPS"`} {
		if !strings.Contains(got["text"].(string), want) {
			t.Errorf("read lacks %q:\n%s", want, got["text"])
		}
	}
	// Bad Mermaid says why, and changes nothing.
	before := got["version"]
	if _, err := h.call("backend", wire.MethodCanvasWrite, map[string]any{"mermaid": "sequenceDiagram\n a->>b: x"}); err == nil || !strings.Contains(err.Error(), "only flowcharts") {
		t.Fatalf("sequence diagram: %v", err)
	}
	// So does a field the tool doesn't have.
	if _, err := h.call("backend", wire.MethodCanvasWrite, map[string]any{"add": []any{map[string]any{"id": "x", "label": "X"}}}); err == nil || !strings.Contains(err.Error(), `unknown field "label"`) {
		t.Fatalf("label for text: %v", err)
	}
	if v := h.mustCall("backend", wire.MethodCanvasRead, nil)["version"]; v != before {
		t.Fatalf("a failed write changed the version: %v -> %v", before, v)
	}
	// Another agent's canvas is its own.
	other := h.mustCall("frontend", wire.MethodCanvasRead, map[string]any{"format": "json"})
	if other["shapes"] != nil {
		t.Fatalf("frontend sees %v", other["shapes"])
	}
}

func ptrTo[T any](v T) *T { return &v }

// Activity says what an agent's write did, in a sentence.
func TestCanvasDid(t *testing.T) {
	sc := canvas.New()
	res, err := sc.Apply(canvas.Ops{Mermaid: "flowchart LR\n a --> b"}, time.Unix(1, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := canvasDid(false, res, sc); got != "drew 2 shapes and 1 arrow on its canvas" {
		t.Errorf("drew: %q", got)
	}
	res, err = sc.Apply(canvas.Ops{Add: []canvas.Shape{{ID: "c"}}, Update: []canvas.Shape{{ID: "a", Fill: ptrTo("#a5d8ff")}}}, time.Unix(2, 0))
	if err != nil {
		t.Fatal(err)
	}
	if got := canvasDid(false, res, sc); got != "drew 1 shape and changed 1 shape on its canvas" {
		t.Errorf("drew and changed: %q", got)
	}
	res, _ = sc.Apply(canvas.Ops{Add: []canvas.Shape{{ID: "d"}, {ID: "cd", From: ptrTo("c"), To: ptrTo("d")}}, Delete: []string{"b"}}, time.Unix(3, 0))
	if got := canvasDid(false, res, sc); got != "drew 1 shape and 1 arrow, and erased 1 shape on its canvas" {
		t.Errorf("three parts: %q", got)
	}
	res, _ = sc.Apply(canvas.Ops{Clear: true}, time.Unix(4, 0))
	if got := canvasDid(true, res, sc); got != "cleared its canvas" {
		t.Errorf("cleared: %q", got)
	}
}
