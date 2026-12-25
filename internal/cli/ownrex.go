package cli

import (
	"context"
	"time"

	"github.com/guptap504/agentyard/internal/driver/rex"
	"github.com/guptap504/agentyard/internal/rexhome"
)

func init() { StopOwnRex, RexLabels = stopOwnRex, rexLabels }

// stopOwnRex stops the Rex server agentyard runs for home, whatever is in
// it (agentyard down, Stop agentyard…, the uninstaller): every agent was
// stopped just before, and the tabs they had come back at their next
// start. A server named with -S or $AGENTYARD_REX_SERVER is never its own,
// so it's left alone, and so is your default one.
func stopOwnRex(ctx context.Context, home string) error {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	_, err := rex.New(rex.WithServer(rexhome.Server(home, ""))).Own(home).StopAll(ctx)
	return err
}

// rexLabels are the labels of the sessions of the Rex server at addr.
func rexLabels(ctx context.Context, addr string) ([]string, error) {
	return rex.New(rex.WithServer(addr)).Labels(ctx)
}
