package canvas

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Shapes is the scene in the compact form, in z-order (back first):
// labels are folded into their shapes, deleted elements left out.
func (s *Scene) Shapes() []Shape {
	var out []Shape
	for _, e := range s.Live() {
		if e.Type() == "text" && e.str("containerId") != "" {
			if _, ok := s.Get(e.str("containerId")); ok {
				continue // a label: it's its container's text
			}
		}
		out = append(out, shapeOf(s, e))
	}
	return out
}

func shapeOf(s *Scene, e Element) Shape {
	sh := Shape{ID: e.ID(), Type: e.Type(), X: ptr(round(e.num("x"))), Y: ptr(round(e.num("y")))}
	if e.Type() != "arrow" && e.Type() != "line" {
		sh.W, sh.H = ptr(round(e.num("width"))), ptr(round(e.num("height")))
	}
	switch e.Type() {
	case "text":
		sh.Text = ptr(e.str("text"))
		sh.W, sh.H = nil, nil
	case "frame", "magicframe":
		if n := e.str("name"); n != "" {
			sh.Text = ptr(n)
		}
	default:
		if l := labelOf(s, e); l != "" {
			sh.Text = ptr(l)
		}
	}
	if b, _ := e["startBinding"].(map[string]any); b != nil {
		sh.From = ptr(fmt.Sprint(b["elementId"]))
	}
	if b, _ := e["endBinding"].(map[string]any); b != nil {
		sh.To = ptr(fmt.Sprint(b["elementId"]))
	}
	if (e.Type() == "arrow" || e.Type() == "line") && (sh.From == nil || sh.To == nil) {
		for _, p := range points(e) {
			sh.Points = append(sh.Points, [2]float64{round(p[0]), round(p[1])})
		}
	}
	if c := e.str("backgroundColor"); c != "" && c != "transparent" {
		sh.Fill = ptr(c)
	}
	if c := e.str("strokeColor"); c != "" && c != "#1e1e1e" {
		sh.Stroke = ptr(c)
	}
	if st := e.str("strokeStyle"); st != "" && st != "solid" {
		sh.Style = ptr(st)
	}
	if f := e.str("frameId"); f != "" {
		sh.Frame = ptr(f)
	}
	if l := e.str("link"); l != "" {
		sh.Link = ptr(l)
	}
	return sh
}

// labelOf is the text bound to container e ("" if none).
func labelOf(s *Scene, e Element) string {
	for _, o := range s.Live() {
		if o.Type() == "text" && o.str("containerId") == e.ID() {
			return o.str("text")
		}
	}
	return ""
}

func bounds(els []Element) (minX, minY, maxX, maxY float64, ok bool) {
	minX, minY, maxX, maxY = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, e := range els {
		x, y := e.num("x"), e.num("y")
		w, h := e.num("width"), e.num("height")
		if e.Type() == "arrow" || e.Type() == "line" || e.Type() == "freedraw" {
			for _, p := range points(e) {
				minX, minY, maxX, maxY = min(minX, x+p[0]), min(minY, y+p[1]), max(maxX, x+p[0]), max(maxY, y+p[1])
			}
			continue
		}
		minX, minY, maxX, maxY = min(minX, x), min(minY, y), max(maxX, x+w), max(maxY, y+h)
	}
	if math.IsInf(minX, 1) {
		return 0, 0, 0, 0, false
	}
	return minX, minY, maxX, maxY, true
}

// Describe is the scene as lines of text, for a model to read: one line a
// shape, with its id, label, place and links.
//
//	canvas version 41: 4 shapes in (0,0)-(620,300)
//	rectangle api "API server" at (100,80) 180x70 fill #a5d8ff
//	arrow a1 api -> db "SQL"
func (s *Scene) Describe() string {
	shapes := s.Shapes()
	var b strings.Builder
	if len(shapes) == 0 {
		fmt.Fprintf(&b, "canvas version %d: empty\n", s.SceneVersion())
		return b.String()
	}
	minX, minY, maxX, maxY, _ := bounds(s.Live())
	fmt.Fprintf(&b, "canvas version %d: %d shapes in (%s,%s)-(%s,%s)\n", s.SceneVersion(), len(shapes),
		num(minX), num(minY), num(maxX), num(maxY))
	for _, sh := range shapes {
		b.WriteString(sh.Type + " " + sh.ID)
		if sh.Text != nil {
			b.WriteString(" " + strconv.Quote(*sh.Text))
		}
		if sh.From != nil && sh.To != nil {
			fmt.Fprintf(&b, " %s -> %s", *sh.From, *sh.To)
		} else {
			fmt.Fprintf(&b, " at (%s,%s)", num(*sh.X), num(*sh.Y))
			if sh.W != nil {
				fmt.Fprintf(&b, " %sx%s", num(*sh.W), num(*sh.H))
			}
			if len(sh.Points) > 0 {
				ps := make([]string, len(sh.Points))
				for i, p := range sh.Points {
					ps[i] = "(" + num(p[0]) + "," + num(p[1]) + ")"
				}
				b.WriteString(" points " + strings.Join(ps, " "))
			}
		}
		for _, kv := range [][2]*string{{ptr("fill"), sh.Fill}, {ptr("stroke"), sh.Stroke}, {ptr("style"), sh.Style}, {ptr("in frame"), sh.Frame}, {ptr("link"), sh.Link}} {
			if kv[1] != nil {
				b.WriteString(" " + *kv[0] + " " + *kv[1])
			}
		}
		switch sh.Type {
		case "freedraw":
			b.WriteString(" (a freehand stroke)")
		case "image":
			b.WriteString(" (an image)")
		case "embeddable", "iframe":
			b.WriteString(" (an embedded page: the app doesn't load it)")
		}
		b.WriteString("\n")
	}
	return b.String()
}

func round(f float64) float64 { return math.Round(f) }

func num(f float64) string { return strconv.FormatFloat(math.Round(f), 'f', -1, 64) }

// Sanitize makes a scene the guest wrote safe to show: it drops links
// that aren't http(s), embedded pages (they'd load whatever the agent
// names), and image files that aren't plain raster data URLs. It returns
// what it dropped, for a note.
func (s *Scene) Sanitize() []string {
	var notes []string
	for _, e := range s.Elements {
		if l := e.str("link"); l != "" && !safeLink(l) {
			e["link"] = nil
			notes = append(notes, "a link on "+e.ID())
		}
		if t := e.Type(); (t == "embeddable" || t == "iframe") && !e.Deleted() {
			e["type"], e["link"] = "rectangle", nil
			delete(e, "customData")
			notes = append(notes, "the embedded page "+e.ID())
		}
	}
	for id, f := range s.Files {
		m, _ := f.(map[string]any)
		mime, _ := m["mimeType"].(string)
		data, _ := m["dataURL"].(string)
		ok := false
		for _, t := range []string{"image/png", "image/jpeg", "image/webp", "image/gif"} {
			if mime == t && strings.HasPrefix(data, "data:"+t+";base64,") {
				ok = true
			}
		}
		if !ok {
			delete(s.Files, id)
			notes = append(notes, "the file "+id)
		}
	}
	return notes
}
