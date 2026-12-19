package gvisor

import (
	"runtime"

	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
)

// EnvOf is the gVisor setup installed, as plans see it; nil for none.
func EnvOf(g *setup.GVisor) *spec.GVisorEnv {
	if g == nil || g.Runsc == "" {
		return nil
	}
	return &spec.GVisorEnv{Runsc: g.Runsc, Root: g.Root, Arch: runtime.GOARCH, Why: g.Why}
}
