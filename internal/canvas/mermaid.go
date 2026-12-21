package canvas

// Mermaid flowcharts, read in Go (no browser): the subset models write
// for architecture and flow diagrams. Nodes with their shapes and labels,
// edges (solid, dotted, thick; with or without heads; labelled with |…|
// or -- … -->; chains and & lists), subgraphs (as frames, with their own
// direction), style fill/stroke, and comments. Classes, clicks and link
// styles are skipped and noted. The diagram comes out as shapes for Apply,
// without places: the layout places them.

import (
	"fmt"
	"regexp"
	"strings"
)

// Mermaid is a flowchart as shapes.
type Mermaid struct {
	Shapes    []Shape
	Direction string // down, right, up or left
	Notes     []string
}

// MaxMermaid bounds the source a write may give.
const MaxMermaid = 64 << 10

var mermaidDirs = map[string]string{"TD": "down", "TB": "down", "BT": "up", "LR": "right", "RL": "left"}

// ParseMermaid reads a Mermaid flowchart ("flowchart LR", "graph TD"…).
func ParseMermaid(src string) (*Mermaid, error) {
	if len(src) > MaxMermaid {
		return nil, fmt.Errorf("mermaid: the diagram is longer than %d bytes", MaxMermaid)
	}
	p := &mparser{m: &Mermaid{Direction: "down"}, nodes: map[string]int{}, frames: map[string]int{}}
	if err := p.parse(src); err != nil {
		return nil, err
	}
	return p.m, nil
}

type mparser struct {
	m       *Mermaid
	nodes   map[string]int // node id → index in m.Shapes
	frames  map[string]int // subgraph id → index in m.Shapes
	stack   []string       // the subgraphs we're in (outermost first)
	edges   []Shape
	skipped map[string]bool
	line    int
}

func (p *mparser) errf(format string, a ...any) error {
	return fmt.Errorf("mermaid line %d: %s", p.line, fmt.Sprintf(format, a...))
}

func (p *mparser) parse(src string) error {
	started, front := false, false
	for n, raw := range strings.Split(strings.ReplaceAll(src, "\r\n", "\n"), "\n") {
		p.line = n + 1
		// Frontmatter (--- title: … ---) before the diagram is skipped.
		if !started && strings.TrimSpace(raw) == "---" {
			front = !front
			continue
		}
		if front {
			continue
		}
		if i := strings.Index(raw, "%%"); i >= 0 {
			raw = raw[:i]
		}
		for _, st := range splitStatements(raw) {
			st = strings.TrimSpace(st)
			if st == "" {
				continue
			}
			if !started {
				f := strings.Fields(st)
				if f[0] != "flowchart" && f[0] != "graph" {
					return p.errf("only flowcharts are read: start with flowchart TD (or LR, BT, RL), not %q", f[0])
				}
				if len(f) > 1 {
					d, ok := mermaidDirs[strings.ToUpper(f[1])]
					if !ok {
						return p.errf("unknown direction %q (TD, TB, BT, LR or RL)", f[1])
					}
					p.m.Direction = d
					if len(f) > 2 { // graph LR; A-->B on one line, without the ;
						if err := p.statement(strings.Join(f[2:], " ")); err != nil {
							return err
						}
					}
				}
				started = true
				continue
			}
			if err := p.statement(st); err != nil {
				return err
			}
		}
	}
	if !started {
		return fmt.Errorf("mermaid: the diagram is empty")
	}
	if len(p.stack) > 0 {
		return fmt.Errorf("mermaid: subgraph %s has no end", p.stack[len(p.stack)-1])
	}
	p.m.Shapes = append(p.m.Shapes, p.edges...)
	return nil
}

// splitStatements splits a line at semicolons outside quotes and brackets.
func splitStatements(line string) []string {
	var out []string
	depth, quoted, start := 0, false, 0
	for i, r := range line {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted:
		case strings.ContainsRune("[({", r):
			depth++
		case strings.ContainsRune("])}", r):
			depth = max(0, depth-1)
		case r == ';' && depth == 0:
			out = append(out, line[start:i])
			start = i + 1
		}
	}
	return append(out, line[start:])
}

var (
	reSubgraph = regexp.MustCompile(`^subgraph\s+(.*)$`)
	reSubID    = regexp.MustCompile(`^([^\s\[]+)\s*\[(.*)\]$`)
	reStyle    = regexp.MustCompile(`^style\s+(\S+)\s+(.*)$`)
	reNodeID   = regexp.MustCompile(`^[\pL\pN_]+(?:[-.][\pL\pN_]+)*`)
	// An edge with its label inside: -- text -->, == text ==>, -. text .->
	reLinkText = regexp.MustCompile(`^\s*([<xo])?(--|==|-\.)\s+(.+?)\s+(-{2,}|={2,}|\.-+)([>xo])?`)
	// An edge, then a |label| perhaps: -->, ---, -.->, ==>, <-->, ~~~
	reLink = regexp.MustCompile(`^\s*([<xo])?(-{2,}|={2,}|-\.+-|~{3,})([>xo])?(?:\s*\|([^|]*)\|)?`)
)

func (p *mparser) statement(st string) error {
	f := strings.Fields(st)
	switch f[0] {
	case "end":
		if len(f) == 1 {
			if len(p.stack) == 0 {
				return p.errf("end without a subgraph")
			}
			p.stack = p.stack[:len(p.stack)-1]
			return nil
		}
	case "subgraph":
		return p.subgraph(st)
	case "direction":
		if len(f) == 2 && len(p.stack) > 0 {
			d, ok := mermaidDirs[strings.ToUpper(f[1])]
			if !ok {
				return p.errf("unknown direction %q", f[1])
			}
			if len(p.stack) == 1 {
				p.m.Shapes[p.frames[p.stack[0]]].dir = d
			}
			return nil
		}
	case "classDef", "class", "click", "linkStyle", "accTitle", "accTitle:", "accDescr", "accDescr:", "title":
		p.skip(f[0])
		return nil
	case "style":
		return p.style(st)
	}
	return p.chain(st)
}

func (p *mparser) skip(what string) {
	if p.skipped == nil {
		p.skipped = map[string]bool{}
	}
	if !p.skipped[what] {
		p.skipped[what] = true
		p.m.Notes = append(p.m.Notes, "mermaid: "+what+" lines are skipped")
	}
}

func (p *mparser) subgraph(st string) error {
	m := reSubgraph.FindStringSubmatch(st)
	if m == nil {
		return p.errf("subgraph needs a name")
	}
	rest := strings.TrimSpace(m[1])
	id, title := rest, rest
	if sm := reSubID.FindStringSubmatch(rest); sm != nil {
		id, title = sm[1], unquote(sm[2])
	} else if strings.HasPrefix(rest, `"`) || strings.ContainsAny(rest, " \t") {
		title = unquote(rest)
		id = slug(title)
	}
	if id == "" {
		return p.errf("subgraph needs a name")
	}
	if len(p.stack) > 0 {
		// Excalidraw's frames don't nest: what's in this one goes in the
		// outermost.
		p.m.Notes = append(p.m.Notes, fmt.Sprintf("mermaid: subgraph %s is drawn as part of %s (frames don't nest)", id, p.stack[0]))
		p.stack = append(p.stack, p.stack[0])
		return nil
	}
	if _, ok := p.frames[id]; ok {
		return p.errf("subgraph %s twice", id)
	}
	if _, ok := p.nodes[id]; ok {
		return p.errf("%s is a node and a subgraph", id)
	}
	p.frames[id] = len(p.m.Shapes)
	p.m.Shapes = append(p.m.Shapes, Shape{ID: id, Type: "frame", Text: ptr(title)})
	p.stack = append(p.stack, id)
	return nil
}

func (p *mparser) style(st string) error {
	m := reStyle.FindStringSubmatch(st)
	if m == nil {
		return p.errf("style needs a node and its properties")
	}
	i, ok := p.nodes[m[1]]
	if !ok {
		if i, ok = p.frames[m[1]]; !ok {
			return p.errf("style for %s, which isn't drawn yet", m[1])
		}
	}
	for _, kv := range strings.Split(m[2], ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(kv), ":")
		v = strings.TrimSpace(v)
		if !safeColour(v) {
			continue
		}
		switch strings.TrimSpace(k) {
		case "fill":
			p.m.Shapes[i].Fill = ptr(v)
		case "stroke":
			p.m.Shapes[i].Stroke = ptr(v)
		}
	}
	return nil
}

// chain is A --> B & C -- label --> D: nodes, and the edges between
// each group and the next.
func (p *mparser) chain(st string) error {
	rest := st
	group, err := p.nodeGroup(&rest)
	if err != nil {
		return err
	}
	for {
		if strings.TrimSpace(rest) == "" {
			return nil
		}
		lk, ok := takeLink(&rest)
		if !ok {
			return p.errf("can't read %q (nodes look like A[label], edges like A --> B)", strings.TrimSpace(rest))
		}
		next, err := p.nodeGroup(&rest)
		if err != nil {
			return err
		}
		if len(next) == 0 {
			return p.errf("an edge with nothing after it")
		}
		if lk.invisible {
			group = next
			continue
		}
		for _, a := range group {
			for _, b := range next {
				p.edge(a, b, lk)
			}
		}
		group = next
	}
}

type mlink struct {
	label     string
	head      string // end, start, both or none
	style     string // solid, dotted
	invisible bool
}

func takeLink(rest *string) (mlink, bool) {
	heads := func(start, end string) string {
		s, e := start != "", end != ""
		switch {
		case s && e:
			return "both"
		case s:
			return "start"
		case e:
			return "end"
		}
		return "none"
	}
	if m := reLinkText.FindStringSubmatch(*rest); m != nil {
		*rest = (*rest)[len(m[0]):]
		style := "solid"
		if m[2] == "-." {
			style = "dotted"
		}
		return mlink{label: label(m[3]), head: heads(m[1], m[5]), style: style}, true
	}
	if m := reLink.FindStringSubmatch(*rest); m != nil {
		// --- other is an edge to "other", not an o head and "ther".
		if (m[3] == "o" || m[3] == "x") && m[4] == "" {
			after := (*rest)[len(m[0]):]
			if after != "" && reNodeID.MatchString(after) {
				m[0], m[3] = strings.TrimSuffix(m[0], m[3]), ""
			}
		}
		*rest = (*rest)[len(m[0]):]
		if strings.HasPrefix(m[2], "~") {
			return mlink{invisible: true}, true
		}
		style := "solid"
		if strings.Contains(m[2], ".") {
			style = "dotted"
		}
		return mlink{label: label(m[4]), head: heads(m[1], m[3]), style: style}, true
	}
	return mlink{}, false
}

// nodeGroup reads A or A[label] & B…
func (p *mparser) nodeGroup(rest *string) ([]string, error) {
	var ids []string
	for {
		*rest = strings.TrimLeft(*rest, " \t")
		id, err := p.node(rest)
		if err != nil {
			return nil, err
		}
		if id == "" {
			return ids, nil
		}
		ids = append(ids, id)
		r := strings.TrimLeft(*rest, " \t")
		if !strings.HasPrefix(r, "&") {
			return ids, nil
		}
		*rest = r[1:]
	}
}

// shapes are Mermaid's node shapes, longest opener first, as the shape
// each is drawn with.
var shapes = []struct{ open, close, typ string }{
	{"(((", ")))", "ellipse"},
	{"((", "))", "ellipse"},
	{"([", "])", "rectangle"},
	{"[[", "]]", "rectangle"},
	{"[(", ")]", "rectangle"},
	{"{{", "}}", "diamond"},
	{"[/", "/]", "rectangle"},
	{"[/", `\]`, "rectangle"},
	{`[\`, `\]`, "rectangle"},
	{`[\`, "/]", "rectangle"},
	{"(", ")", "rectangle"},
	{"[", "]", "rectangle"},
	{"{", "}", "diamond"},
	{">", "]", "rectangle"},
}

// node reads one node, declaring it if it's new; "" if there's none.
func (p *mparser) node(rest *string) (string, error) {
	r := *rest
	id := reNodeID.FindString(r)
	if id == "" {
		return "", nil
	}
	r = r[len(id):]
	typ, text, has := "", "", false
	if strings.HasPrefix(r, "@{") {
		return "", p.errf("%s@{…}: the new shape syntax isn't read; use %s[label], %s(label), %s{label} or %s((label))", id, id, id, id, id)
	}
	for _, s := range shapes {
		if !strings.HasPrefix(r, s.open) {
			continue
		}
		body := r[len(s.open):]
		end := -1
		if strings.HasPrefix(body, `"`) {
			if q := strings.Index(body[1:], `"`); q >= 0 && strings.HasPrefix(body[q+2:], s.close) {
				end = q + 2
			}
		} else {
			end = strings.Index(body, s.close)
		}
		if end < 0 {
			continue
		}
		typ, text, has = s.typ, label(body[:end]), true
		r = body[end+len(s.close):]
		break
	}
	if i := strings.Index(r, ":::"); i == 0 {
		cls := reNodeID.FindString(r[3:])
		r = r[3+len(cls):]
		p.skip("class")
	}
	*rest = r
	if _, isFrame := p.frames[id]; isFrame {
		if has {
			return "", p.errf("%s is a subgraph, not a node", id)
		}
		return id, nil
	}
	i, seen := p.nodes[id]
	if !seen {
		i = len(p.m.Shapes)
		p.nodes[id] = i
		p.m.Shapes = append(p.m.Shapes, Shape{ID: id, Type: "rectangle", Text: ptr(id)})
	}
	sh := &p.m.Shapes[i]
	if has {
		sh.Type, sh.Text = typ, ptr(text)
	}
	if sh.Frame == nil && len(p.stack) > 0 {
		sh.Frame = ptr(p.stack[0])
	}
	return id, nil
}

func (p *mparser) edge(a, b string, lk mlink) {
	sh := Shape{ID: a + "->" + b, Type: "arrow", From: ptr(a), To: ptr(b)}
	for n := 2; p.taken(sh.ID); n++ {
		sh.ID = fmt.Sprintf("%s->%s-%d", a, b, n)
	}
	if lk.label != "" {
		sh.Text = ptr(lk.label)
	}
	if lk.head != "end" {
		sh.Head = ptr(lk.head)
	}
	if lk.style != "solid" {
		sh.Style = ptr(lk.style)
	}
	p.edges = append(p.edges, sh)
}

func (p *mparser) taken(id string) bool {
	if _, ok := p.nodes[id]; ok {
		return true
	}
	if _, ok := p.frames[id]; ok {
		return true
	}
	for _, e := range p.edges {
		if e.ID == id {
			return true
		}
	}
	return false
}

var reBreak = regexp.MustCompile(`(?i)<br\s*/?>`)

// label is a node's or edge's text as it's shown: unquoted, with <br>
// as a new line and markdown's backticks and stars dropped.
func label(s string) string {
	s = unquote(strings.TrimSpace(s))
	s = strings.Trim(s, "`")
	s = reBreak.ReplaceAllString(s, "\n")
	s = strings.NewReplacer("**", "", "&quot;", `"`, "&amp;", "&", "&lt;", "<", "&gt;", ">", "#quot;", `"`).Replace(s)
	return strings.TrimSpace(s)
}

func unquote(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		return s[1 : len(s)-1]
	}
	return s
}

var reSlug = regexp.MustCompile(`[^\pL\pN]+`)

func slug(s string) string {
	return strings.Trim(reSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}
