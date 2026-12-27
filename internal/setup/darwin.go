package setup

import (
	"context"
	"fmt"
	"path/filepath"
)

// SmolvmTeam signs smolvm's macOS release (smol machines).
const SmolvmTeam = "RG535A3492"

// checkSigned checks a macOS binary or app with codesign: a valid
// signature from an Apple-issued developer certificate of team (default
// smolvm's).
func checkSigned(ctx context.Context, o Options, path, team string) error {
	if team == "" {
		team = SmolvmTeam
	}
	req := fmt.Sprintf(`=anchor apple generic and certificate leaf[subject.OU] = "%s"`, team)
	if _, err := o.Run(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", "-R", req, path); err != nil {
		return fmt.Errorf("%s isn't validly signed by its maker (team %s): %w", filepath.Base(path), team, err)
	}
	return nil
}
