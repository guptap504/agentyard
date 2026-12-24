package canvas

import (
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Shape is the compact form of an element that agents read and write:
// raw Excalidraw JSON is about 30 fields an element, most of them
// defaults, and a label is a second element bound both ways. A Shape is
// the dozen that matter; Apply fills in the rest, and the app lays the
// text out properly (restoreElements) when it next shows the canvas.
//
// Pointers are "not given": in an update only the given fields change.
type Shape struct {
	ID string `json:"id"`
	// Type: rectangle, ellipse, diamond, text, arrow, line or frame.
	Type string   `json:"type,omitempty"`
	X    *float64 `json:"x,omitempty"`
	Y    *float64 `json:"y,omitempty"`
	W    *float64 `json:"w,omitempty"`
	H    *float64 `json:"h,omitempty"`
	// Text is a shape's or arrow's label, a text element's text, or a
	// frame's name.
	Text *string `json:"text,omitempty"`
	// From and To bind an arrow to the shapes it connects (by id); it is
	// drawn between their edges and follows them when they move.
	From *string `json:"from,omitempty"`
	To   *string `json:"to,omitempty"`
	// Points are an unbound arrow's or line's points, relative to x, y.
	Points [][2]float64 `json:"points,omitempty"`
	Fill   *string      `json:"fill,omitempty"`   // background colour, e.g. #a5d8ff
	Stroke *string      `json:"stroke,omitempty"` // line and text colour
	Style  *string      `json:"style,omitempty"`  // solid, dashed or dotted
	Size   *float64     `json:"font_size,omitempty"`
	Frame  *string      `json:"frame,omitempty"` // the frame it's in
	Link   *string      `json:"link,omitempty"`  // an http(s) link
	// Head is an arrow's heads: end (the default), start, both or none.
	Head *string `json:"head,omitempty"`

	// dir is the layout direction of a frame's contents (Mermaid's
	// direction inside a subgraph): "" is the diagram's.
	dir string
}

// Ops is one canvas_write: shapes to add, shapes to change, ids to
// delete; clear deletes everything first. Mermaid is a flowchart whose
// nodes, edges and subgraphs are added as shapes, arrows and frames.
// Shapes added without x and y are laid out (layout.go), in Direction
// (down, the default, right, up or left).
type Ops struct {
	Clear     bool     `json:"clear,omitempty"`
	Delete    []string `json:"delete,omitempty"`
	Add       []Shape  `json:"add,omitempty"`
	Update    []Shape  `json:"update,omitempty"`
	Mermaid   string   `json:"mermaid,omitempty"`
	Direction string   `json:"direction,omitempty"`
}

// Result is what a write did.
type Result struct {
	Version int64    `json:"version"`
	Added   []string `json:"added,omitempty"`
	Updated []string `json:"updated,omitempty"`
	Deleted []string `json:"deleted,omitempty"`
	// Notes are what was done differently from what was asked (a nested
	// subgraph flattened, Mermaid syntax skipped).
	Notes []string `json:"notes,omitempty"`
}

// Directions a layout may go in.
var directions = []string{"", "down", "right", "up", "left"}

// MaxIDLen and MaxText bound what a write may give.
const (
	MaxIDLen = 80
	MaxText  = 4000
)

var shapeTypes = []string{"rectangle", "ellipse", "diamond", "text", "arrow", "line", "frame"}

var heads = []string{"end", "start", "both", "none"}

// Apply makes the changes in ops, bumping every changed element's version
// so that they win over the copy the app holds.
func (s *Scene) Apply(ops Ops, now time.Time) (Result, error) {
	ed := &editor{s: s, now: now.UnixMilli()}
	var r Result
	if !slices.Contains(directions, ops.Direction) {
		return r, fmt.Errorf("direction must be down, right, up or left")
	}
	add := ops.Add
	if strings.TrimSpace(ops.Mermaid) != "" {
		m, err := ParseMermaid(ops.Mermaid)
		if err != nil {
			return r, err
		}
		add = append(m.Shapes, add...)
		if ops.Direction == "" {
			ops.Direction = m.Direction
		}
		r.Notes = append(r.Notes, m.Notes...)
	}
	// Before they're laid out: that takes a while for many.
	if n := len(add) + len(ops.Update) + len(ops.Delete); n > MaxElements {
		return r, fmt.Errorf("%d shapes to add, change or delete, more than the %d elements a canvas may have", n, MaxElements)
	}
	// A shape added without a type is an arrow if it joins two, else a box.
	add = slices.Clone(add)
	for i := range add {
		if add[i].Type == "" && (add[i].From != nil || add[i].To != nil) {
			add[i].Type = "arrow"
		} else if add[i].Type == "" {
			add[i].Type = "rectangle"
		}
	}
	for _, sh := range append(slices.Clone(add), ops.Update...) {
		if err := checkShape(sh); err != nil {
			return r, err
		}
	}
	if ops.Clear {
		for _, e := range s.Live() {
			ed.del(e)
		}
	}
	for _, id := range ops.Delete {
		e, ok := s.Get(id)
		if !ok {
			return r, fmt.Errorf("delete: there's no element %q", id)
		}
		ed.deleteWithLinks(e)
		r.Deleted = append(r.Deleted, id)
	}
	// Frames before what's in them, and shapes before the arrows that
	// join them, whatever order they came in.
	add = addOrder(add)
	if err := ed.layout(add, ops.Direction); err != nil {
		return r, err
	}
	for i, sh := range add {
		if err := ed.add(sh, i); err != nil {
			return r, fmt.Errorf("add %s: %v", or(sh.ID, "#"+strconv.Itoa(i)), err)
		}
		r.Added = append(r.Added, ed.lastID)
	}
	for _, sh := range ops.Update {
		if err := ed.update(sh); err != nil {
			return r, fmt.Errorf("update %s: %v", sh.ID, err)
		}
		r.Updated = append(r.Updated, sh.ID)
	}
	s.index()
	r.Version = s.SceneVersion()
	return r, nil
}

type editor struct {
	s      *Scene
	now    int64
	lastID string
	ids    map[string]int // known
	fixed  map[int]bool   // while laying out: the shapes in add that have their places
}

// touch marks e changed.
func (ed *editor) touch(e Element) {
	e["version"] = float64(e.Version() + 1)
	e["versionNonce"] = float64(nonce())
	e["updated"] = float64(ed.now)
}

func (ed *editor) del(e Element) {
	e["isDeleted"] = true
	ed.touch(e)
}

// deleteWithLinks deletes e, its label, and its bindings to arrows.
func (ed *editor) deleteWithLinks(e Element) {
	id := e.ID()
	ed.del(e)
	for _, o := range ed.s.Live() {
		changed := false
		if o.str("containerId") == id {
			ed.del(o)
			continue
		}
		for _, k := range []string{"startBinding", "endBinding"} {
			if b, _ := o[k].(map[string]any); b != nil && b["elementId"] == id {
				o[k] = nil
				changed = true
			}
		}
		if unbind(o, id) {
			changed = true
		}
		if o.str("frameId") == id {
			o["frameId"] = nil
			changed = true
		}
		if changed {
			ed.touch(o)
		}
	}
}

// unbind removes id from o's boundElements.
func unbind(o Element, id string) bool {
	bs, _ := o["boundElements"].([]any)
	n := slices.DeleteFunc(slices.Clone(bs), func(b any) bool { m, _ := b.(map[string]any); return m != nil && m["id"] == id })
	if len(n) == len(bs) {
		return false
	}
	o["boundElements"] = n
	return true
}

func bind(o Element, id, kind string) {
	bs, _ := o["boundElements"].([]any)
	for _, b := range bs {
		if m, _ := b.(map[string]any); m != nil && m["id"] == id {
			return
		}
	}
	o["boundElements"] = append(bs, map[string]any{"id": id, "type": kind})
}

// base is a new element with Excalidraw's defaults.
func (ed *editor) base(id, typ string, x, y, w, h float64) Element {
	if ids := ed.known(); ids[id] == 0 {
		ids[id] = 1
	}
	return Element{
		"id": id, "type": typ, "x": x, "y": y, "width": w, "height": h, "angle": 0.0,
		"strokeColor": "#1e1e1e", "backgroundColor": "transparent", "fillStyle": "solid",
		"strokeWidth": 2.0, "strokeStyle": "solid", "roughness": 1.0, "opacity": 100.0,
		"groupIds": []any{}, "frameId": nil, "index": nil, "roundness": nil,
		"seed": float64(nonce()), "version": 1.0, "versionNonce": float64(nonce()), "isDeleted": false,
		"boundElements": []any{}, "updated": float64(ed.now), "link": nil, "locked": false,
	}
}

const (
	defaultFont = 20.0
	lineHeight  = 1.25
	padding     = 20.0
)

// textSize estimates text's size (the app measures it properly when it
// shows the canvas).
func textSize(text string, size float64) (w, h float64) {
	lines := strings.Split(text, "\n")
	longest := 0
	for _, l := range lines {
		longest = max(longest, utf8.RuneCountInString(l))
	}
	return math.Ceil(float64(longest) * size * 0.65), math.Ceil(float64(len(lines)) * size * lineHeight)
}

func (ed *editor) newText(id, text string, size float64, x, y float64, container string) Element {
	w, h := textSize(text, size)
	t := ed.base(id, "text", x, y, w, h)
	t["text"], t["originalText"], t["fontSize"], t["fontFamily"] = text, text, size, 5.0 // 5: Excalifont
	t["textAlign"], t["verticalAlign"], t["lineHeight"], t["autoResize"] = "left", "top", lineHeight, true
	t["containerId"] = nil
	if container != "" {
		t["containerId"], t["textAlign"], t["verticalAlign"] = container, "center", "middle"
	}
	return t
}

// label sets the label of container c (a shape or an arrow): its bound
// text element, made if it has none.
func (ed *editor) label(c Element, text string, size float64) {
	for _, o := range ed.s.Live() {
		if o.str("containerId") == c.ID() {
			if text == "" {
				ed.deleteWithLinks(o)
				unbind(c, o.ID())
				return
			}
			o["text"], o["originalText"] = text, text
			if size > 0 {
				o["fontSize"] = size
			}
			o["width"], o["height"] = textSize(text, o.num("fontSize"))
			ed.center(c, o)
			ed.touch(o)
			return
		}
	}
	if text == "" {
		return
	}
	if size <= 0 {
		size = defaultFont
	}
	t := ed.newText(ed.freeID(c.ID()+"-label"), text, size, 0, 0, c.ID())
	ed.center(c, t)
	bind(c, t.ID(), "text")
	ed.insertAfter(c, t)
}

// center puts label t in the middle of c.
func (ed *editor) center(c, t Element) {
	cx, cy := c.num("x")+c.num("width")/2, c.num("y")+c.num("height")/2
	if c.Type() == "arrow" {
		pts := points(c)
		if len(pts) >= 2 {
			a, b := pts[0], pts[len(pts)-1]
			cx, cy = c.num("x")+(a[0]+b[0])/2, c.num("y")+(a[1]+b[1])/2
		}
	}
	t["x"], t["y"] = cx-t.num("width")/2, cy-t.num("height")/2
}

func (ed *editor) insertAfter(after, e Element) {
	i := slices.IndexFunc(ed.s.Elements, func(x Element) bool { return x.ID() == after.ID() })
	if i < 0 {
		ed.s.Elements = append(ed.s.Elements, e)
		return
	}
	ed.s.Elements = slices.Insert(ed.s.Elements, i+1, e)
}

// known has every id there is, or was during this write, with the last number
// that freeID gave after it.
func (ed *editor) known() map[string]int {
	if ed.ids == nil {
		ed.ids = make(map[string]int, len(ed.s.Elements))
		for _, e := range ed.s.Elements {
			ed.ids[e.ID()] = 1
		}
	}
	return ed.ids
}

// freeID is want, or want-2, want-3… if it's taken (by any element,
// deleted ones included: Excalidraw never reuses an id).
func (ed *editor) freeID(want string) string {
	ids := ed.known()
	id := want
	for ids[id] > 0 {
		ids[want]++
		id = want + "-" + strconv.Itoa(ids[want])
	}
	return id
}

func (ed *editor) add(sh Shape, i int) error {
	if !slices.Contains(shapeTypes, sh.Type) {
		return fmt.Errorf("type must be one of %s", strings.Join(shapeTypes, ", "))
	}
	if sh.ID == "" {
		sh.ID = ed.freeID(sh.Type[:1] + strconv.Itoa(len(ed.s.Elements)+i+1))
	}
	if _, live := ed.s.Get(sh.ID); live {
		return fmt.Errorf("there's already an element %q: update it, or delete it first", sh.ID)
	}
	// A deleted id may be used again: the new element starts past the
	// tombstone's version, so it wins over it in every merge.
	var past int64
	if ed.known()[sh.ID] > 0 {
		if old, ok := ed.s.byID()[sh.ID]; ok {
			past = old.Version()
			ed.s.Elements = slices.DeleteFunc(ed.s.Elements, func(e Element) bool { return e.ID() == sh.ID })
		}
	}
	defer func() {
		if e, ok := ed.s.Get(sh.ID); ok && past > 0 {
			e["version"] = float64(past + 1)
		}
	}()
	if err := checkLink(sh.Link); err != nil {
		return err
	}
	size := val(sh.Size, defaultFont)
	text := val(sh.Text, "")
	var e Element
	switch sh.Type {
	case "text":
		if text == "" {
			return fmt.Errorf("a text element needs text")
		}
		x, y := ed.place(sh, 0, 0)
		e = ed.newText(sh.ID, text, size, x, y, "")
	case "arrow", "line":
		e = ed.base(sh.ID, sh.Type, 0, 0, 0, 0)
		e["points"], e["lastCommittedPoint"], e["startBinding"], e["endBinding"] = []any{}, nil, nil, nil
		e["startArrowhead"], e["endArrowhead"] = nil, nil
		if sh.Type == "arrow" {
			e["endArrowhead"], e["elbowed"] = "arrow", false
			setHead(e, sh.Head)
		} else {
			e["polygon"] = false
		}
		e["roundness"] = map[string]any{"type": 2.0}
		ed.s.Elements = append(ed.s.Elements, e)
		if err := ed.route(e, sh); err != nil {
			ed.s.Elements = ed.s.Elements[:len(ed.s.Elements)-1]
			return err
		}
		ed.style(e, sh)
		if text != "" {
			ed.label(e, text, size)
		}
		ed.lastID = sh.ID
		return nil
	default: // rectangle, ellipse, diamond, frame
		w, h := shapeSize(sh)
		x, y := ed.place(sh, w, h)
		e = ed.base(sh.ID, sh.Type, x, y, w, h)
		if sh.Type == "rectangle" {
			e["roundness"] = map[string]any{"type": 3.0}
		}
		if sh.Type == "frame" {
			e["name"] = nil
			if text != "" {
				e["name"] = text
			}
			e["roughness"], e["strokeWidth"] = 0.0, 1.0
		}
	}
	ed.style(e, sh)
	if sh.Frame != nil && *sh.Frame != "" {
		if err := ed.checkFrame(e, *sh.Frame); err != nil {
			return err
		}
		e["frameId"] = *sh.Frame
	}
	ed.s.Elements = append(ed.s.Elements, e)
	if text != "" && sh.Type != "text" && sh.Type != "frame" {
		ed.label(e, text, size)
	}
	ed.lastID = sh.ID
	return nil
}

// place is where a new element goes: x, y if given, else below what's
// on the canvas.
func (ed *editor) place(sh Shape, w, h float64) (float64, float64) {
	if sh.X != nil && sh.Y != nil {
		return *sh.X, *sh.Y
	}
	minX, _, _, maxY, ok := bounds(ed.s.Live())
	x, y := 0.0, 0.0
	if ok {
		x, y = minX, maxY+40
	}
	return val(sh.X, x), val(sh.Y, y)
}

func (ed *editor) style(e Element, sh Shape) {
	if sh.Fill != nil {
		e["backgroundColor"] = *sh.Fill
	}
	if sh.Stroke != nil {
		e["strokeColor"] = *sh.Stroke
	}
	if sh.Style != nil {
		e["strokeStyle"] = *sh.Style
	}
	if sh.Link != nil {
		e["link"] = *sh.Link
		if *sh.Link == "" {
			e["link"] = nil
		}
	}
}

// route sets an arrow's or line's geometry: between the edges of From and
// To, bound to them, or along Points from x, y.
func (ed *editor) route(e Element, sh Shape) error {
	from, to := val(sh.From, ""), val(sh.To, "")
	if e.Type() == "line" && (from != "" || to != "") {
		return fmt.Errorf("lines don't connect shapes: use an arrow")
	}
	if from == "" && to == "" {
		if len(sh.Points) < 2 {
			return fmt.Errorf("give from and to (the ids it connects), or two or more points")
		}
		pts := make([]any, len(sh.Points))
		for i, p := range sh.Points {
			pts[i] = []any{p[0], p[1]}
		}
		e["x"], e["y"] = val(sh.X, 0), val(sh.Y, 0)
		e["points"] = pts
		setSize(e)
		return nil
	}
	if from == "" || to == "" {
		return fmt.Errorf("give both from and to")
	}
	a, ok := ed.s.Get(from)
	if !ok {
		return fmt.Errorf("there's no element %q to connect from", from)
	}
	b, ok := ed.s.Get(to)
	if !ok {
		return fmt.Errorf("there's no element %q to connect to", to)
	}
	if old, _ := e["startBinding"].(map[string]any); old != nil {
		if o, ok := ed.s.Get(fmt.Sprint(old["elementId"])); ok && unbind(o, e.ID()) {
			ed.touch(o)
		}
	}
	if old, _ := e["endBinding"].(map[string]any); old != nil {
		if o, ok := ed.s.Get(fmt.Sprint(old["elementId"])); ok && unbind(o, e.ID()) {
			ed.touch(o)
		}
	}
	ed.connect(e, a, b)
	bind(a, e.ID(), "arrow")
	bind(b, e.ID(), "arrow")
	ed.touch(a)
	if b.ID() != a.ID() {
		ed.touch(b)
	}
	return nil
}

// connect draws e between a's and b's edges, bound to both.
func (ed *editor) connect(e, a, b Element) {
	ax, ay := a.num("x")+a.num("width")/2, a.num("y")+a.num("height")/2
	bx, by := b.num("x")+b.num("width")/2, b.num("y")+b.num("height")/2
	const gap = 8.0
	sx, sy := edge(a, bx, by, gap)
	ex, ey := edge(b, ax, ay, gap)
	e["x"], e["y"] = sx, sy
	e["points"] = []any{[]any{0.0, 0.0}, []any{ex - sx, ey - sy}}
	e["startBinding"] = map[string]any{"elementId": a.ID(), "focus": 0.0, "gap": gap}
	e["endBinding"] = map[string]any{"elementId": b.ID(), "focus": 0.0, "gap": gap}
	setSize(e)
}

// edge is where the line from c's centre towards (tx, ty) leaves c's box,
// gap further out.
func edge(c Element, tx, ty, gap float64) (float64, float64) {
	cx, cy := c.num("x")+c.num("width")/2, c.num("y")+c.num("height")/2
	dx, dy := tx-cx, ty-cy
	if dx == 0 && dy == 0 {
		return cx, cy
	}
	hw, hh := c.num("width")/2+gap, c.num("height")/2+gap
	t := math.Inf(1)
	if dx != 0 {
		t = min(t, hw/math.Abs(dx))
	}
	if dy != 0 {
		t = min(t, hh/math.Abs(dy))
	}
	return cx + dx*t, cy + dy*t
}

func setSize(e Element) {
	pts := points(e)
	if len(pts) == 0 {
		return
	}
	minX, maxX, minY, maxY := pts[0][0], pts[0][0], pts[0][1], pts[0][1]
	for _, p := range pts {
		minX, maxX, minY, maxY = min(minX, p[0]), max(maxX, p[0]), min(minY, p[1]), max(maxY, p[1])
	}
	e["width"], e["height"] = maxX-minX, maxY-minY
}

func points(e Element) [][2]float64 {
	raw, _ := e["points"].([]any)
	out := make([][2]float64, 0, len(raw))
	for _, p := range raw {
		xy, _ := p.([]any)
		if len(xy) == 2 {
			x, _ := xy[0].(float64)
			y, _ := xy[1].(float64)
			out = append(out, [2]float64{x, y})
		}
	}
	return out
}

func (ed *editor) update(sh Shape) error {
	e, ok := ed.s.Get(sh.ID)
	if !ok {
		return fmt.Errorf("there's no element %q", sh.ID)
	}
	if sh.Type != "" && sh.Type != e.Type() {
		return fmt.Errorf("it's a %s, and a type can't change: delete it and add a new one", e.Type())
	}
	if err := checkLink(sh.Link); err != nil {
		return err
	}
	dx, dy := 0.0, 0.0
	if sh.X != nil {
		dx = *sh.X - e.num("x")
		e["x"] = *sh.X
	}
	if sh.Y != nil {
		dy = *sh.Y - e.num("y")
		e["y"] = *sh.Y
	}
	if sh.W != nil && e.Type() != "arrow" && e.Type() != "line" {
		e["width"] = *sh.W
	}
	if sh.H != nil && e.Type() != "arrow" && e.Type() != "line" {
		e["height"] = *sh.H
	}
	ed.style(e, sh)
	if sh.Frame != nil {
		e["frameId"] = nil
		if *sh.Frame != "" {
			if err := ed.checkFrame(e, *sh.Frame); err != nil {
				return err
			}
			e["frameId"] = *sh.Frame
		}
	}
	if e.Type() == "arrow" && sh.Head != nil {
		setHead(e, sh.Head)
	}
	switch e.Type() {
	case "arrow", "line":
		if sh.From != nil || sh.To != nil || sh.Points != nil {
			cur := shapeOf(ed.s, e)
			if sh.From == nil {
				sh.From = cur.From
			}
			if sh.To == nil {
				sh.To = cur.To
			}
			if sh.Points != nil {
				sh.From, sh.To = nil, nil
				if sh.X == nil {
					sh.X = ptr(e.num("x"))
				}
				if sh.Y == nil {
					sh.Y = ptr(e.num("y"))
				}
			}
			if err := ed.route(e, sh); err != nil {
				return err
			}
		}
	case "text":
		if sh.Text != nil {
			e["text"], e["originalText"] = *sh.Text, *sh.Text
		}
		if sh.Size != nil {
			e["fontSize"] = *sh.Size
		}
		if sh.Text != nil || sh.Size != nil {
			e["width"], e["height"] = textSize(e.str("text"), e.num("fontSize"))
		}
	case "frame":
		if sh.Text != nil {
			e["name"] = *sh.Text
		}
	}
	ed.touch(e)
	if e.Type() != "text" && e.Type() != "frame" && (sh.Text != nil || sh.Size != nil) {
		ed.label(e, val(sh.Text, labelOf(ed.s, e)), val(sh.Size, 0))
	}
	// What hangs on it follows: its label, and the arrows bound to it.
	if dx != 0 || dy != 0 || sh.W != nil || sh.H != nil {
		for _, o := range ed.s.Live() {
			if o.str("containerId") == e.ID() {
				ed.center(e, o)
				ed.touch(o)
			}
		}
		ed.reroute(e)
	}
	return nil
}

// reroute redraws the arrows bound to e.
func (ed *editor) reroute(e Element) {
	for _, o := range ed.s.Live() {
		if o.Type() != "arrow" {
			continue
		}
		sb, _ := o["startBinding"].(map[string]any)
		eb, _ := o["endBinding"].(map[string]any)
		if sb == nil || eb == nil || (sb["elementId"] != e.ID() && eb["elementId"] != e.ID()) {
			continue
		}
		a, ok1 := ed.s.Get(fmt.Sprint(sb["elementId"]))
		b, ok2 := ed.s.Get(fmt.Sprint(eb["elementId"]))
		if !ok1 || !ok2 {
			continue
		}
		ed.connect(o, a, b)
		ed.touch(o)
		for _, t := range ed.s.Live() {
			if t.str("containerId") == o.ID() {
				ed.center(o, t)
				ed.touch(t)
			}
		}
	}
}

// shapeSize is the size a new rectangle, ellipse, diamond or frame gets:
// what it's given, else big enough for its label.
func shapeSize(sh Shape) (w, h float64) {
	w, h = 160.0, 80.0
	if text := val(sh.Text, ""); text != "" && sh.Type != "frame" {
		tw, th := textSize(text, val(sh.Size, defaultFont))
		// The text area Excalidraw leaves inside an ellipse or a
		// diamond is smaller than the shape's box.
		k := map[string]float64{"ellipse": math.Sqrt2, "diamond": 2}[sh.Type]
		k = max(k, 1)
		w, h = max(w, tw*k+2*padding), max(h, th*k+2*padding)
	}
	if sh.Type == "frame" {
		w, h = 400, 300
	}
	return val(sh.W, w), val(sh.H, h)
}

// checkFrame checks that e may go in frame id: frames don't nest.
func (ed *editor) checkFrame(e Element, id string) error {
	f, ok := ed.s.Get(id)
	if !ok || f.Type() != "frame" {
		return fmt.Errorf("there's no frame %q", id)
	}
	if e.Type() == "frame" {
		return fmt.Errorf("frames don't go in frames")
	}
	return nil
}

// setHead sets an arrow's heads (nil: leave them).
func setHead(e Element, head *string) {
	if head == nil {
		return
	}
	start, end := any(nil), any("arrow")
	switch *head {
	case "start":
		start, end = "arrow", nil
	case "both":
		start = "arrow"
	case "none":
		end = nil
	}
	e["startArrowhead"], e["endArrowhead"] = start, end
}

// checkShape checks what a write gives for one shape, before anything
// changes.
func checkShape(sh Shape) error {
	name := or(sh.ID, "a shape")
	if len(sh.ID) > MaxIDLen || strings.ContainsFunc(sh.ID, unicode.IsControl) {
		return fmt.Errorf("%.40q: an id is at most %d characters, with no control characters", sh.ID, MaxIDLen)
	}
	if sh.Text != nil && utf8.RuneCountInString(*sh.Text) > MaxText {
		return fmt.Errorf("%s: its text is longer than %d characters", name, MaxText)
	}
	if len(sh.Points) > maxPoints {
		return fmt.Errorf("%s: more than %d points", name, maxPoints)
	}
	if sh.Head != nil && !slices.Contains(heads, *sh.Head) {
		return fmt.Errorf("%s: head must be end, start, both or none", name)
	}
	if sh.Style != nil && !slices.Contains([]string{"solid", "dashed", "dotted"}, *sh.Style) {
		return fmt.Errorf("%s: style must be solid, dashed or dotted", name)
	}
	for _, c := range []*string{sh.Fill, sh.Stroke} {
		if c != nil && !safeColour(*c) {
			return fmt.Errorf("%s: %.40q isn't a colour (#rgb, #rrggbb or a name such as transparent)", name, *c)
		}
	}
	for _, v := range []*float64{sh.X, sh.Y, sh.W, sh.H, sh.Size} {
		if v != nil && (math.IsNaN(*v) || math.Abs(*v) > maxCoord) {
			return fmt.Errorf("%s: a number is out of range", name)
		}
	}
	if (sh.W != nil && *sh.W <= 0) || (sh.H != nil && *sh.H <= 0) || (sh.Size != nil && (*sh.Size < 4 || *sh.Size > 400)) {
		return fmt.Errorf("%s: sizes must be positive (font_size 4 to 400)", name)
	}
	return nil
}

// Limits on a shape's numbers and points.
const (
	maxCoord  = 1e6
	maxPoints = 2000
)

// safeColour is a CSS hex colour or a plain colour name.
func safeColour(c string) bool {
	if len(c) == 0 || len(c) > 30 {
		return false
	}
	if c[0] == '#' {
		n := len(c) - 1
		if n != 3 && n != 4 && n != 6 && n != 8 {
			return false
		}
		for _, r := range c[1:] {
			if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return false
			}
		}
		return true
	}
	for _, r := range c {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return true
}

// addOrder puts frames first and arrows and lines last, keeping the
// order within each, so that what an element names exists when it's
// added.
func addOrder(add []Shape) []Shape {
	rank := func(sh Shape) int {
		switch sh.Type {
		case "frame":
			return 0
		case "arrow", "line":
			return 2
		}
		return 1
	}
	out := slices.Clone(add)
	slices.SortStableFunc(out, func(a, b Shape) int { return rank(a) - rank(b) })
	return out
}

func checkLink(l *string) error {
	if l == nil || *l == "" {
		return nil
	}
	if !safeLink(*l) {
		return fmt.Errorf("a link must be an http, https or mailto URL")
	}
	return nil
}

// safeLink is an http(s) URL with a host, or a mailto one.
func safeLink(l string) bool {
	if len(l) > 2048 || strings.ContainsFunc(l, unicode.IsControl) {
		return false
	}
	u, err := url.Parse(l)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return u.Host != ""
	case "mailto":
		return u.Opaque != ""
	}
	return false
}

func val[T any](p *T, def T) T {
	if p == nil {
		return def
	}
	return *p
}

func ptr[T any](v T) *T { return &v }

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
