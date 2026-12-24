package cli

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/guptap504/agentyard/internal/driver"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/state"
)

// Without a daemon, the unisolated agents that may run are those with a
// session in Rex, not all of them; if Rex can't tell, any of them may.
func TestOfflineUnisolated(t *testing.T) {
	dir, err := os.MkdirTemp("", "ay") // short: a socket's path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "rx.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	was := RexLabels
	t.Cleanup(func() { RexLabels = was })
	env := Env{Getenv: func(k string) string { return map[string]string{"AGENTYARD_HOME": dir}[k] }, RexServer: "unix://" + sock, Machines: func(context.Context) ([]driver.Machine, error) { return nil, nil }}
	specs := []*spec.Spec{{Name: "api", Isolation: spec.IsolationNone}, {Name: "web", Isolation: spec.IsolationNone}}
	for _, fails := range []error{nil, errors.New("no rex")} {
		RexLabels = func(context.Context, string) ([]string, error) { return []string{"api"}, fails }
		live := env.offlineLive(t.Context(), specs)
		web := state.Stopped
		if fails != nil {
			web = state.Unknown
		}
		if live["api"].State != state.Unknown || live["web"].State != web {
			t.Errorf("%v: %+v", fails, live)
		}
	}
}
