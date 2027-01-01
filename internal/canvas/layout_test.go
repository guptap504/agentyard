package canvas

import (
	"fmt"
	"strings"
	"testing"
)

type box struct {
	id         string
	x, y, w, h float64
}

// boxes are the scene's shapes that take room: not arrows, labels or
// frames.
func boxes(sc *Scene) []box {
	var out []box
	for _, e := range sc.Live() {
		switch e.Type() {
		case "arrow", "line", "frame":
			continue
		}
		if e.str("containerId") != "" {
			continue
		}
		out = append(out, box{e.ID(), e.num("x"), e.num("y"), e.num("width"), e.num("height")})
	}
	return out
}

func noOverlaps(t *testing.T, sc *Scene, gap float64) {
	t.Helper()
	bs := boxes(sc)
	for i, a := range bs {
		for _, b := range bs[i+1:] {
			if a.x < b.x+b.w+gap && b.x < a.x+a.w+gap && a.y < b.y+b.h+gap && b.y < a.y+a.h+gap {
				t.Errorf("%s (%v,%v %vx%v) and %s (%v,%v %vx%v) overlap", a.id, a.x, a.y, a.w, a.h, b.id, b.x, b.y, b.w, b.h)
			}
		}
	}
}

func get(t *testing.T, sc *Scene, id string) Element {
	t.Helper()
	e, ok := sc.Get(id)
	if !ok {
		t.Fatalf("no %s", id)
	}
	return e
}

// architecture is a typical diagram a model would draw: no coordinates,
// a frame for the backend, a cycle, a fan-out and a lone note.
func architecture() Ops {
	sh := func(id, typ, text string) Shape { return Shape{ID: id, Type: typ, Text: new(text)} }
	in := func(sh Shape, f string) Shape { sh.Frame = new(f); return sh }
	arrow := func(a, b, text string) Shape {
		sh := Shape{ID: a + "-" + b, Type: "arrow", From: new(a), To: new(b)}
		if text != "" {
			sh.Text = new(text)
		}
		return sh
	}
	return Ops{Add: []Shape{
		// Out of order on purpose: arrows first, members before their frame.
		arrow("user", "web", "HTTPS"),
		arrow("web", "api", "REST"),
		arrow("api", "db", "SQL"),
		arrow("api", "queue", ""),
		arrow("queue", "worker", ""),
		arrow("worker", "db", ""),
		arrow("worker", "api", "callbacks"), // a cycle
		arrow("api", "cache", ""),
		sh("user", "ellipse", "User"),
		sh("web", "rectangle", "Web app\n(React)"),
		in(sh("api", "rectangle", "API server"), "backend"),
		in(sh("queue", "rectangle", "Queue"), "backend"),
		in(sh("worker", "rectangle", "Worker"), "backend"),
		in(sh("cache", "diamond", "Cache"), "backend"),
		sh("db", "ellipse", "Postgres"),
		sh("backend", "frame", "Backend"),
		sh("note", "text", "Drawn by an agent"),
	}}
}

func TestLayoutPlacesADiagram(t *testing.T) {
	for _, dir := range []string{"down", "right", "up", "left"} {
		t.Run(dir, func(t *testing.T) {
			ops := architecture()
			ops.Direction = dir
			sc := New()
			if _, err := sc.Apply(ops, now); err != nil {
				t.Fatal(err)
			}
			noOverlaps(t, sc, 20)
			// An empty canvas's diagram starts at the origin.
			if minX, minY, _, _, _ := bounds(sc.Live()); minX != 0 || minY != 0 {
				t.Errorf("the diagram starts at (%v,%v)", minX, minY)
			}
			// The flow goes the way it was asked: user before web before api.
			c := func(id string) (float64, float64) {
				e := get(t, sc, id)
				return e.num("x") + e.num("width")/2, e.num("y") + e.num("height")/2
			}
			ux, uy := c("user")
			wx, wy := c("web")
			ax, ay := c("api")
			ok := map[string]bool{
				"down": uy < wy && wy < ay, "up": uy > wy && wy > ay,
				"right": ux < wx && wx < ax, "left": ux > wx && wx > ax,
			}[dir]
			if !ok {
				t.Errorf("user (%v,%v), web (%v,%v), api (%v,%v) don't go %s", ux, uy, wx, wy, ax, ay, dir)
			}
			// The frame holds its shapes, with room around them, and
			// nothing else.
			f := get(t, sc, "backend")
			for _, b := range boxes(sc) {
				inside := b.x >= f.num("x")+framePad-1 && b.y >= f.num("y")+framePad-1 &&
					b.x+b.w <= f.num("x")+f.num("width")-framePad+1 && b.y+b.h <= f.num("y")+f.num("height")-framePad+1
				touches := b.x < f.num("x")+f.num("width") && f.num("x") < b.x+b.w && b.y < f.num("y")+f.num("height") && f.num("y") < b.y+b.h
				member := map[string]bool{"api": true, "queue": true, "worker": true, "cache": true}[b.id]
				if member && !inside {
					t.Errorf("%s isn't inside its frame", b.id)
				}
				if !member && touches {
					t.Errorf("%s is on the frame it isn't in", b.id)
				}
				if e := get(t, sc, b.id); member && e.str("frameId") != "backend" {
					t.Errorf("%s has frameId %q", b.id, e.str("frameId"))
				}
			}
			// Arrows are bound at both ends, so they follow a drag.
			a := get(t, sc, "api-db")
			if sb, _ := a["startBinding"].(map[string]any); sb["elementId"] != "api" {
				t.Errorf("api-db starts at %v", a["startBinding"])
			}
			if !strings.Contains(fmt.Sprint(get(t, sc, "db")["boundElements"]), "api-db") {
				t.Error("db doesn't know its arrow")
			}
		})
	}
}

func TestLayoutIsStable(t *testing.T) {
	place := func() string {
		sc := New()
		if _, err := sc.Apply(architecture(), now); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(boxes(sc))
	}
	first := place()
	for range 5 {
		if got := place(); got != first {
			t.Fatalf("a second layout differs:\n%s\n%s", first, got)
		}
	}
}

func TestLayoutBiggerGraphs(t *testing.T) {
	// A tree, a wide fan-in, and a grid of unconnected shapes: none
	// overlap.
	for name, ops := range map[string]Ops{
		"tree": func() Ops {
			var o Ops
			for i := 1; i < 31; i++ {
				o.Add = append(o.Add, Shape{ID: fmt.Sprint("n", i), Type: "rectangle", Text: new(fmt.Sprint("node ", i))})
				if i > 1 {
					o.Add = append(o.Add, Shape{Type: "arrow", From: new(fmt.Sprint("n", i/2)), To: new(fmt.Sprint("n", i))})
				}
			}
			return o
		}(),
		"fan-in": func() Ops {
			o := Ops{Add: []Shape{{ID: "hub", Type: "ellipse", Text: new("hub")}}}
			for i := range 12 {
				id := fmt.Sprint("svc", i)
				o.Add = append(o.Add, Shape{ID: id, Type: "rectangle", Text: new("service " + id)}, Shape{Type: "arrow", From: new(id), To: new("hub")})
			}
			return o
		}(),
		"unconnected": func() Ops {
			var o Ops
			for i := range 10 {
				o.Add = append(o.Add, Shape{ID: fmt.Sprint("t", i), Type: "rectangle", Text: new(strings.Repeat("x", i*3+1))})
			}
			return o
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			sc := New()
			if _, err := sc.Apply(ops, now); err != nil {
				t.Fatal(err)
			}
			noOverlaps(t, sc, 20)
		})
	}
}

func TestLayoutAddsUnderOrBeside(t *testing.T) {
	sc := diagram(t) // api and db at y=80, placed by the caller
	// A new connected pair goes under what's there.
	if _, err := sc.Apply(Ops{Add: []Shape{
		{ID: "x", Type: "rectangle", Text: new("X")},
		{ID: "y", Type: "rectangle", Text: new("Y")},
		{Type: "arrow", From: new("x"), To: new("y")},
	}}, now); err != nil {
		t.Fatal(err)
	}
	if x := get(t, sc, "x"); x.num("y") < 160+blockGap-1 {
		t.Errorf("x is at y=%v, not under the diagram", x.num("y"))
	}
	// One joined only to a shape that's there goes beside it.
	if _, err := sc.Apply(Ops{Add: []Shape{
		{ID: "cache", Type: "rectangle", Text: new("Cache")},
		{Type: "arrow", From: new("api"), To: new("cache")},
	}}, now); err != nil {
		t.Fatal(err)
	}
	api, cache := get(t, sc, "api"), get(t, sc, "cache")
	dx := cache.num("x") - api.num("x")
	dy := cache.num("y") - api.num("y")
	if dx*dx+dy*dy > 400*400 {
		t.Errorf("cache is at (%v,%v), far from api (%v,%v)", cache.num("x"), cache.num("y"), api.num("x"), api.num("y"))
	}
	noOverlaps(t, sc, 20)
	// New shapes for a frame that's there go inside it, which grows.
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "f", Type: "frame", X: new(float64(0)), Y: new(float64(600)), W: new(float64(200)), H: new(float64(100)), Text: new("Box")}}}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := sc.Apply(Ops{Add: []Shape{
		{ID: "p", Type: "rectangle", Text: new("P"), Frame: new("f")},
		{ID: "q", Type: "rectangle", Text: new("Q"), Frame: new("f")},
		{Type: "arrow", From: new("p"), To: new("q")},
	}}, now); err != nil {
		t.Fatal(err)
	}
	fr, q := get(t, sc, "f"), get(t, sc, "q")
	if q.num("y")+q.num("height") > fr.num("y")+fr.num("height") || q.num("y") < fr.num("y") {
		t.Errorf("q (y %v, h %v) isn't inside frame f (y %v, h %v)", q.num("y"), q.num("height"), fr.num("y"), fr.num("height"))
	}
	noOverlaps(t, sc, 20)
}

func TestWriteChecksShapes(t *testing.T) {
	for _, sh := range []Shape{
		{ID: strings.Repeat("x", MaxIDLen+1), Type: "rectangle"},
		{ID: "a\x00b", Type: "rectangle"},
		{ID: "c", Type: "rectangle", Fill: new("url(javascript:x)")},
		{ID: "d", Type: "rectangle", Link: new("javascript:alert(1)")},
		{ID: "e", Type: "rectangle", W: new(float64(-5))},
		{ID: "g", Type: "arrow", Head: new("sideways"), Points: [][2]float64{{0, 0}, {1, 1}}},
		{ID: "h", Type: "text", Text: new(strings.Repeat("y", MaxText+1))},
	} {
		if _, err := New().Apply(Ops{Add: []Shape{sh}}, now); err == nil {
			t.Errorf("%.30q went through", sh.ID)
		}
	}
	if _, err := New().Apply(Ops{Add: []Shape{{ID: "m", Type: "rectangle", Link: new("mailto:me@example.com")}}}, now); err != nil {
		t.Errorf("a mailto link: %v", err)
	}
	// Frames don't nest.
	sc := New()
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "f1", Type: "frame"}, {ID: "f2", Type: "frame", Frame: new("f1")}}}, now); err == nil {
		t.Error("a frame went in a frame")
	}
}

func TestHeads(t *testing.T) {
	sc := New()
	if _, err := sc.Apply(Ops{Add: []Shape{
		{ID: "a", Type: "rectangle", X: new(float64(0)), Y: new(float64(0))},
		{ID: "b", Type: "rectangle", X: new(float64(300)), Y: new(float64(0))},
		{ID: "ab", Type: "arrow", From: new("a"), To: new("b"), Head: new("none")},
		{ID: "ba", Type: "arrow", From: new("b"), To: new("a"), Head: new("both")},
	}}, now); err != nil {
		t.Fatal(err)
	}
	if e := get(t, sc, "ab"); e["endArrowhead"] != nil || e["startArrowhead"] != nil {
		t.Errorf("ab heads %v %v", e["startArrowhead"], e["endArrowhead"])
	}
	d := sc.Describe()
	if !strings.Contains(d, "arrow ab a -> b head none") || !strings.Contains(d, "arrow ba b -> a head both") {
		t.Errorf("describe:\n%s", d)
	}
}

// A shape added without a type is a box, or an arrow if it joins two.
func TestDefaultTypes(t *testing.T) {
	sc := New()
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "a", Text: new("A")}, {ID: "b", Text: new("B")}, {ID: "ab", From: new("a"), To: new("b")}}}, now); err != nil {
		t.Fatal(err)
	}
	if get(t, sc, "a")["type"] != "rectangle" || get(t, sc, "ab")["type"] != "arrow" {
		t.Errorf("types %v %v", get(t, sc, "a")["type"], get(t, sc, "ab")["type"])
	}
	if _, err := sc.Apply(Ops{Add: []Shape{{ID: "q", Type: "star"}}}, now); err == nil {
		t.Error("a star went in")
	}
}
