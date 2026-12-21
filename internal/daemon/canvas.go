package daemon

// An agent's canvas, for the app (control.MethodCanvas): the broker reads
// and merges the file in the agent's state dir here, and an agent on a
// linked host has its canvas there, which its daemon reads for us over
// the link. A UI never touches a state dir itself.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/control"
)

var _ control.Canvaser = (*Daemon)(nil)

// Canvas loads or saves an agent's canvas.
func (d *Daemon) Canvas(ctx context.Context, p control.CanvasParams) (control.CanvasScene, error) {
	if host, name, ok := d.remoteAgent(p.Agent); ok {
		addr := p.Agent
		p.Agent = name
		var r control.CanvasScene
		if err := d.control(ctx, host, control.MethodCanvas, p, &r); err != nil {
			if strings.Contains(err.Error(), "unknown control method") {
				return r, fmt.Errorf("%s's agentyard is older than this one, so %s's canvas can't be shown here: update it in Machines (or agentyard host add %s again)", host, addr, host)
			}
			return r, err
		}
		// What another host sends is shown here: make it safe here too.
		sc, err := canvas.Parse(r.Scene)
		if err != nil {
			return control.CanvasScene{}, err
		}
		out, err := sceneOf(addr, sc)
		out.Notes = append(r.Notes, out.Notes...)
		return out, err
	}
	if _, err := d.specOf(p.Agent); err != nil {
		return control.CanvasScene{}, err
	}
	var sc *canvas.Scene
	var err error
	switch p.Action {
	case control.CanvasLoad:
		sc, err = d.Broker.CanvasLoad(p.Agent)
	case control.CanvasSave:
		var els []canvas.Element
		if err := json.Unmarshal(p.Elements, &els); err != nil {
			return control.CanvasScene{}, fmt.Errorf("the canvas's elements: %v", err)
		}
		var files map[string]any
		if len(p.Files) > 0 && string(p.Files) != "null" {
			if err := json.Unmarshal(p.Files, &files); err != nil {
				return control.CanvasScene{}, fmt.Errorf("the canvas's files: %v", err)
			}
		}
		sc, err = d.Broker.CanvasSave(p.Agent, els, files)
	default:
		return control.CanvasScene{}, fmt.Errorf("unknown canvas action %q", p.Action)
	}
	if err != nil {
		return control.CanvasScene{}, err
	}
	return sceneOf(p.Agent, sc)
}

// sceneOf is sc for a UI: made safe to show.
func sceneOf(agent string, sc *canvas.Scene) (control.CanvasScene, error) {
	notes := sc.Sanitize()
	data, err := json.Marshal(sc)
	if err != nil {
		return control.CanvasScene{}, err
	}
	return control.CanvasScene{Agent: agent, Scene: data, Version: sc.SceneVersion(), Notes: notes}, nil
}

// canvasFromLink is the dialing host's app asking for one of our agents'
// canvases.
func (d *Daemon) canvasFromLink(ctx context.Context, host string, raw json.RawMessage) (any, error) {
	var p control.CanvasParams
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if strings.Contains(p.Agent, "@") {
		return nil, errors.New("a canvas from another host names an agent of this one")
	}
	d.log.Debug("links: "+host+" asks to "+p.Action+" the canvas of "+p.Agent, "host", host)
	return d.Canvas(ctx, p)
}
