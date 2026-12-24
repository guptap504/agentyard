package canvas

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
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
	if e.Type() == "arrow" {
		st, en := e.str("startArrowhead") != "", e.str("endArrowhead") != ""
		switch {
		case st && en:
			sh.Head = ptr("both")
		case st:
			sh.Head = ptr("start")
		case !en:
			sh.Head = ptr("none")
		}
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

// bounds is the box around els. One too far away to be shown doesn't count:
// what's drawn next to it would be as far.
func bounds(els []Element) (minX, minY, maxX, maxY float64, ok bool) {
	minX, minY, maxX, maxY = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, e := range els {
		x, y := e.num("x"), e.num("y")
		w, h := e.num("width"), e.num("height")
		if max(math.Abs(x), math.Abs(y), math.Abs(w), math.Abs(h)) > farthest {
			continue
		}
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

// Describe is the scene as lines of text, for a model to read: one line
// a shape, with its id, label, place and size; a frame's shapes indented
// under it; then the arrows, as from -> to.
//
//	canvas version 41: 3 shapes, 1 arrow, in (0,0)-(620,300)
//	frame be "Backend" at (300,0) 320x300
//	  rectangle api "API server" at (340,40) 180x80 fill #a5d8ff
//	rectangle web "Web app" at (0,40) 160x80
//	arrow web->api web -> api "HTTPS"
func (s *Scene) Describe() string {
	shapes := s.Shapes()
	var b strings.Builder
	if len(shapes) == 0 {
		fmt.Fprintf(&b, "canvas version %d: empty\n", s.SceneVersion())
		return b.String()
	}
	var frames, loose, lines []Shape
	in := map[string][]Shape{}
	isFrame := map[string]bool{}
	for _, sh := range shapes {
		if sh.Type == "frame" || sh.Type == "magicframe" {
			isFrame[sh.ID] = true
		}
	}
	for _, sh := range shapes {
		switch {
		case sh.Type == "arrow" || sh.Type == "line":
			lines = append(lines, sh)
		case isFrame[sh.ID]:
			frames = append(frames, sh)
		case sh.Frame != nil && isFrame[*sh.Frame]:
			in[*sh.Frame] = append(in[*sh.Frame], sh)
		default:
			loose = append(loose, sh)
		}
	}
	minX, minY, maxX, maxY, _ := bounds(s.Live())
	fmt.Fprintf(&b, "canvas version %d: %s, %s, in (%s,%s)-(%s,%s)\n", s.SceneVersion(),
		count(len(shapes)-len(lines), "shape"), count(len(lines), "arrow"), num(minX), num(minY), num(maxX), num(maxY))
	for _, f := range frames {
		describeLine(&b, f, "", true)
		for _, sh := range in[f.ID] {
			describeLine(&b, sh, "  ", false)
		}
	}
	for _, sh := range loose {
		describeLine(&b, sh, "", true)
	}
	for _, sh := range lines {
		describeLine(&b, sh, "", true)
	}
	return b.String()
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// describeLine is one shape's line; frame says whether to name its frame
// (not when it's indented under it).
func describeLine(b *strings.Builder, sh Shape, indent string, frame bool) {
	b.WriteString(indent + sh.Type + " " + sh.ID)
	if sh.From != nil && sh.To != nil {
		fmt.Fprintf(b, " %s -> %s", *sh.From, *sh.To)
		if sh.Text != nil {
			b.WriteString(" " + strconv.Quote(*sh.Text))
		}
	} else {
		if sh.Text != nil {
			b.WriteString(" " + strconv.Quote(*sh.Text))
		}
		fmt.Fprintf(b, " at (%s,%s)", num(*sh.X), num(*sh.Y))
		if sh.W != nil {
			fmt.Fprintf(b, " %sx%s", num(*sh.W), num(*sh.H))
		}
		if len(sh.Points) > 0 {
			ps := make([]string, len(sh.Points))
			for i, p := range sh.Points {
				ps[i] = "(" + num(p[0]) + "," + num(p[1]) + ")"
			}
			b.WriteString(" points " + strings.Join(ps, " "))
		}
	}
	if !frame {
		sh.Frame = nil
	}
	for _, kv := range []struct {
		k string
		v *string
	}{{"fill", sh.Fill}, {"stroke", sh.Stroke}, {"style", sh.Style}, {"head", sh.Head}, {"in frame", sh.Frame}, {"link", sh.Link}} {
		if kv.v != nil {
			b.WriteString(" " + kv.k + " " + *kv.v)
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

func round(f float64) float64 { return math.Round(f) }

func num(f float64) string { return strconv.FormatFloat(math.Round(f), 'f', -1, 64) }

// Limits on one element and one file of a scene that's shown: past
// them, the app isn't given it.
const (
	maxElementBytes = 256 << 10 // an element as JSON: its text, its points
	maxFileBytes    = 4 << 20   // an image, as its data URL
)

// farthest is how far from the middle an element shows: Excalidraw fits its
// view to all of them, and at 1e300 nothing drawn is anywhere.
const farthest = 1e7

// malformed says whether Excalidraw stops working with e: it takes an
// element's numbers and points for what they should be.
func malformed(e Element) bool {
	near := func(v any) bool {
		n, ok := v.(float64)
		return ok && math.Abs(n) <= farthest
	}
	for _, k := range []string{"x", "y", "width", "height", "angle", "fontSize", "strokeWidth"} {
		if v, ok := e[k]; ok && v != nil && !near(v) {
			return true
		}
	}
	if ps, ok := e["points"]; ok && ps != nil {
		list, ok := ps.([]any)
		if !ok {
			return true
		}
		for _, p := range list {
			// A freehand line's may have a pressure.
			if xy, ok := p.([]any); !ok || len(xy) < 2 || slices.ContainsFunc(xy, func(v any) bool { return !near(v) }) {
				return true
			}
		}
	}
	for _, k := range []string{"startBinding", "endBinding"} {
		b, ok := e[k]
		if !ok || b == nil {
			continue
		}
		m, ok := b.(map[string]any)
		if !ok {
			return true
		}
		for _, n := range []string{"focus", "gap"} {
			if v, ok := m[n]; ok && v != nil && !near(v) {
				return true
			}
		}
	}
	return false
}

// Sanitize makes a scene the guest wrote safe to show: it drops elements
// that Excalidraw can't draw, links that aren't http(s) or mailto, embedded pages (they'd load whatever the
// agent names), image files that aren't plain raster data URLs, and
// elements and files past the size limits. It returns what it dropped,
// for a note. What it drops is only left out of what the app is shown:
// the file keeps it, and a merge of the app's copy doesn't delete it.
func (s *Scene) Sanitize() []string {
	var notes []string
	s.Elements = slices.DeleteFunc(s.Elements, func(e Element) bool {
		data, err := json.Marshal(e)
		if err != nil || len(data) > maxElementBytes {
			notes = append(notes, "the element "+e.ID()+" (too big)")
			return true
		}
		var plain Element // as the app reads it, whatever Go types e has
		if json.Unmarshal(data, &plain) != nil || malformed(plain) {
			notes = append(notes, "the element "+e.ID()+" (malformed)")
			return true
		}
		return false
	})
	for _, e := range s.Elements {
		l, isText := e["link"].(string)
		if e["link"] != nil && (!isText || l != "" && !safeLink(l)) {
			e["link"] = nil
			notes = append(notes, "a link on "+e.ID())
		}
		if t := e.Type(); (t == "embeddable" || t == "iframe") && !e.Deleted() {
			e["type"], e["link"] = "rectangle", nil
			delete(e, "customData")
			notes = append(notes, "the embedded page "+e.ID())
		}
	}
	dropped := map[string]bool{}
	for id, f := range s.Files {
		m, _ := f.(map[string]any)
		mime, _ := m["mimeType"].(string)
		data, _ := m["dataURL"].(string)
		ok := len(data) <= maxFileBytes
		if ok {
			ok = false
			for _, t := range []string{"image/png", "image/jpeg", "image/webp", "image/gif"} {
				if mime == t && strings.HasPrefix(data, "data:"+t+";base64,") {
					ok = true
				}
			}
		}
		if !ok {
			delete(s.Files, id)
			dropped[id] = true
			notes = append(notes, "the file "+id)
		}
	}
	// Pictures whose file was refused when it was saved.
	n := 0
	for _, e := range s.Elements {
		if id := e.str("fileId"); e.Type() == "image" && !e.Deleted() && id != "" && s.Files[id] == nil && !dropped[id] {
			n++
		}
	}
	if n > 0 {
		notes = append(notes, fmt.Sprintf("%d picture(s) that aren't kept (only PNG, JPEG, WebP and GIF are, up to 3 MB each)", n))
	}
	return notes
}
