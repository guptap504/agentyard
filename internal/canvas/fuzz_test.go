package canvas

import (
	"encoding/json"
	"math"
	"math/rand/v2"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"
)

// use is all that's done with a scene from the agent's file.
func use(t *testing.T, s *Scene) {
	s.Sanitize()
	s.Describe()
	Merge(s.Elements, s.Elements)
	for _, e := range s.Elements {
		if l, _ := e["link"].(string); l != "" && !safeLink(l) {
			t.Errorf("a link kept: %q", l)
		}
	}
	if _, err := s.Marshal(); err != nil {
		t.Errorf("can't be written: %v", err)
	}
}

// FuzzScene: the agent's canvas file, then a change of its own to it.
func FuzzScene(f *testing.F) {
	f.Add([]byte(`{"type":"excalidraw","elements":[{"id":"a","type":"rectangle","x":1,"y":2,"width":1e308,"height":-1e308,"boundElements":[{"id":"b"}],"link":"javascript:1"},{"id":"b","type":"arrow","points":[[0,0],[1]],"startBinding":{"elementId":"a"}}]}`), []byte(`{"update":[{"id":"a","x":5}],"add":[{"id":"c","type":"arrow","from":"a","to":"b"}],"delete":["b"]}`))
	f.Add([]byte(`{"type":"excalidraw","elements":[{"id":"t","type":"text","containerId":"t","frameId":"t","text":3}],"files":{"x":{"dataURL":4}}}`), []byte(`{"mermaid":"graph TD\n a-->b","update":[{"id":"t","text":"x"}]}`))
	f.Fuzz(func(t *testing.T, scene, ops []byte) {
		s, err := Parse(scene)
		if err != nil {
			s = New()
		}
		use(t, s)
		var o Ops
		if json.Unmarshal(ops, &o) != nil {
			return
		}
		if _, err := s.Apply(o, time.Unix(1, 0)); err == nil {
			use(t, s)
		}
	})
}

func FuzzMermaid(f *testing.F) {
	for _, s := range []string{"graph TD\nA[a]-->|x|B{b}\nsubgraph s [t]\ndirection LR\nC((c))-.->D\nend\nA-->s\nstyle A fill:#f00", "flowchart LR; a & b --> c & d", "graph\na==text==>b\n%% c\nclassDef x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		s := New()
		if _, err := s.Apply(Ops{Mermaid: src}, time.Unix(1, 0)); err != nil {
			return
		}
		for _, e := range s.Elements {
			if x := e.num("x"); math.IsNaN(x) || math.IsInf(x, 0) {
				t.Errorf("%s is at %v", e.ID(), x)
			}
		}
		use(t, s)
	})
}

// Laying a drawing out takes neither the daemon's memory nor a core for long,
// whatever the agent asks it to draw.
func TestSlowDrawings(t *testing.T) {
	arrow := func(from, to int) Shape {
		return Shape{Type: "arrow", From: ptr("n" + strconv.Itoa(from)), To: ptr("n" + strconv.Itoa(to))}
	}
	for what, link := range map[string]func(i int) (int, int){
		"a star":     func(i int) (int, int) { return 0, i % 2400 },
		"long edges": func(i int) (int, int) { return i * 7 % 100, i % 2400 },
		"loops":      func(i int) (int, int) { return i % 2400, (i*7 + 3) % 2400 },
	} {
		var ops Ops
		for i := range 2400 {
			ops.Add = append(ops.Add, Shape{ID: "n" + strconv.Itoa(i)})
			if i > 0 && what != "a star" {
				ops.Add = append(ops.Add, arrow(i-1, i))
			}
		}
		for i := 1; len(ops.Add) < MaxElements; i++ {
			if a, b := link(i); a != b {
				ops.Add = append(ops.Add, arrow(a, b))
			}
		}
		start := time.Now()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		if _, err := New().Apply(ops, time.Now()); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		runtime.ReadMemStats(&after)
		mb := (after.TotalAlloc - before.TotalAlloc) >> 20
		t.Logf("%s: %v, %d MB", what, time.Since(start), mb)
		if d := time.Since(start); d > time.Minute || mb > 400 {
			t.Errorf("%s took %v and %d MB", what, d, mb)
		}
		ops.Add = append(ops.Add, Shape{ID: "more"})
		if _, err := New().Apply(ops, time.Now()); err == nil {
			t.Errorf("%s: laid out more shapes than a canvas may have", what)
		}
	}
}

func TestCrossed(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for range 300 {
		ps := make([][2]int, r.IntN(30))
		for i := range ps {
			ps[i] = [2]int{r.IntN(8), r.IntN(8)}
		}
		want := 0
		for i := range ps {
			for j := range i {
				if (ps[i][0]-ps[j][0])*(ps[i][1]-ps[j][1]) < 0 {
					want++
				}
			}
		}
		if got := crossed(slices.Clone(ps), 8); got != want {
			t.Fatalf("%v: %d, want %d", ps, got, want)
		}
	}
}

// A link that isn't text is no link.
func TestLinkOfAnotherType(t *testing.T) {
	s := New()
	s.Elements = []Element{{"id": "a", "type": "rectangle", "link": []any{"javascript:alert(1)"}}}
	if s.Sanitize(); s.Elements[0]["link"] != nil {
		t.Errorf("kept %v", s.Elements[0]["link"])
	}
}

// One element that Excalidraw can't draw, or that is so far away that the
// view shows nothing, isn't let near the rest.
func TestSanitizeMalformed(t *testing.T) {
	s, err := Parse([]byte(`{"type":"excalidraw","elements":[
		{"id":"bent","type":"arrow","x":0,"y":0,"points":[[0,0],["x"]]},
		{"id":"bound","type":"arrow","x":0,"y":0,"points":[[0,0],[1,1]],"startBinding":{"elementId":"a","focus":"x"}},
		{"id":"huge","type":"rectangle","x":-1e300,"y":0,"width":1e300,"height":1},
		{"id":"words","type":"rectangle","x":"1","y":0},
		{"id":"drawn","type":"freedraw","x":0,"y":0,"points":[[0,0],[1.5,2]],"pressures":[0.5]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Apply(Ops{Mermaid: "graph TD\n a[A]-->b[B]"}, time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	n := len(s.Elements)
	notes := s.Sanitize()
	if len(notes) != 4 || len(s.Elements) != n-4 || slices.ContainsFunc(s.Elements, func(e Element) bool { return slices.Contains([]string{"bent", "bound", "huge", "words"}, e.ID()) }) {
		t.Errorf("%d of %d left; %q", len(s.Elements), n, notes)
	}
}
