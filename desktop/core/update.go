package core

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/crash"
	"github.com/guptap504/agentyard/internal/update"
)

// The app updates itself with MyGo's updater plugin, whose own window finds,
// offers, downloads and installs a version (System().CheckForUpdates opens
// it). What's left for the app is what an update means for the daemon, which
// is a program of its own, runs on through everything, and keeps the agents:
//
//   - The first start of another version puts the app's own daemon in place
//     of the one that runs (matchDaemon). Agents keep running.
//   - The first start after an update that didn't start and was undone does
//     the same: the daemon may be the newer version's, if that got as far.
//   - Between an update's install and the relaunch, the agentyard command
//     beside this app may be the next version's already (Windows and Linux;
//     macOS swaps the bundle once the app quits). If the daemon stops then,
//     the next start of an agent brings up the next version's daemon under
//     this app. That one is left alone and spoken to as it is (the control
//     protocol only grows), RestartDaemon refuses, and the snapshot asks for
//     the relaunch (Snapshot.Relaunch) in place of a daemon restart, which
//     could only give the same daemon again.

// One from the Microsoft Store leaves all of that to the Store, which closes
// the app to update it. The daemon runs from a copy outside the package
// (internal/store), so it and its agents run on, and the first start of the
// new version replaces it as above.

// UpdateInfo is the self-updater's state, in every snapshot.
type UpdateInfo struct {
	Current   string // this app's version
	Store     bool   // the Microsoft Store updates this app: nothing below says anything
	Available string // the newer version found, "" for none
	// Installed: a newer version is in place; it runs once the app restarts.
	Installed bool
	Checked   time.Time // the last check that worked
	// The user's choices, SetAutoCheck and SetAutoDownload.
	AutoCheck, AutoDownload bool
	// Updated is the version this app was at its last start, when that was
	// another, and RolledBack the version that was undone since it didn't
	// start: each for a note shown once (DismissUpdateNote).
	Updated, RolledBack string
}

// ErrRelaunch is RestartDaemon's answer once an update has replaced the
// agentyard command this app started with.
var ErrRelaunch = errors.New("an update is installed: restart the app to finish it (agents keep running)")

// lastVersion keeps the version that ran last.
const lastVersion = "last-version"

// buildOf is update.BuildIDOf (a test stands in for it).
var buildOf = update.BuildIDOf

type updater struct {
	mu    sync.Mutex
	info  UpdateInfo
	match bool // the first start of this version, or after an undone one
	// replaced is the build of the agentyard command now, once an update
	// put another in the place of the one this app started with.
	replaced string
}

// Update is the self-updater's state, from memory.
func (c *Core) Update() UpdateInfo {
	c.upd.mu.Lock()
	defer c.upd.mu.Unlock()
	return c.upd.info
}

// updateStart works out what this start is and follows the updater.
func (c *Core) updateStart() {
	now, last := c.opts.Version, Pref(c, lastVersion, "")
	back := c.sys.RolledBack()
	c.upd.mu.Lock()
	c.upd.info.Current, c.upd.info.RolledBack = now, back
	if back == "" && last != "" && last != now {
		c.upd.info.Updated = last
	}
	// The first start of all counts: the daemon may be the earlier desktop
	// app's. A development build restarts no daemon by itself.
	c.upd.match = back != "" || (last != now && update.IsRelease(now))
	c.upd.mu.Unlock()
	SetPref(c, lastVersion, now)
	c.readUpdater()
	c.emit(UpdateChanged{c.Update()}) // whatever readUpdater found
	offChange := c.sys.OnUpdateChange(c.readUpdater)
	offInstalled := c.sys.OnUpdateInstalled(func() { crash.Go(c.updateInstalled) })
	context.AfterFunc(c.ctx, func() { crash.Run(offChange); crash.Run(offInstalled) })
}

func (c *Core) readUpdater() {
	c.setUpdate(func(i *UpdateInfo) {
		i.Available, i.Checked = c.sys.AvailableUpdate(), c.sys.LastUpdateCheck()
		i.AutoCheck, i.AutoDownload = c.sys.AutoUpdate()
	})
}

func (c *Core) setUpdate(f func(*UpdateInfo)) {
	c.upd.mu.Lock()
	before := c.upd.info
	f(&c.upd.info)
	info := c.upd.info
	c.upd.mu.Unlock()
	if info != before {
		c.emit(UpdateChanged{info})
		kick(c.wake)
	}
}

// updateInstalled notes that a newer version is in place, and whether the
// agentyard command is already its.
func (c *Core) updateInstalled() {
	if b := buildOf(c.opts.CLIPath); b != c.opts.CLIBuild {
		c.upd.mu.Lock()
		c.upd.replaced = b
		c.upd.mu.Unlock()
	}
	c.setUpdate(func(i *UpdateInfo) { i.Installed = true })
	c.forceRefresh()
}

// StartedAgain follows a second start of the app, which only brings this one
// to the front: a newer AppImage, or a package manager's update, may have put
// another version in this one's place first. Read off the main thread.
func (c *Core) StartedAgain() {
	if b := buildOf(c.opts.CLIPath); b != "" && b != c.opts.CLIBuild {
		c.updateInstalled()
	}
}

// replacedBy is the build of the agentyard command that took the place of
// this app's, "" while it's still the app's own.
func (c *Core) replacedBy() string {
	c.upd.mu.Lock()
	defer c.upd.mu.Unlock()
	return c.upd.replaced
}

// matchDaemon runs at the start, once the daemon is up. On the first start
// of this version, or after an undone update, a daemon of another build is
// replaced with the app's own, once; agents keep running. After an undone
// update that daemon may be the newer one's. It isn't kept: its program went
// with the update, so it couldn't start sandboxes or set up machines, and
// the config is the user's mesh.yaml, which either version reads.
//
// At any other start a daemon of another build is left as it is, and the
// snapshot says so (DaemonOlder): it may be another agentyard's.
func (c *Core) matchDaemon(ctx context.Context) {
	c.upd.mu.Lock()
	match := c.upd.match
	c.upd.mu.Unlock()
	if !match {
		return
	}
	if s := c.b.Snapshot(ctx); s.Daemon == nil || !s.DaemonOlder {
		return
	}
	if _, err := c.RestartDaemon(); err != nil {
		c.mu.Lock()
		c.daemonStartErr = err.Error()
		c.mu.Unlock()
	}
}

// CheckForUpdates opens the updater's window, which checks now, or the
// Microsoft Store's updates. It returns at once.
func (c *Core) CheckForUpdates() { c.sys.CheckForUpdates() }

// SetAutoUpdate turns checking by itself, and installing what it finds
// without asking, on or off.
func (c *Core) SetAutoUpdate(check, download bool) { c.sys.SetAutoUpdate(check, download) }

// DismissUpdateNote: the user has seen that the app was updated, or that an
// update was undone.
func (c *Core) DismissUpdateNote() {
	c.setUpdate(func(i *UpdateInfo) { i.Updated, i.RolledBack = "", "" })
}
