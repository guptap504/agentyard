package broker

// The canvas tools (internal/canvas): the broker reads and writes the
// caller's own canvas, a file in its state dir on this host, and the app's
// copy through the daemon (CanvasLoad, CanvasSave). The guest never gets
// a path: the broker checks and merges every change, writing through
// os.Root under the canvas's lock, and the app hears of an agent's change
// as a progress event (op canvas), which is also its Activity entry.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/audit"
	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/wire"
)

// CanvasReadResult is canvas_read's answer.
type CanvasReadResult struct {
	Version int64          `json:"version"`
	Text    string         `json:"text,omitempty"`
	Shapes  []canvas.Shape `json:"shapes,omitempty"`
}

// canvasDir is where addr's canvas is: its state dir on this host.
func (b *Broker) canvasDir(addr string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a := b.agents[addr]
	if a == nil || a.spec == nil {
		return "", fmt.Errorf("no local agent %s", addr)
	}
	if a.worker != nil {
		return "", fmt.Errorf("%s is a worker: it has no canvas", addr)
	}
	return a.spec.StateDir(b.cfg.Dir), nil
}

// CanvasLoad is addr's canvas as it is (an empty one if it has none yet).
func (b *Broker) CanvasLoad(addr string) (*canvas.Scene, error) {
	dir, err := b.canvasDir(addr)
	if err != nil {
		return nil, err
	}
	return canvas.Load(dir)
}

// CanvasSave merges the app's elements and new image files into addr's
// canvas, and returns it as merged: the agent's changes are in it too.
// Files that aren't raster images are left out.
func (b *Broker) CanvasSave(addr string, els []canvas.Element, files map[string]any) (*canvas.Scene, error) {
	dir, err := b.canvasDir(addr)
	if err != nil {
		return nil, err
	}
	if len(els) > canvas.MaxElements {
		return nil, fmt.Errorf("%d elements, more than the %d a canvas may have", len(els), canvas.MaxElements)
	}
	in := &canvas.Scene{Files: files}
	in.Sanitize() // drops files that aren't raster data URLs; elements stay as they are
	return canvas.Update(dir, func(sc *canvas.Scene) error {
		sc.Elements = canvas.Merge(sc.Elements, els)
		if sc.Files == nil {
			sc.Files = map[string]any{}
		}
		for id, f := range in.Files {
			if _, ok := sc.Files[id]; !ok {
				sc.Files[id] = f
			}
		}
		return nil
	})
}

// canvasCall runs a canvas tool for caller, on its own canvas.
func (b *Broker) canvasCall(caller, method string, params json.RawMessage) (any, error) {
	dir, err := b.canvasDir(caller)
	if err != nil {
		return nil, toolErr("%v", err)
	}
	// A field the tool doesn't have is refused, not dropped: a write
	// with "label" for "text" would otherwise draw empty boxes.
	decode := func(v any) error {
		if len(params) == 0 || string(params) == "null" {
			return nil
		}
		d := json.NewDecoder(bytes.NewReader(params))
		d.DisallowUnknownFields()
		if err := d.Decode(v); err != nil {
			return toolErr("invalid arguments: %v (canvas_write's schema has the fields)", strings.TrimPrefix(err.Error(), "json: "))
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
		sc, err := canvas.Update(dir, func(s *canvas.Scene) error {
			var err error
			res, err = s.Apply(ops, b.clk.Now())
			return err
		})
		if err != nil {
			return nil, toolErr("%v. Nothing was changed: canvas_read shows the canvas as it is", err)
		}
		b.canvasWritten(caller, ops.Clear, res, sc)
		return res, nil
	}
	return nil, &wire.Error{Code: wire.CodeMethodNotFound, Message: "unknown method " + method}
}

// canvasWritten records an agent's write: an audit entry, and a progress
// event that's its Activity line and tells the app to show the change.
// It notifies no one.
func (b *Broker) canvasWritten(addr string, cleared bool, res canvas.Result, sc *canvas.Scene) {
	did := canvasDid(cleared, res, sc)
	detail := map[string]any{"version": res.Version, "added": len(res.Added), "updated": len(res.Updated), "deleted": len(res.Deleted)}
	b.mu.Lock()
	b.audit(audit.Entry{Kind: "canvas_write", Agent: addr, Detail: map[string]any{"did": did, "version": res.Version,
		"added": len(res.Added), "updated": len(res.Updated), "deleted": len(res.Deleted), "cleared": cleared}})
	b.mu.Unlock()
	b.note(addr, progress.OpCanvas, progress.StepCanvas, did, detail)
}

// canvasDid is a write in words: "drew 4 shapes and 3 arrows on its
// canvas".
func canvasDid(cleared bool, res canvas.Result, sc *canvas.Scene) string {
	shapes, arrows := 0, 0
	for _, id := range res.Added {
		if e, ok := sc.Get(id); ok && (e.Type() == "arrow" || e.Type() == "line") {
			arrows++
		} else {
			shapes++
		}
	}
	n := func(k int, what string) string {
		if k == 1 {
			return "1 " + what
		}
		return fmt.Sprintf("%d %ss", k, what)
	}
	var parts []string
	if cleared {
		parts = append(parts, "cleared")
	}
	switch {
	case shapes > 0 && arrows > 0:
		parts = append(parts, "drew "+n(shapes, "shape")+" and "+n(arrows, "arrow"))
	case shapes > 0:
		parts = append(parts, "drew "+n(shapes, "shape"))
	case arrows > 0:
		parts = append(parts, "drew "+n(arrows, "arrow"))
	}
	if k := len(res.Updated); k > 0 {
		parts = append(parts, "changed "+n(k, "shape"))
	}
	if k := len(res.Deleted); k > 0 {
		parts = append(parts, "erased "+n(k, "shape"))
	}
	if len(parts) == 0 {
		return "looked at its canvas and changed nothing"
	}
	s := strings.Join(parts, ", ")
	if i := strings.LastIndex(s, ", "); i >= 0 {
		and := " and " // "drew 2 shapes, and changed 1" when a part has its own and
		if strings.Contains(s[:i], " and ") {
			and = ", and "
		}
		s = s[:i] + and + s[i+2:]
	}
	if cleared && len(parts) == 1 {
		return "cleared its canvas"
	}
	return s + " on its canvas"
}
