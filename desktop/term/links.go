package term

// Finding the link under the pointer. The terminal finds one that stands on
// its row, or that it wrapped itself. Coding agents lay out their text
// themselves, so a long path comes in pieces: each on a row of its own, with
// an indent, cut at the width of the text (Claude Code) or after a - or / or .
// before it (Codex, OpenCode), and beside borders and panels. testdata/links has
// their screens as they print them.
//
// Nothing says for sure whether the next row goes on with a path or with the
// sentence. So a link may have other readings (Link.Or): whoever opens it
// takes the first that is there.

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/guptap504/agentyard/desktop/links"
)

// Link is a link or path that was clicked, as printed: :12:5 after it is a
// place in the file, however the program wrote it.
type Link struct {
	Text string
	Or   []string // what else may have been meant, if Text isn't there
	Dir  string   // the program's folder, "" if it isn't known
}

// screen is what's read of the terminal.
type screen interface {
	Size() (cols, rows int)
	RowText(row int) (string, []int)
	Wraps(row int) bool
	Hyperlink(col, row int) string
}

// linkAt is the terminal's LinkAt.
func (t *Terminal) linkAt(s terminal.LinkScreen, col, row int) (terminal.Link, bool) {
	l, or, spans := find(s, col, row)
	if l == "" {
		return terminal.Link{}, false
	}
	t.found = Link{Text: l, Or: or}
	return terminal.Link{Text: l, Spans: spans}, true
}

// link is what the terminal says was clicked, with what linkAt knew of it.
func (t *Terminal) link(text string) Link {
	l := Link{Text: text}
	if t.found.Text == text {
		l = t.found
	}
	l.Dir = t.term.Dir()
	return l
}

// piece is a stretch of a row: what's between borders, or wide gaps.
type piece struct {
	row, x0, x1 int    // its cells
	text        []rune // without blanks at its ends
	cols        []int  // each rune's column
	edge        int    // where the room for it ends, as far as the row tells
}

// borders are what programs draw beside and around text.
func border(r rune) bool { return r >= 0x2500 && r <= 0x259f || r == '⎿' || r == '⏺' }

// gap is how many blanks set two things on a row apart.
const gap = 3

// pieces are row's. whole takes it as one, with its indent: the terminal
// wrapped it.
func pieces(s screen, row int, whole bool) []piece {
	text, cols := s.RowText(row)
	width, _ := s.Size()
	rs := []rune(text)
	if len(rs) == 0 || len(rs) != len(cols) {
		return nil
	}
	cut := func(a, b int) piece {
		x1 := width
		if b < len(rs) {
			x1 = cols[b]
		}
		return piece{row: row, x0: cols[a], x1: x1, text: rs[a:b], cols: cols[a:b], edge: width}
	}
	if whole {
		return []piece{cut(0, len(rs))}
	}
	var out []piece
	for i := 0; i < len(rs); {
		if unicode.IsSpace(rs[i]) || border(rs[i]) {
			if border(rs[i]) && len(out) > 0 && out[len(out)-1].edge == width {
				out[len(out)-1].edge = cols[i]
			}
			i++
			continue
		}
		end, blanks := i, 0
		j := i
		for ; j < len(rs) && blanks < gap && !border(rs[j]); j++ {
			if blanks++; !unicode.IsSpace(rs[j]) {
				end, blanks = j+1, 0
			}
		}
		if n := len(out); n > 0 && out[n-1].edge == width {
			out[n-1].edge = cols[i]
		}
		out = append(out, cut(i, end))
		i = end
	}
	return out
}

// beside is the piece of row that goes on with p, or that p goes on with: the
// one that shares the most columns with it.
func beside(s screen, row int, p piece) (piece, bool) {
	var best piece
	most := 0
	for _, q := range pieces(s, row, false) {
		if n := min(p.x1, q.x1) - max(p.x0, q.x0); n > most {
			best, most = q, n
		}
	}
	return best, most > 0
}

// joint is what's between two pieces on rows that follow each other.
type joint int

const (
	apart   joint = iota // another text, or the next word
	joined               // the same word goes on
	likely               // it probably does
	hardly               // it may, though it looks like the next word
	spaced               // a quoted name goes on after its space
	wrapped              // the terminal broke the row: it's one
)

var (
	// extension is one that a break after its dot left on the next row.
	extension = regexp.MustCompile(`^[A-Za-z0-9]{1,5}(?:[^\pL\pN/._-]|$)`)
	digits    = regexp.MustCompile(`^\d+(?:[^\pL\pN]|$)`)
	// chunk is what of a word can't be cut: some cut no / before a digit.
	chunk = regexp.MustCompile(`^(?:[^-/?]|/\d)*[-/?]?`)
	// justWord is an ordinary word.
	justWord = regexp.MustCompile(`^\(?\pL[\pL'’]*[,.;:!?)]*$`)
)

// first and last are a piece's outer words.
func first(p piece) string {
	w, _, _ := strings.Cut(string(p.text), " ")
	return w
}

func last(p piece) string {
	t := string(p.text)
	return t[strings.LastIndexByte(t, ' ')+1:]
}

// between says how p goes on with q, on the next row.
func between(s screen, p, q piece) joint {
	w, next := strings.TrimLeft(last(p), "([{<\"'`*“‘"), first(q)
	if w == "" || next == "" {
		return apart
	}
	web := strings.Contains(w, "://")
	if !web && !strings.ContainsAny(w, `/\`) {
		return openQuote(p, q)
	}
	end := p.cols[len(p.cols)-1] + 1
	// How far the text goes here: the longest of the rows around.
	far := max(end, q.cols[len(q.cols)-1]+1)
	for r := p.row - 8; r <= q.row+8; r++ {
		if r == p.row || r == q.row {
			continue
		}
		if o, ok := beside(s, r, p); ok && o.x1 <= p.edge {
			far = max(far, o.x1)
		}
	}
	if end < min(40, far) { // no text is this narrow: a list
		return openQuote(p, q)
	}
	done := !web && links.Whole.MatchString(w)
	// Cut where the width ended.
	full := end >= p.edge-2 || end >= far && p.cols[0] == q.cols[0] && len(w) >= 40 && len(w) >= len(p.text)-2
	if full {
		switch {
		case !web && links.Start.MatchString(next) && (done || !strings.HasPrefix(next, "/") || sameStart(w, next)):
			return openQuote(p, q)
		case web && links.Start.MatchString(next) && !strings.HasPrefix(next, "/"):
			return apart
		case done:
			return hardly
		}
		return likely
	}
	// Cut after a mark, as the rest up to the next one had no room.
	if end+utf8.RuneCountInString(chunk.FindString(next)) < far {
		return openQuote(p, q)
	}
	switch w[len(w)-1] {
	case '-':
		if !links.Start.MatchString(next) {
			return joined
		}
	case '/', '\\':
		if links.Start.MatchString(next) {
			break
		}
		if justWord.MatchString(next) {
			return hardly
		}
		return likely
	case '.':
		if !links.Start.MatchString(next) && extension.MatchString(next) {
			if links.Whole.MatchString(w + strings.TrimRight(next, ",;.:!?)")) {
				return likely
			}
			return hardly
		}
	case ':':
		if digits.MatchString(next) {
			return likely
		}
	case '?', '&', '=', '#', '%', '_', '+':
		if !links.Start.MatchString(next) { // a link's, which may have begun rows before
			return likely
		}
	}
	return openQuote(p, q)
}

// sameStart says that two paths have their first folder in common, as those
// of a list.
func sameStart(a, b string) bool {
	top := func(p string) string {
		p, _, _ = strings.Cut(strings.TrimPrefix(p, "/"), "/")
		return p
	}
	return top(a) == top(b)
}

// openQuote says whether the next row goes on with a name that has a space,
// in quotes that this one opened.
func openQuote(p, q piece) joint {
	t := string(p.text)
	for _, m := range links.Quotes {
		i := strings.LastIndex(t, m[0])
		if i < 0 || m[0] == m[1] && strings.Count(t, m[0])%2 == 0 || strings.Contains(t[i+len(m[0]):], m[1]) && m[0] != m[1] {
			continue
		}
		if links.Start.MatchString(t[i+len(m[0]):]) && strings.Contains(string(q.text), m[1]) {
			return spaced
		}
	}
	return apart
}

// most is how many rows one link takes at most, up and down from a click.
const most = 12

// find is the link at a cell: its text, what else it may be, and its cells. ""
// leaves it to the terminal, as a hyperlink, whose text may be anything.
func find(s screen, col, row int) (string, []string, []terminal.LinkSpan) {
	cols, rows := s.Size()
	if col < 0 || col >= cols || row < 0 || row >= rows || s.Hyperlink(col, row) != "" {
		return "", nil, nil
	}
	soft := func(r int) bool { return r >= 0 && r < rows-1 && s.Wraps(r) }
	var at piece
	for _, p := range pieces(s, row, soft(row) || soft(row-1)) {
		if p.x0 <= col && col < p.x1 {
			at = p
		}
	}
	if at.text == nil {
		return "", nil, nil
	}
	ps, js := []piece{at}, []joint(nil)
	for len(ps) < most && ps[0].row > 0 {
		p, j := step(s, ps[0], -1, soft)
		if j == apart {
			break
		}
		ps, js = slices.Insert(ps, 0, p), slices.Insert(js, 0, j)
	}
	for n := len(ps) + most; len(ps) < n && ps[len(ps)-1].row < rows-1; {
		p, j := step(s, ps[len(ps)-1], 1, soft)
		if j == apart {
			break
		}
		ps, js = append(ps, p), append(js, j)
	}
	// Each reading takes the joints that are at least so sure.
	var got string
	var or []string
	var spans []terminal.LinkSpan
	for n, sure := range [][]joint{{joined, likely, spaced}, {joined, likely, hardly, spaced}, {joined, spaced}, {}} {
		l := layout(ps, js, sure)
		i := l.index(col, row)
		if i < 0 {
			continue
		}
		text, more, a, b := links.At(l.text, i)
		if text == "" && n == 0 {
			break // a word that could hardly be the end of a path
		} else if text == "" {
			continue
		}
		if got == "" {
			got, spans = text, l.spans(a, b)
		} else if text != got && !slices.Contains(or, text) {
			or = append(or, text)
		}
		for _, m := range more {
			if m != got && !slices.Contains(or, m) {
				or = append(or, m)
			}
		}
	}
	return got, or, spans
}

// step is the piece after p, or with by -1 before it, and what's between.
func step(s screen, p piece, by int, soft func(int) bool) (piece, joint) {
	upper := min(p.row, p.row+by)
	if soft(upper) {
		if q := pieces(s, p.row+by, true); len(q) > 0 {
			return q[0], wrapped
		}
		return piece{}, apart
	}
	q, ok := beside(s, p.row+by, p)
	if soft(p.row+by) || soft(p.row+by-1) { // a row that the terminal wrapped
		if w := pieces(s, p.row+by, true); len(w) > 0 {
			q, ok = w[0], true
		}
	}
	if !ok {
		return piece{}, apart
	}
	a, b := trim(p), trim(q)
	if by < 0 {
		a, b = b, a
	}
	if len(a.text) == 0 || len(b.text) == 0 {
		return piece{}, apart
	}
	return q, between(s, a, b)
}

// trim is p without the blanks that a wrapped row was taken with.
func trim(p piece) piece {
	for len(p.text) > 0 && unicode.IsSpace(p.text[0]) {
		p.text, p.cols = p.text[1:], p.cols[1:]
	}
	for n := len(p.text); n > 0 && unicode.IsSpace(p.text[n-1]); n-- {
		p.text, p.cols = p.text[:n-1], p.cols[:n-1]
	}
	if len(p.cols) > 0 {
		p.x0 = p.cols[0]
	}
	return p
}

// laid is pieces as one text, each rune with its cell; a rune that stands for
// the end of a row has none.
type laid struct {
	text  []rune
	cells []terminal.LinkSpan
}

func layout(ps []piece, js []joint, sure []joint) laid {
	var l laid
	for i, p := range ps {
		if i > 0 && js[i-1] != wrapped {
			switch j := js[i-1]; {
			case !slices.Contains(sure, j):
				l.add('\n', terminal.LinkSpan{Row: -1})
			case j == spaced:
				l.add(' ', terminal.LinkSpan{Row: -1})
			}
		}
		for k, r := range p.text {
			x1 := p.x1
			if k+1 < len(p.cols) {
				x1 = p.cols[k+1]
			}
			l.add(r, terminal.LinkSpan{Row: p.row, Col0: p.cols[k], Col1: x1})
		}
	}
	return l
}

func (l *laid) add(r rune, at terminal.LinkSpan) {
	l.text, l.cells = append(l.text, r), append(l.cells, at)
}

func (l laid) index(col, row int) int {
	return slices.IndexFunc(l.cells, func(c terminal.LinkSpan) bool { return c.Row == row && c.Col0 <= col && col < c.Col1 })
}

func (l laid) spans(a, b int) (out []terminal.LinkSpan) {
	for _, c := range l.cells[a:b] {
		if n := len(out); c.Row < 0 {
			continue
		} else if n > 0 && out[n-1].Row == c.Row {
			out[n-1].Col1 = c.Col1
		} else {
			out = append(out, c)
		}
	}
	return out
}
