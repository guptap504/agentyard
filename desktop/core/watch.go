package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// WatchProject calls changed whenever something in the agent's project may
// have changed, until stop. It doesn't say what: read again what you show
// (FileStat, FileList, GitStatus). The first call comes soon, for what
// changed before the watch was up. changed runs on a goroutine of its own,
// one call at a time.
//
// A project on this machine is watched; one on another machine, or one that
// can't be watched (too big, on a system without watches, its folder gone
// for now), is taken to have changed every few seconds while the app is in
// front. An agent without a project (an orchestrator) never calls. It
// returns at once.
func (c *Core) WatchProject(agent string, changed func()) (stop func()) {
	ctx, cancel := context.WithCancel(c.ctx)
	snap := c.Now()
	a := snap.Agent(agent)
	switch {
	case a != nil && a.Path == nil:
		return cancel
	case a != nil && a.Host == nil: // the agent's own word, not whether such a path is here
		go c.watchFolder(ctx, expandHome(*a.Path), changed)
	default:
		go c.pollFolder(ctx, 0, changed)
	}
	return cancel
}

func (c *Core) watchFolder(ctx context.Context, dir string, changed func()) {
	for ctx.Err() == nil {
		_ = c.sys.WatchFolder(ctx, dir, changed)
		// It ended by itself or never began.
		c.pollFolder(ctx, c.every.watchRetry, changed)
	}
}

// pollFolder says "changed" every so often, for d (0: until ctx ends).
func (c *Core) pollFolder(ctx context.Context, d time.Duration, changed func()) {
	if d > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	t := time.NewTicker(c.every.watchPoll)
	defer t.Stop()
	for ctx.Err() == nil {
		if c.front.Load() {
			changed()
		}
		select {
		case <-t.C:
		case <-ctx.Done():
		}
	}
}

// expandHome is a card's path (~-abbreviated) in full.
func expandHome(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, p[1:])
		}
	}
	return p
}
