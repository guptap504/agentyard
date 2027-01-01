package kit

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Column is one of a table's. It shows where the table is at least From wide.
type Column struct {
	Title       string
	Width, From float32 // Width 0: it shares what's left
}

// Cell makes the column's part of a row with fn, which is given its width, if
// there's room for it in a table of size.
func (c Column) Cell(size ui.Reader[ui.Size], fn func(look s.Attr)) {
	look := s.Of(s.Grow(1), s.Basis(0), s.MinWidth(0))
	if c.Width > 0 {
		look = s.Of(s.Width(c.Width), s.NoShrink(true))
	}
	ui.Show(func() bool { return size.Get().Width >= c.From }, func() { fn(look) })
}

// Header is the table's first row: the columns' titles. end is the room that a
// row's buttons take at its end.
func Header(size ui.Reader[ui.Size], columns []Column, end func() float32) {
	ui.Row().Role(ui.RoleRow).Style(Row, Wide, s.NoShrink(true), s.Height(36), s.Gap(12), s.Background(AccentHalf), s.Dynamic(func() s.Attr { return s.Padding(0, 8+end(), 0, 16) })).Children(func() {
		for _, c := range columns {
			c.Cell(size, func(look s.Attr) {
				ui.Text(c.Title).Role(ui.RoleColumnHeader).Style(look, Small, s.FontWeight(s.Medium), s.SingleLine(true))
			})
		}
	})
}
