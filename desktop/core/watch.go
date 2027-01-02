package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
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
// front, as is one here whose .git is elsewhere (a worktree, a folder of a
// bigger repo): commits there show in no file of it. An agent without a
// project (an orchestrator) never calls. It returns at once. No call begins
// after stop.
//
// What's looked at in the folder's place (look, "" none) isn't watched: a
// branch is no folder, and a worktree may be anywhere.
func (c *Core) WatchProject(agent, look string, changed func()) (stop func()) {
	ctx, cancel := context.WithCancel(c.ctx)
	do := changed
	changed = func() {
		if ctx.Err() == nil { // the watch takes a moment to end
			do()
		}
	}
	snap := c.Now()
	a := snap.Agent(agent)
	switch {
	case a != nil && a.Path == nil:
		return cancel
	case a != nil && a.Host == nil && look == "": // the agent's own word, not whether such a path is here
		go crash.Keep(ctx, func() { c.watchFolder(ctx, expandHome(*a.Path), changed) })
	default:
		go crash.Keep(ctx, func() { c.pollFolder(ctx, 0, changed) })
	}
	return cancel
}

func (c *Core) watchFolder(ctx context.Context, dir string, changed func()) {
	if gitElsewhere(dir) {
		var one sync.Mutex
		do := changed
		changed = func() {
			one.Lock()
			defer one.Unlock()
			if ctx.Err() == nil {
				do()
			}
		}
		// Ends with this, which may be begun again.
		var stop context.CancelFunc
		ctx, stop = context.WithCancel(ctx)
		defer stop()
		go crash.Keep(ctx, func() { c.pollFolder(ctx, 0, changed) })
	}
	for ctx.Err() == nil {
		_ = c.sys.WatchFolder(ctx, dir, changed)
		// It ended by itself or never began.
		c.pollFolder(ctx, c.every.watchRetry, changed)
	}
}

// gitElsewhere says that dir is in a git repo whose HEAD and index aren't in
// dir/.git: a linked worktree, a submodule, or a folder inside a repo.
func gitElsewhere(dir string) bool {
	if st, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return !st.IsDir()
	}
	for up := filepath.Dir(dir); up != dir; dir, up = up, filepath.Dir(up) {
		if _, err := os.Stat(filepath.Join(up, ".git")); err == nil {
			return true
		}
	}
	return false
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
