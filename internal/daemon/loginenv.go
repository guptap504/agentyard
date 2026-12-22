package daemon

import (
	"context"
	"errors"
	"os"

	"github.com/guptap504/agentyard/internal/guest"
)

// loginShellEnv is the user's environment as their login shell sets it up
// in their home: where the daemon finds a key they export for a harness
// (never passed on to an agent as it is). Windows has no login shell.
func loginShellEnv(ctx context.Context, home string) (map[string]string, error) {
	shell := guest.LoginShell()
	if shell == "" {
		return nil, errors.New("no login shell")
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	le, err := guest.ReadLoginEnv(ctx, shell, home, self, os.Environ(), guest.LoginEnvTimeout)
	if err != nil {
		return nil, err
	}
	return le.Env, nil
}
