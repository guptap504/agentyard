package container

import (
	"os"
	"runtime"

	"github.com/guptap504/agentyard/internal/setup"
	"github.com/guptap504/agentyard/internal/spec"
)

// EnvOf is the engine setup found, as plans see it; nil for none.
func EnvOf(c *setup.Container) *spec.ContainerEnv {
	if c == nil || c.Engine == "" {
		return nil
	}
	e := &spec.ContainerEnv{Engine: c.Engine, Podman: c.Kind == "podman", Rootless: c.Rootless,
		Linux: runtime.GOOS == "linux", UID: os.Getuid(), GID: os.Getgid(), Why: c.Why}
	if e.Why == "" && !c.Ready() {
		e.Why = "the devcontainer CLI isn't installed (agentyard setup)"
	}
	if e.Linux && !e.Podman && e.Rootless {
		// Rootless Docker maps this user to root inside, and agent to a
		// subordinate uid: the agent stays that uid, and its folders are
		// shared with it (internal/userns).
		e.Shared, e.AgentUID = true, c.AgentUID
		if e.Why == "" && c.AgentUID <= 0 {
			e.Why = "rootless Docker: agentyard couldn't find which uid the agent is on this machine (its daemon's uid_map); agentyard setup checks again"
		}
	}
	return e
}
