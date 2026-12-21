package guest

import "github.com/guptap504/agentyard/internal/wire"

// canvasInstructions are added to the server instructions.
const canvasInstructions = ` You also have a canvas, an Excalidraw whiteboard the user sees as a tab beside your terminal and draws on too: ` +
	`explain architecture, flows and plans there with a diagram (canvas_write takes a Mermaid flowchart, or shapes and arrows, and lays them out), and canvas_read it to see the user's changes.`

// canvasTools are canvas_read and canvas_write, on the caller's own
// canvas. The broker gets the arguments as they are.
func canvasTools() []toolDef {
	def := adminDef()
	num := func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	enum := func(desc string, vals ...string) map[string]any {
		return map[string]any{"type": "string", "enum": vals, "description": desc}
	}
	shape := obj(map[string]any{
		"id":        str("The element's id: short and meaningful (api, db). Arrows name shapes by it."),
		"type":      enum("What it is (default: arrow with from/to, else rectangle); an update can't change it.", "rectangle", "ellipse", "diamond", "text", "arrow", "line", "frame"),
		"x":         num("Left edge, in canvas pixels (x grows right). Leave x and y out to have it laid out with the others."),
		"y":         num("Top edge (y grows down)."),
		"w":         num("Width. Default: fits the text (a frame: fits its shapes)."),
		"h":         num("Height."),
		"text":      str("A shape's or arrow's label (centred in it), a text element's text, or a frame's name. \"\" removes a label."),
		"from":      str("For an arrow: the id of the shape it starts at. It's bound to its shapes and follows them when they move."),
		"to":        str("For an arrow: the id of the shape it points to."),
		"head":      enum("For an arrow: its heads (default end).", "end", "start", "both", "none"),
		"points":    map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2}, "description": "For an unbound arrow or a line: [[0,0],[dx,dy],…], relative to x, y."},
		"fill":      str("Background colour: #a5d8ff blue, #b2f2bb green, #ffd8a8 orange, #ffc9c9 red, #fff3bf yellow, #d0bfff purple."),
		"stroke":    str("Line and text colour. Default #1e1e1e."),
		"style":     enum("Line style.", "solid", "dashed", "dotted"),
		"font_size": num("Text size (default 20; 28 for titles)."),
		"frame":     str("The id of the frame it's in, e.g. a service boundary (\"\" takes it out). Frames don't nest."),
		"link":      str("An http(s) link the user can open from it."),
	}, "id")
	// bare is a schema without its properties' descriptions: update's
	// shapes are add's, described once.
	bare := func(o map[string]any) map[string]any {
		out := map[string]any{}
		for k, v := range o {
			out[k] = v
		}
		props := map[string]any{}
		for k, v := range o["properties"].(map[string]any) {
			p := map[string]any{}
			for pk, pv := range v.(map[string]any) {
				if pk != "description" {
					p[pk] = pv
				}
			}
			props[k] = p
		}
		out["properties"] = props
		return out
	}
	write := func(td toolDef) toolDef {
		td.lost = func(string) string {
			return "The change may or may not have been made. Once the broker is back (in a few seconds), canvas_read shows whether it was, before trying again."
		}
		return td
	}
	return []toolDef{
		def(wire.MethodCanvasRead, "Read your canvas",
			"Read your canvas, the whiteboard beside your terminal, the user's drawing as well as yours: a line a shape (type, id, label, place, size), "+
				"a frame's shapes indented under it, then the arrows as from -> to. format json is the shapes as canvas_write takes them. "+
				"version changes with every change, the user's too.",
			obj(map[string]any{"format": enum("text (default) or json.", "text", "json")}), true, false),
		write(def(wire.MethodCanvasWrite, "Draw on your canvas",
			"Draw on your canvas, which the user sees live and may be editing: the place to explain architecture or a flow with a diagram. "+
				"Easiest is mermaid, a flowchart (flowchart LR, A[Web] -->|HTTPS| B[API], subgraph backend … end): its nodes, edges and subgraphs "+
				"become shapes, bound arrows and frames, laid out for you. Or add shapes with their labels in text, arrows from/to their ids, and "+
				"frame for the frame they're in; leave out x and y and they're laid out too. One step does clear, delete, add (mermaid's first), "+
				"then update; on an error nothing changes. An update changes only the fields it gives, and moving a shape moves its label and arrows. "+
				"Read first if the user may have changed it: the last change to an element wins.",
			obj(map[string]any{
				"mermaid":   str("A Mermaid flowchart to draw (flowchart or graph, TD or LR…): nodes, edges with labels, subgraphs, style fill."),
				"direction": enum("Which way what's laid out flows (default down; mermaid's own otherwise).", "down", "right", "up", "left"),
				"clear":     boolean("Delete everything on the canvas first (the user's drawing too: only when asked, or to redraw your diagram)."),
				"delete":    arr("Ids of elements to delete (an id may be used again)."),
				"add":       map[string]any{"type": "array", "items": shape, "description": "Shapes to add."},
				"update":    map[string]any{"type": "array", "items": bare(shape), "description": "Shapes to change, by id, with add's fields: only the fields given change."},
			}), false, false)),
	}
}
