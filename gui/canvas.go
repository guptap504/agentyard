package main

// The canvas tab (internal/canvas): each agent's Excalidraw scene, a file
// in its state dir that the agent changes through its canvas_* tools and
// the user here. The daemon owns the file (ui.Backend's CanvasLoad and
// CanvasSave): the app never reads a state dir, so an agent on a linked
// machine has its canvas shown the same way, over the daemon's link. An
// agent's change comes as a progress event with op "canvas", which the
// page follows (it's forwarded as "progress" like the others).

import "github.com/guptap504/agentyard/internal/control"

// CanvasScene is an agent's canvas, for the page.
type CanvasScene struct {
	Agent string `json:"agent"`
	// Scene is the .excalidraw file, made safe to show: deleted elements
	// included, so a merge keeps deletions.
	Scene   string   `json:"scene"`
	Version int64    `json:"version"` // Excalidraw's getSceneVersion of it
	Notes   []string `json:"notes"`   // what was left out to make it safe
}

func canvasScene(sc control.CanvasScene, err error) (CanvasScene, error) {
	if err != nil {
		return CanvasScene{}, err
	}
	return CanvasScene{Agent: sc.Agent, Scene: string(sc.Scene), Version: sc.Version, Notes: sc.Notes}, nil
}

// CanvasLoad reads an agent's canvas (an empty one if it has none yet).
func (s *Service) CanvasLoad(agent string) (CanvasScene, error) {
	return canvasScene(s.b.CanvasLoad(s.ctx, agent))
}

// CanvasSave merges the page's elements (JSON, deleted ones included) and
// its new files (JSON by file id, or "") into the agent's canvas, and
// returns the canvas as merged: it has the agent's changes too.
func (s *Service) CanvasSave(agent, elements, files string) (CanvasScene, error) {
	return canvasScene(s.b.CanvasSave(s.ctx, agent, elements, files))
}
