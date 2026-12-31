package terminal

import (
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/plugins/terminal/internal/vt"
	"github.com/egoist/mygo/ui"
)

// What assistive technology reads of the view: the screen as the value of
// a read-only text field (accessText), and what new output is read out as
// it arrives (announce).

// announceEvery is how long the view waits before telling screen readers
// what new output drew, so that output faster than they read is one
// telling of its newest lines.
const announceEvery = 500 * time.Millisecond

// announceLines is the most lines of new output one telling reads, and
// announceRunes the most runes of them.
const (
	announceLines = 4
	announceRunes = 200
)

// accessText tells assistive technology what the terminal shows while one
// reads the window: the rows in view as the lines of a read-only,
// multiline text field, the selection where the user made one over them,
// else the cursor where it shows, and each row's box, by which a screen
// reader walks the text by line, word and character.
func (v *view) accessText(t *ui.AccessText) {
	s := v.screen()
	t.Value = s.text
	t.Lines = s.boxes
	t.SelStart, t.SelEnd = s.caret, s.caret
	if s.sel[0] >= 0 {
		t.SelStart, t.SelEnd = s.sel[0], s.sel[1]
	}
}

// accessScreen is the screen as assistive technology reads it: its rows'
// text and where each of them shows, the selection over them in runes of
// the text (-1 for none), and the cursor's place, the text's end when the
// cursor is out of view.
type accessScreen struct {
	text  string
	lines []string
	boxes []ui.AccessTextLine
	sel   [2]int
	caret int
}

// screen returns what the terminal shows as assistive technology reads it,
// read again only since what it shows last changed (accessSeq).
func (v *view) screen() accessScreen {
	if v.accessBuilt == v.accessSeq {
		return v.access
	}
	v.accessBuilt, v.access = v.accessSeq, v.readScreen()
	return v.access
}

// readScreen reads the screen from the view's render state, so assistive
// technology sees the exact frame last painted (including a synchronized
// update held on screen) without copying the terminal again or disturbing
// its dirty state.
func (v *view) readScreen() accessScreen {
	s := accessScreen{sel: [2]int{-1, -1}}
	t := v.t
	t.rmu.Lock()
	rs := t.rs
	if rs == nil || v.cellW == 0 {
		t.rmu.Unlock()
		return s
	}

	cols, _ := rs.Size()
	cursor := rs.Cursor()
	// row is a row of the screen as it reads: its text, where the text
	// starts in the screen's, the offset of the first rune at each of its
	// cells (one past the last), and its selected cells, -1 for none.
	type row struct {
		text       string
		start      int
		cells      []int
		selA, selB int
	}
	var rows []row
	selFirst, selLast, selA, selB := -1, -1, 0, 0
	rs.Rows()
	for y := 0; rs.NextRow(); y++ {
		r := row{selA: -1, cells: make([]int, cols+1)}
		for x := range r.cells {
			r.cells[x] = -1
		}
		if a, b, ok := rs.RowSelection(); ok {
			r.selA, r.selB = a, b
			if selFirst < 0 {
				selFirst, selA = y, a
			}
			selLast, selB = y, b
		}
		cells := rs.RowCells()
		limit := min(len(cells), cols)
		if r.selA >= 0 && r.selB+1 < limit && cells[r.selB+1].Wide == vt.SpacerTail {
			r.selB++
			if y == selLast {
				selB = r.selB
			}
		}
		runes := make([]rune, 0, cols)
		// head is where the last character's runes begin: a wide
		// character's second cell (SpacerTail) reads there, not at the
		// row's start. SpacerHead is padding at the end of a soft-wrapped
		// row after its last character, so it sits past that character's
		// runes.
		head := 0
		for x, c := range cells[:limit] {
			switch c.Wide {
			case vt.SpacerTail:
				r.cells[x] = head
				continue
			case vt.SpacerHead:
				r.cells[x] = len(runes)
				continue
			}
			r.cells[x] = len(runes)
			head = len(runes)
			if c.Grapheme {
				runes = rs.CellGraphemes(x, runes)
			}
			if len(runes) == head { // no cluster: the cell's character, or a blank
				if c.Codepoint != 0 {
					runes = append(runes, c.Codepoint)
				} else {
					runes = append(runes, ' ')
				}
			}
		}
		// The blanks that end a row say nothing; the cells past what its
		// runes took are where the next rune would be, the row's end.
		n := len(runes)
		for n > 0 && runes[n-1] == ' ' {
			n--
		}
		runes = runes[:n]
		r.cells[cols] = n
		for x := cols - 1; x >= 0; x-- {
			if r.cells[x] < 0 || r.cells[x] > r.cells[x+1] {
				r.cells[x] = r.cells[x+1]
			}
		}
		r.text = string(runes)
		rows = append(rows, r)
	}
	t.rmu.Unlock()
	// The blank rows at the screen's foot are no lines to read, but the
	// cursor and a selection can be among them.
	last := -1
	for y, r := range rows {
		if r.text != "" || r.selA >= 0 || cursor.InView && cursor.Y == y {
			last = y
		}
	}
	if last < 0 {
		return s
	}
	rows = rows[:last+1]
	at := func(y, x int) int {
		return rows[y].start + rows[y].cells[min(max(x, 0), cols)]
	}
	total := 0
	var b strings.Builder
	s.lines = make([]string, len(rows))
	for y := range rows {
		if y > 0 {
			b.WriteByte('\n')
			total++
		}
		rows[y].start = total
		b.WriteString(rows[y].text)
		s.lines[y] = rows[y].text
		total += utf8.RuneCountInString(rows[y].text)
	}
	s.text = b.String()
	if selFirst >= 0 {
		s.sel = [2]int{at(selFirst, selA), at(selLast, selB+1)}
	}
	if cursor.InView {
		x := cursor.X
		if cursor.WideTail && x > 0 {
			x-- // the wide character the cursor is on the second half of
		}
		s.caret = at(cursor.Y, x)
	} else {
		s.caret = total
	}
	if v.scale > 0 && v.cellH > 0 {
		cw, ch := float32(v.cellW)/v.scale, float32(v.cellH)/v.scale
		ox := float32(v.ox) / v.scale
		oy := (float32(v.oy) + float32(math.Round(float64(v.pull*v.scale)))) / v.scale
		s.boxes = make([]ui.AccessTextLine, len(rows))
		for y := range rows {
			s.boxes[y] = ui.AccessTextLine{Line: y, Bounds: ui.Rect{X: ox, Y: oy + float32(y)*ch, W: float32(cols) * cw, H: ch}}
		}
	}
	return s
}

// scheduleAnnounce has screen readers told of new output in a moment: at
// most one telling every announceEvery, that output faster than they read
// is coalesced into.
func (v *view) scheduleAnnounce() {
	if v.announceTimer != nil {
		return
	}
	v.announceTimer = v.c.After(announceEvery, func() {
		v.announceTimer = nil
		v.announce()
	})
}

// announce tells screen readers what new output drew on the screen. A
// viewport scrolled into the scrollback is left alone, as the user is
// reading elsewhere, and so is the alternate screen, which full-screen
// programs redraw whole: neither is read at all, that a program of the
// kind costs nothing and the screen it leaves is told only by what comes
// after it.
func (v *view) announce() {
	t := v.t
	if v.c == nil || !v.root.Valid() {
		return
	}
	t.mu.Lock()
	live := t.term != nil && t.term.AtBottom() && !t.term.AltScreen()
	t.mu.Unlock()
	if !live {
		return
	}
	s := v.screen()
	if what := announceDelta(v.announced, s.lines); what != "" {
		v.c.Announce(what)
	}
	v.announced = append(v.announced[:0], s.lines...)
}

// announceDelta returns the lines of cur that old does not have: what a
// scroll brought at the screen's foot or a command printed, capped at what
// is worth reading out; "" when there is nothing to say.
func announceDelta(old, cur []string) string {
	// The blank line the cursor waits on says nothing, on either screen.
	for len(old) > 0 && strings.TrimSpace(old[len(old)-1]) == "" {
		old = old[:len(old)-1]
	}
	for len(cur) > 0 && strings.TrimSpace(cur[len(cur)-1]) == "" {
		cur = cur[:len(cur)-1]
	}
	if len(cur) == 0 {
		return ""
	}
	kept := 0
	for kept < len(old) && kept < len(cur) && old[kept] == cur[kept] {
		kept++
	}
	added := cur[kept:]
	if kept < len(old) {
		added = nil
		// The screen may hold fewer lines than it did: cleared, a window
		// shrunk, an alternate screen left. A scroll drops the oldest rows,
		// keeping the rest at the top.
		for drop := max(1, len(old)-len(cur)); drop < len(old); drop++ {
			if slices.Equal(old[drop:], cur[:len(old)-drop]) {
				added = cur[len(old)-drop:]
				break
			}
		}
		if added == nil {
			// No scroll: lines changed where they were. What is between
			// those that stayed, at the top and at the foot.
			tail := 0
			for tail < len(old)-kept && tail < len(cur)-kept && old[len(old)-1-tail] == cur[len(cur)-1-tail] {
				tail++
			}
			added = cur[kept : len(cur)-tail]
		}
	}
	if len(added) > announceLines {
		added = added[len(added)-announceLines:]
	}
	what := strings.Join(added, "\n")
	if r := []rune(what); len(r) > announceRunes {
		what = "…" + string(r[len(r)-announceRunes:])
	}
	if strings.TrimSpace(what) == "" {
		return ""
	}
	return what
}
