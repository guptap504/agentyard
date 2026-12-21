package control

import (
	"context"
	"encoding/json"
	"fmt"
)

// MethodCanvas reads or changes an agent's canvas for a UI: CanvasParams
// → CanvasScene (a Canvaser daemon only). The daemon owns the file: a UI
// never touches an agent's state dir itself, and an agent on a linked
// host has its canvas there, reached over the link.
const MethodCanvas = "canvas"

// Canvas actions.
const (
	CanvasLoad = "load" // the scene as it is
	CanvasSave = "save" // merge Elements and Files into it, and return it merged
)

// CanvasParams is one canvas call.
type CanvasParams struct {
	Action string `json:"action"`
	Agent  string `json:"agent"`
	// Elements are the UI's Excalidraw elements, deleted ones included
	// (a save); Files its new image files, by id.
	Elements json.RawMessage `json:"elements,omitempty"`
	Files    json.RawMessage `json:"files,omitempty"`
}

// CanvasScene is an agent's canvas as a UI shows it.
type CanvasScene struct {
	Agent string `json:"agent"`
	// Scene is the .excalidraw file, made safe to show (canvas.Sanitize),
	// deleted elements included so that a merge keeps deletions.
	Scene   json.RawMessage `json:"scene"`
	Version int64           `json:"version"` // Excalidraw's getSceneVersion of it
	Notes   []string        `json:"notes,omitempty"`
}

// Canvaser is a daemon that reads and changes its agents' canvases, and a
// linked host's (asked over the link).
type Canvaser interface {
	Canvas(ctx context.Context, p CanvasParams) (CanvasScene, error)
}

func handleCanvas(ctx context.Context, d Daemon, decode func(any) error) (any, error) {
	c, ok := d.(Canvaser)
	if !ok {
		return nil, fmt.Errorf("unknown method %s", MethodCanvas)
	}
	var p CanvasParams
	if err := decode(&p); err != nil {
		return nil, err
	}
	return c.Canvas(ctx, p)
}

// Canvas runs a canvas call.
func (c *Client) Canvas(ctx context.Context, p CanvasParams) (CanvasScene, error) {
	var r CanvasScene
	err := c.call(ctx, MethodCanvas, p, &r)
	return r, err
}
