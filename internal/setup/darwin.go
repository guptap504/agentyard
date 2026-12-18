package setup

import (
	"context"
	"fmt"
	"os"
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

// installApp copies Rex.app out of the downloaded disk image into app,
// once its signature checks out as Superlogical's.
func installApp(ctx context.Context, o Options, dmg, app string) error {
	mnt, err := os.MkdirTemp(Dir(o.Home), "mnt-*")
	if err != nil {
		return err
	}
	defer os.Remove(mnt)
	if _, err := o.Run(ctx, "/usr/bin/hdiutil", "attach", "-nobrowse", "-readonly", "-noautoopen", "-mountpoint", mnt, dmg); err != nil {
		return fmt.Errorf("opening the Rex disk image: %w", err)
	}
	defer o.Run(context.WithoutCancel(ctx), "/usr/bin/hdiutil", "detach", "-force", mnt)
	src := filepath.Join(mnt, "Rex.app")
	if err := checkSigned(ctx, o, src, RexTeam); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(app), 0o755); err != nil {
		return err
	}
	tmp := app + ".new"
	_ = os.RemoveAll(tmp)
	if _, err := o.Run(ctx, "/usr/bin/ditto", src, tmp); err != nil {
		return fmt.Errorf("copying Rex.app: %w", err)
	}
	old := app + ".old"
	_ = os.RemoveAll(old)
	if _, err := os.Stat(app); err == nil {
		if err := os.Rename(app, old); err != nil {
			return err
		}
	}
	if err := os.Rename(tmp, app); err != nil {
		return err
	}
	_ = os.RemoveAll(old)
	return checkSigned(ctx, o, app, RexTeam)
}
