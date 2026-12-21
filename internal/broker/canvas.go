package broker

// The canvas tools (internal/canvas): the broker reads and writes the
// caller's own canvas, a file in its state dir on this host. The guest
// never writes the file itself: the broker checks and merges every change,
// writing through os.Root, and the app sees it by watching the file.

import (
	"encoding/json"

	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/wire"
)

// CanvasReadResult is canvas_read's answer.
type CanvasReadResult struct {
	Version int64          `json:"version"`
	Text    string         `json:"text,omitempty"`
	Shapes  []canvas.Shape `json:"shapes,omitempty"`
}

// canvasCall runs a canvas tool for caller, on its own canvas.
func (b *Broker) canvasCall(caller, method string, params json.RawMessage) (any, error) {
	b.mu.Lock()
	a := b.agents[caller]
	dir := ""
	if a != nil && a.spec != nil {
		dir = a.spec.StateDir(b.cfg.Dir)
	}
	b.mu.Unlock()
	if dir == "" {
		return nil, toolErr("no local agent %s", caller)
	}
	decode := func(v any) error {
		if len(params) == 0 || string(params) == "null" {
			return nil
		}
		if err := json.Unmarshal(params, v); err != nil {
			return toolErr("invalid arguments: %v", err)
		}
		return nil
	}
	switch method {
	case wire.MethodCanvasRead:
		var p wire.CanvasReadParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		s, err := canvas.Load(dir)
		if err != nil {
			return nil, toolErr("reading your canvas: %v", err)
		}
		r := CanvasReadResult{Version: s.SceneVersion()}
		if p.Format == "json" {
			r.Shapes = s.Shapes()
		} else {
			r.Text = s.Describe()
		}
		return r, nil
	case wire.MethodCanvasWrite:
		var ops canvas.Ops
		if err := decode(&ops); err != nil {
			return nil, err
		}
		var res canvas.Result
		_, err := canvas.Update(dir, func(s *canvas.Scene) error {
			var err error
			res, err = s.Apply(ops, b.clk.Now())
			return err
		})
		if err != nil {
			return nil, toolErr("%v. Nothing was changed: canvas_read shows the canvas as it is", err)
		}
		return res, nil
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}
