package template

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/guptap504/agentyard/internal/disk"
	"github.com/guptap504/agentyard/internal/spec"
	"github.com/guptap504/agentyard/internal/sys"
)

// A template is named by what goes into it, not by when it was made, so
// Debian's fixes reach it only when it's made anew.
const (
	// StaleAfter is how old a template gets before Refresh makes it anew.
	StaleAfter = 30 * 24 * time.Hour
	// retryAfter is how long one that couldn't be made anew is left alone.
	retryAfter = 24 * time.Hour
)

// errLowDisk: a rebuild isn't worth the last of the disk.
var errLowDisk = errors.New("the disk is nearly full")

// OldKeeper is a runner that keeps something of the template a rebuild
// replaced. DropOld removes it; held is true while something that runs needs
// it.
type OldKeeper interface {
	DropOld(ctx context.Context, t spec.TemplatePlan) (held bool, err error)
}

// InUse is a template an agent uses, and what builds it.
type InUse struct {
	Plan spec.TemplatePlan
	By   *Builder
}

// Rebuild builds t anew from its image as it's published now, and puts it in
// the place of the one there. That one stays in use until then, and if the
// build fails. Agents made from it aren't touched: their sandboxes match the
// template by its hash, which stays the same. It does nothing if t was never
// built.
func (b *Builder) Rebuild(ctx context.Context, t spec.TemplatePlan) error {
	t.Build = slices.Clone(t.Build)
	for i, c := range t.Build {
		if len(c.Argv) > 1 && c.Argv[1] == "build" { // a container engine's, which would find every step in its cache
			t.Build[i].Argv = slices.Insert(slices.Clone(c.Argv), 2, "--pull", "--no-cache")
		}
	}
	return b.buildLocked(ctx, t, true)
}

// Refresh rebuilds those of used that are there and older than StaleAfter,
// one after the other, and removes what earlier rebuilds replaced.
func Refresh(ctx context.Context, used []InUse, now time.Time, lg *slog.Logger) {
	seen := map[string]bool{}
	for _, u := range used {
		t := u.Plan
		if ctx.Err() != nil {
			return
		}
		if t.Path == "" || seen[t.Path] {
			continue
		}
		seen[t.Path] = true
		if ok, err := u.By.haveTemplate(ctx, t); err != nil || !ok {
			continue // its agent's next start builds it
		}
		if k, ok := u.By.VM.(OldKeeper); ok {
			held, err := k.DropOld(ctx, t)
			if err != nil {
				lg.Info("couldn't remove what's left of a template's older build; trying again later", "template", t.Hash, "error", err.Error())
			}
			if held {
				continue
			}
		}
		failed := filepath.Join(filepath.Dir(t.Path), "."+t.Hash+".failed")
		if at, ok := modTime(failed); ok && now.Sub(at) < retryAfter {
			continue
		}
		at, ok := modTime(t.Path)
		if !ok || now.Sub(at) < StaleAfter {
			continue
		}
		lg.Info("building a template anew: it's a month old", "template", t.Hash, "built", at.Format(time.DateOnly))
		err := u.By.Rebuild(ctx, t)
		switch {
		case err == nil:
			os.Remove(failed)
			lg.Info("built a template anew: the next sandbox made from it gets it", "template", t.Hash)
		case ctx.Err() != nil:
			return
		case errors.Is(err, errLowDisk), disk.IsNoSpace(err), errors.As(err, new(*sys.ErrNoMemory)):
			lg.Info("a template is built anew once there's room", "template", t.Hash, "why", err.Error())
			return
		default:
			_ = os.WriteFile(failed, nil, 0o644)
			_ = os.Chtimes(failed, now, now)
			lg.Warn("couldn't build a template anew: agents stay on the one from before, and it's tried again tomorrow", "template", t.Hash, "error", err.Error())
		}
	}
}

func modTime(path string) (time.Time, bool) {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}
