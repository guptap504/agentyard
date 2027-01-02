package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/guptap504/agentyard/internal/broker"
	"github.com/guptap504/agentyard/internal/config"
)

// Reloading mesh.yaml while the daemon runs (B1). The daemon checks the
// file before every control request and every spawn, and every couple of
// seconds besides: a changed file is parsed, and if it's valid it replaces
// the mesh (new projects get agents, removed ones get no new tasks, edits
// show as stale). A file that doesn't parse leaves the last good mesh in
// place, and the error shows in status and the log until it's fixed.

// fileStamp says whether a file changed: its mtime and size, and the hash
// of what was last read (an editor can keep both while changing it).
type fileStamp struct {
	mod     time.Time
	size    int64
	missing bool
	sum     [sha256.Size]byte
}

// stampOf reads the file and stamps what it read. The mtime and size are from
// before that: a write in between then shows as a change at the next look
// (from after, it would pass for what was read, and never be loaded).
func stampOf(path string) (fileStamp, []byte, error) {
	return stampWith(path, config.ReadMeshFile)
}

func stampWith(path string, read func(string) ([]byte, error)) (fileStamp, []byte, error) {
	fi, err := os.Stat(path)
	var data []byte
	if err == nil {
		data, err = read(path)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return fileStamp{missing: true}, nil, nil
	}
	if err != nil {
		return fileStamp{}, nil, err
	}
	return fileStamp{mod: fi.ModTime(), size: fi.Size(), sum: sha256.Sum256(data)}, data, nil
}

// unchanged reports, from a stat only, whether the file is as stamped.
func (s fileStamp) unchanged(path string) bool {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s.missing
	}
	return err == nil && !s.missing && fi.ModTime().Equal(s.mod) && fi.Size() == s.size
}

// meshEvery is how often the daemon looks at mesh.yaml between requests;
// refreshEvery how often it re-resolves the repos' specs (to notice a
// .agentyard.yaml edit).
const (
	meshEvery    = 2 * time.Second
	refreshEvery = 2 * time.Second
	// A mesh.yaml that's gone or empty is taken at its word after this
	// long: some editors remove or empty a file before they write it, and
	// an agent out of the mesh loses its tasks and tabs.
	goneAfter = 5 * time.Second
)

// watchMesh reloads mesh.yaml when it changes, until ctx ends.
func (d *Daemon) watchMesh(ctx context.Context) {
	t := time.NewTicker(meshEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.ReloadConfig()
		}
	}
}

// ReloadConfig reloads mesh.yaml if it changed, and otherwise re-resolves
// the repos' specs at most every refreshEvery (control.Reloader).
func (d *Daemon) ReloadConfig() {
	if d.Broker == nil {
		return
	}
	path := config.MeshFile(d.o.Dir)
	d.meshMu.Lock()
	defer d.meshMu.Unlock()
	if d.meshStamp.unchanged(path) {
		if time.Since(d.refreshed) >= refreshEvery {
			d.refreshed = time.Now()
			d.logSpecChange(d.Broker.Refresh())
		}
		return
	}
	stamp, data, err := stampOf(path)
	if err != nil {
		d.badMesh(err)
		return
	}
	if len(bytes.TrimSpace(data)) == 0 && len(d.Broker.Mesh().Names()) > 0 {
		if d.meshGone.IsZero() {
			d.meshGone = time.Now()
			d.log.Warn("mesh.yaml is missing or empty; the daemon keeps running the last good version for now")
		}
		if time.Since(d.meshGone) < goneAfter {
			return
		}
	}
	d.meshGone = time.Time{}
	if stamp.sum == d.meshStamp.sum && stamp.missing == d.meshStamp.missing {
		d.meshStamp = stamp // touched, not changed
		if !d.meshBad {
			d.meshErr = "" // it couldn't be read for a while
		}
		return
	}
	var m *config.Mesh
	if stamp.missing {
		m, err = config.LoadMesh(path, d.o.UserHome)
	} else {
		m, err = config.ParseMeshAt(path, bytes.Clone(data), d.o.UserHome)
	}
	if err != nil {
		d.meshStamp, d.meshBad = stamp, true // don't parse the same bad file again
		d.badMesh(err)
		return
	}
	d.meshStamp, d.meshBad, d.meshErr, d.meshLoaded, d.refreshed = stamp, false, "", time.Now(), time.Now()
	for _, w := range m.Warnings {
		d.log.Warn("mesh.yaml: " + w)
	}
	ch := d.Broker.SetMesh(m)
	d.log.Info("mesh.yaml reloaded", "added", ch.Added, "removed", ch.Removed, "stale", ch.Stale, "errors", ch.Errors)
	d.ensureLogins(d.local())
	d.lookAtKeyCopies()
	if d.versions != nil {
		d.versions.Kick() // it may have an agent of a harness that none had
	}
	if mgr := d.links.Load(); mgr != nil {
		go mgr.ForwardsChanged() // hosts.<h>.forward_login may have
		go d.tellAgents()
	}
}

// badMesh notes why mesh.yaml doesn't load now. Callers hold meshMu.
func (d *Daemon) badMesh(err error) {
	if msg := err.Error(); msg != d.meshErr {
		d.meshErr = msg
		d.log.Warn("mesh.yaml changed but doesn't load; the daemon keeps running the last good version", "error", msg)
	}
}

// logSpecChange logs what a refresh found, if anything.
func (d *Daemon) logSpecChange(ch broker.MeshChange) {
	if ch.Empty() {
		return
	}
	d.lookAtKeyCopies()
	d.log.Info("specs changed", "added", ch.Added, "removed", ch.Removed, "stale", ch.Stale, "errors", ch.Errors)
}

// meshError is why the last mesh.yaml edit didn't load ("" if it did).
func (d *Daemon) meshError() string {
	d.meshMu.Lock()
	defer d.meshMu.Unlock()
	return d.meshErr
}
