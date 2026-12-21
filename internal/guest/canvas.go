package guest

import "github.com/guptap504/agentyard/internal/wire"

// canvasInstructions are added to the server instructions.
const canvasInstructions = ` You also have a canvas: an Excalidraw whiteboard the user sees as a tab beside your terminal, and draws on too. ` +
	`Use canvas_read to see it (the user may have changed it since you last looked) and canvas_write to sketch architecture, plans and flows there when a picture helps.`

// canvasTools are canvas_read and canvas_write, on the caller's own
// canvas. The broker gets the arguments as they are.
func canvasTools() []toolDef {
	def := adminDef()
	num := func(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }
	shape := obj(map[string]any{
		"id":        str("The element's id: short and meaningful (api, db, a1). Arrows name shapes by it."),
		"type":      map[string]any{"type": "string", "enum": []string{"rectangle", "ellipse", "diamond", "text", "arrow", "line", "frame"}, "description": "What it is. Needed to add; an update can't change it."},
		"x":         num("Left edge, in canvas pixels (x grows right). Default when adding: below what's there."),
		"y":         num("Top edge (y grows down)."),
		"w":         num("Width. Default: fits the text (shapes at least 160x80; frames 400x300)."),
		"h":         num("Height."),
		"text":      str("A shape's or arrow's label (centred in it), a text element's text, or a frame's name. \"\" removes a label."),
		"from":      str("For an arrow: the id of the shape it starts at. With to, it's drawn edge to edge and follows the shapes when they move."),
		"to":        str("For an arrow: the id of the shape it points to."),
		"points":    map[string]any{"type": "array", "items": map[string]any{"type": "array", "items": map[string]any{"type": "number"}, "minItems": 2, "maxItems": 2}, "description": "For an unbound arrow or a line: [[0,0],[dx,dy],…], relative to x, y."},
		"fill":      str("Background colour, e.g. #a5d8ff (blue), #b2f2bb (green), #ffd8a8 (orange), #ffc9c9 (red), #fff3bf (yellow), #d0bfff (purple)."),
		"stroke":    str("Line and text colour. Default #1e1e1e."),
		"style":     map[string]any{"type": "string", "enum": []string{"solid", "dashed", "dotted"}, "description": "Line style."},
		"font_size": num("Text size (default 20; 16 at least, 28 for titles)."),
		"frame":     str("The id of the frame it belongs to (\"\" takes it out)."),
		"link":      str("An http(s) link the user can open from it."),
	}, "id")
	write := func(td toolDef) toolDef {
		td.lost = func(string) string {
			return "The change may or may not have been made. Once the broker is back (in a few seconds), canvas_read shows whether it was, before trying again."
		}
		return td
	}
	return []toolDef{
		def(wire.MethodCanvasRead, "Read your canvas",
			"Read your canvas, the Excalidraw whiteboard the user sees as a tab beside your terminal: what's on it, the user's drawing as well as yours. "+
				"format text (the default) is a line a shape: type, id, label, place and size, and arrows as from -> to. format json is the shapes "+
				"as canvas_write takes them. Labels are part of their shape, not elements of their own. version changes with every change, the user's too.",
			obj(map[string]any{"format": map[string]any{"type": "string", "enum": []string{"text", "json"}, "description": "text (default) or json."}}), true, false),
		write(def(wire.MethodCanvasWrite, "Draw on your canvas",
			"Change your canvas, which the user sees live and may be editing: delete, then add, then update shapes, in one step. "+
				"Add shapes with a label in text rather than separate text elements, and connect them with arrows from/to their ids: agentyard draws "+
				"the arrows edge to edge and keeps the labels centred. Leave 40 or more pixels between shapes. An update changes only the fields it gives; "+
				"moving a shape moves its label and arrows. Deleting a shape deletes its label and unbinds its arrows; ids are never reused. "+
				"Read the canvas first if the user may have changed it: the last change to an element wins.",
			obj(map[string]any{
				"clear":  boolean("Delete everything on the canvas first (the user's drawing too: only when asked)."),
				"delete": arr("Ids of elements to delete."),
				"add":    map[string]any{"type": "array", "items": shape, "description": "Shapes to add (type is needed)."},
				"update": map[string]any{"type": "array", "items": shape, "description": "Shapes to change, by id: only the fields given change."},
			}), false, false)),
	}
}
