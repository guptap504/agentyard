package main

// The canvas tab (internal/canvas): each agent's Excalidraw scene, a file
// in its state dir that the agent changes through its canvas_* tools (by
// way of the broker) and the user in the app. Both merge element by
// element under the same lock, and the app watches the file to show the
// agent's changes as they land.
//
// Spike: this reads the file directly, so only for agents on this
// machine. An agent on another machine keeps its canvas there; the app
// would reach it through the daemon and its link, as it does for tabs.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/canvas"
	"github.com/guptap504/agentyard/internal/config"
)

// CanvasScene is an agent's canvas, for the app.
type CanvasScene struct {
	Agent string `json:"agent"`
	// Scene is the .excalidraw file, made safe to show (Sanitize): deleted
	// elements included, so a merge keeps deletions.
	Scene   string   `json:"scene"`
	Version int64    `json:"version"` // Excalidraw's getSceneVersion of it
	Notes   []string `json:"notes"`   // what was dropped to make it safe
}

// CanvasEvent is pushed as "canvas" when an agent's canvas file changes.
type CanvasEvent struct {
	Agent   string `json:"agent"`
	Version int64  `json:"version"`
}

// canvasDir is the agent's state dir, where its canvas is.
func (s *Service) canvasDir(agent string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.snap.Agents {
		if a.Address != agent {
			continue
		}
		if a.Host != nil && *a.Host != "" {
			return "", errors.New(agent + " runs on " + *a.Host + ": its canvas is there, and the app can't show it yet")
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(config.Dir(os.Getenv, home), "state", a.Name), nil
	}
	return "", errors.New("no agent " + agent)
}

func sceneOf(agent string, sc *canvas.Scene) (CanvasScene, error) {
	notes := sc.Sanitize()
	data, err := json.Marshal(sc)
	if err != nil {
		return CanvasScene{}, err
	}
	return CanvasScene{Agent: agent, Scene: string(data), Version: sc.SceneVersion(), Notes: notes}, nil
}

// CanvasLoad reads an agent's canvas (an empty one if it has none yet).
func (s *Service) CanvasLoad(agent string) (CanvasScene, error) {
	dir, err := s.canvasDir(agent)
	if err != nil {
		return CanvasScene{}, err
	}
	sc, err := canvas.Load(dir)
	if err != nil {
		return CanvasScene{}, err
	}
	return sceneOf(agent, sc)
}

// CanvasSave merges the app's elements (JSON, deleted ones included) and
// its new files (JSON object by file id) into the agent's canvas, and
// returns the canvas as merged: it has the agent's changes too.
func (s *Service) CanvasSave(agent, elements, files string) (CanvasScene, error) {
	dir, err := s.canvasDir(agent)
	if err != nil {
		return CanvasScene{}, err
	}
	var in []canvas.Element
	if err := json.Unmarshal([]byte(elements), &in); err != nil {
		return CanvasScene{}, err
	}
	var fs map[string]any
	if files != "" {
		if err := json.Unmarshal([]byte(files), &fs); err != nil {
			return CanvasScene{}, err
		}
	}
	sc, err := canvas.Update(dir, func(sc *canvas.Scene) error {
		sc.Elements = canvas.Merge(sc.Elements, in)
		if sc.Files == nil {
			sc.Files = map[string]any{}
		}
		for id, f := range fs {
			if _, ok := sc.Files[id]; !ok {
				sc.Files[id] = f
			}
		}
		return nil
	})
	if err != nil {
		return CanvasScene{}, err
	}
	return sceneOf(agent, sc)
}

var canvasWatches = struct {
	sync.Mutex
	m map[string]context.CancelFunc
}{m: map[string]context.CancelFunc{}}

// CanvasWatch pushes "canvas" whenever the agent's canvas file changes
// (on=true), until it's called with on=false: while its tab is open.
func (s *Service) CanvasWatch(agent string, on bool) error {
	canvasWatches.Lock()
	defer canvasWatches.Unlock()
	if stop := canvasWatches.m[agent]; stop != nil {
		stop()
		delete(canvasWatches.m, agent)
	}
	if !on {
		return nil
	}
	dir, err := s.canvasDir(agent)
	if err != nil {
		return err
	}
	ctx, stop := context.WithCancel(s.ctx)
	canvasWatches.m[agent] = stop
	go func() {
		size, mod := canvas.Stat(dir)
		t := time.NewTicker(300 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			n, m := canvas.Stat(dir)
			if n == size && m.Equal(mod) {
				continue
			}
			size, mod = n, m
			if sc, err := canvas.Load(dir); err == nil {
				s.emit("canvas", CanvasEvent{Agent: agent, Version: sc.SceneVersion()})
			}
		}
	}()
	return nil
}
