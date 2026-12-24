// Package icon has the app's icons: Lucide's, by their Lucide names, and
// agentyard's own. Show one with ui.Icon, in the text's colour, or with the
// kit's parts, which take one.
package icon

import "github.com/egoist/mygo/ui"

// parse makes an icon as Lucide draws them: a 24 grid, round strokes of 2.
func parse(shapes string) *ui.SVG {
	return ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">` + shapes + `</svg>`))
}
