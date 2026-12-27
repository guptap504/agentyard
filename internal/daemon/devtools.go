package daemon

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/guptap504/agentyard/internal/devcheck"
	"github.com/guptap504/agentyard/internal/driver/container"
	"github.com/guptap504/agentyard/internal/progress"
	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
)

// devTools are the devcontainer CLI, and agentyard's own Node.js for it, as
// newVersions looks after them.
type devTools struct {
	so  setup.Options
	ctr *container.CLI // nil: no engine here
}

func isDevTool(name string) bool { return name == setup.Devcontainer || name == setup.Node }

// used are those that this machine's agents need.
func (t devTools) used(containers bool) (names []string) {
	if t.ctr == nil || !containers {
		return nil
	}
	if names = []string{setup.Devcontainer}; setup.RunsOwnNode(t.so.Home) {
		names = append(names, setup.Node)
	}
	return names
}

func (t devTools) install(ctx context.Context, rep *progress.Reporter, name, version string) (string, error) {
	if name == setup.Node {
		return setup.InstallNode(ctx, t.so, rep, version)
	}
	return setup.InstallDevcontainer(ctx, t.so, rep, version)
}

// image is this home's newest template image ("": none).
func (t devTools) image(ctx context.Context) string {
	if t.ctr == nil {
		return ""
	}
	all, _ := t.ctr.Images(ctx)
	for _, im := range all { // the newest first
		if strings.HasPrefix(im.Tag, spec.ContainerImage("")) {
			return im.Tag
		}
	}
	return ""
}

func (t devTools) hold(ctx context.Context) string {
	engine := ""
	if t.ctr != nil {
		engine = t.ctr.Engine
	}
	return devcheck.Hold(ctx, engine, t.image(ctx))
}

// try is what the process that tries name's program bin is told.
func (t devTools) try(ctx context.Context, name, bin string) (string, error) {
	have, err := setup.EnsureDevcontainer(ctx, t.so, nil)
	if err != nil {
		return "", err
	}
	o := devcheck.Options{Working: devcheck.Tool{Node: have.Node, Script: have.Script}, Image: t.image(ctx), Env: devcheck.EngineEnv()}
	if o.New = o.Working; name == setup.Node {
		o.New.Node = bin
	} else {
		o.New.Script = bin
	}
	if m, ok := setup.Load(t.so.Home); ok && m.Container != nil {
		o.Engine = *m.Container
	}
	b, err := json.Marshal(o)
	return string(b), err
}
