package canvas

import (
	"strings"
	"testing"
)

func shapeByID(m *Mermaid, id string) *Shape {
	for i := range m.Shapes {
		if m.Shapes[i].ID == id {
			return &m.Shapes[i]
		}
	}
	return nil
}

func TestMermaidFlowchart(t *testing.T) {
	src := `---
title: ignored
---
%%{init: {"theme": "dark"}}%%
flowchart LR
    user((User)) -->|HTTPS| web[Web app<br/>React]
    web -- REST --> api
    subgraph backend [Backend services]
        direction TB
        api[API server] --> db[(Postgres)]
        api -.-> q>Queue] & cache{{Cache}}
        subgraph inner
            worker[Worker]
        end
    end
    q ==> worker
    worker --- db
    api <--> ext{"External: auth"}
    cache ~~~ db
    style api fill:#a5d8ff,stroke:#1971c2
    classDef hot fill:#f00
    class api hot
    web:::hot --> lone
`
	m, err := ParseMermaid(src)
	if err != nil {
		t.Fatal(err)
	}
	if m.Direction != "right" {
		t.Errorf("direction %q", m.Direction)
	}
	for id, want := range map[string]struct{ typ, text, frame string }{
		"user":    {"ellipse", "User", ""},
		"web":     {"rectangle", "Web app\nReact", ""},
		"api":     {"rectangle", "API server", "backend"},
		"db":      {"rectangle", "Postgres", "backend"},
		"q":       {"rectangle", "Queue", "backend"},
		"cache":   {"diamond", "Cache", "backend"},
		"worker":  {"rectangle", "Worker", "backend"}, // nested: in the outer frame
		"ext":     {"diamond", "External: auth", ""},
		"lone":    {"rectangle", "lone", ""},
		"backend": {"frame", "Backend services", ""},
	} {
		sh := shapeByID(m, id)
		if sh == nil {
			t.Errorf("no %s", id)
			continue
		}
		if sh.Type != want.typ || val(sh.Text, "") != want.text || val(sh.Frame, "") != want.frame {
			t.Errorf("%s = %s %q in %q, want %s %q in %q", id, sh.Type, val(sh.Text, ""), val(sh.Frame, ""), want.typ, want.text, want.frame)
		}
	}
	if b := shapeByID(m, "backend"); b.dir != "down" {
		t.Errorf("backend's direction %q", b.dir)
	}
	if a := shapeByID(m, "api"); val(a.Fill, "") != "#a5d8ff" || val(a.Stroke, "") != "#1971c2" {
		t.Errorf("api's style: %v %v", a.Fill, a.Stroke)
	}
	for id, want := range map[string]struct{ text, head, style string }{
		"user->web":   {"HTTPS", "", ""},
		"web->api":    {"REST", "", ""},
		"api->db":     {"", "", ""},
		"api->q":      {"", "", "dotted"},
		"api->cache":  {"", "", "dotted"},
		"q->worker":   {"", "", ""},
		"worker->db":  {"", "none", ""},
		"api->ext":    {"", "both", ""},
		"web->lone":   {"", "", ""},
		"cache->db":   {"-", "", ""}, // ~~~ draws nothing
		"web->user":   {"-", "", ""},
		"api->worker": {"-", "", ""},
	} {
		sh := shapeByID(m, id)
		if want.text == "-" {
			if sh != nil {
				t.Errorf("%s is drawn", id)
			}
			continue
		}
		if sh == nil {
			t.Errorf("no arrow %s", id)
			continue
		}
		if sh.Type != "arrow" || val(sh.Text, "") != want.text || val(sh.Head, "") != want.head || val(sh.Style, "") != want.style {
			t.Errorf("%s = %s %q head %q style %q", id, sh.Type, val(sh.Text, ""), val(sh.Head, ""), val(sh.Style, ""))
		}
	}
	notes := strings.Join(m.Notes, "; ")
	for _, want := range []string{"inner is drawn as part of backend", "classDef", "class"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes lack %q: %s", want, notes)
		}
	}
}

func TestMermaidDrawsAndLaysOut(t *testing.T) {
	sc := New()
	r, err := sc.Apply(Ops{Mermaid: "graph TD\n  a[Client] --> b[Gateway]\n  b --> c[Orders] & d[Users]\n  subgraph data [Data]\n    e[(DB)]\n  end\n  c --> e\n  d --> e"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Added) != 11 {
		t.Errorf("added %v", r.Added)
	}
	noOverlaps(t, sc, 20)
	if get(t, sc, "a").num("y") >= get(t, sc, "b").num("y") || get(t, sc, "b").num("y") >= get(t, sc, "e").num("y") {
		t.Error("graph TD doesn't go down")
	}
	d := sc.Describe()
	for _, want := range []string{`frame data "Data"`, `  rectangle e "DB"`, `arrow b->c b -> c`} {
		if !strings.Contains(d, want) {
			t.Errorf("describe lacks %q:\n%s", want, d)
		}
	}
	// The same diagram again clashes; with clear it's drawn again.
	if _, err := sc.Apply(Ops{Mermaid: "graph TD\n a --> b"}, now); err == nil || !strings.Contains(err.Error(), "already") {
		t.Errorf("drawn twice: %v", err)
	}
	if _, err := sc.Apply(Ops{Clear: true, Mermaid: "graph TD\n a --> b"}, now); err != nil {
		t.Errorf("clear and draw again: %v", err)
	}
}

func TestMermaidRefuses(t *testing.T) {
	for src, want := range map[string]string{
		"sequenceDiagram\n A->>B: hi":     "only flowcharts",
		"":                                "empty",
		"graph XY\n a-->b":                "unknown direction",
		"graph TD\n subgraph s\n a":       "no end",
		"graph TD\n end":                  "end without",
		"graph TD\n a --> ":               "nothing after",
		"graph TD\n a@{ shape: rect }":    "new shape syntax",
		"graph TD\n a ??? b":              "can't read",
		strings.Repeat("x", MaxMermaid+1): "longer than",
	} {
		_, err := ParseMermaid(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.30q: %v, want %q", src, err, want)
		}
	}
}
