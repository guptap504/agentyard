package container

import (
	"os"
	"runtime"

	"github.com/smolmesh/smolmesh/internal/setup"
	"github.com/smolmesh/smolmesh/internal/spec"
)

// EnvOf is the engine setup found, as plans see it; nil for none.
func EnvOf(c *setup.Container) *spec.ContainerEnv {
	if c == nil || c.Engine == "" {
		return nil
	}
	e := &spec.ContainerEnv{Engine: c.Engine, Podman: c.Kind == "podman", Rootless: c.Rootless,
		Linux: runtime.GOOS == "linux", UID: os.Getuid(), GID: os.Getgid(), Why: c.Why}
	if e.Why == "" && !c.Ready() {
		e.Why = "the devcontainer CLI isn't installed (smolmesh setup)"
	}
	if e.Why == "" && e.Linux && !e.Podman && e.Rootless {
		// Rootless Docker maps this user to root inside, and agent to a
		// subordinate uid, which can't write the project folder.
		e.Why = "rootless Docker can't give the agent user the project folder; use rootless Podman or rootful Docker"
	}
	return e
}
