package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/guptap504/agentyard/internal/control"
)

// canvaser is a daemon connection that reads and saves canvases.
type canvaser interface {
	Canvas(ctx context.Context, p control.CanvasParams) (control.CanvasScene, error)
}

func (b *uiBackend) canvas(ctx context.Context, p control.CanvasParams) (control.CanvasScene, error) {
	src, err := b.src(ctx)
	if err != nil {
		return control.CanvasScene{}, err
	}
	c, ok := src.(canvaser)
	if !ok {
		return control.CanvasScene{}, errors.New("this daemon can't show canvases: agentyard daemon restart")
	}
	sc, err := c.Canvas(ctx, p)
	if err != nil && strings.Contains(err.Error(), "unknown method "+control.MethodCanvas) {
		return sc, errors.New("the daemon is older than this app and has no canvases: restart it (agentyard daemon restart; agents keep running)")
	}
	return sc, err
}

func (b *uiBackend) CanvasLoad(ctx context.Context, agent string) (control.CanvasScene, error) {
	return b.canvas(ctx, control.CanvasParams{Action: control.CanvasLoad, Agent: agent})
}

func (b *uiBackend) CanvasSave(ctx context.Context, agent, elements, files string) (control.CanvasScene, error) {
	p := control.CanvasParams{Action: control.CanvasSave, Agent: agent, Elements: json.RawMessage(elements)}
	if files != "" {
		p.Files = json.RawMessage(files)
	}
	if !json.Valid(p.Elements) || (p.Files != nil && !json.Valid(p.Files)) {
		return control.CanvasScene{}, errors.New("the canvas sent isn't JSON")
	}
	return b.canvas(ctx, p)
}
