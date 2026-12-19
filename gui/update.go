package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/guptap504/agentyard/internal/cli"
	"github.com/guptap504/agentyard/internal/update"
)

// UpdateInfo is the self-updater's state, in every snapshot.
type UpdateInfo struct {
	Current string `json:"current"`
	// State: off (this app doesn't update itself: Why says why) | idle |
	// checking | downloading | ready (staged: restart to update) | error.
	State   string    `json:"state"`
	Why     string    `json:"why,omitempty"`
	Latest  string    `json:"latest,omitempty"` // the newest release, once known
	Notes   string    `json:"notes,omitempty"`  // its release notes
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
	// Updated: the version this app was updated from at its last start
	// ("" if it wasn't), for a one-time "updated" note.
	Updated string `json:"updated,omitempty"`
}

// checkEvery is how often a running app looks for a release.
const checkEvery = 6 * time.Hour

type updater struct {
	mu     sync.Mutex
	info   UpdateInfo
	root   string // the installed app (its .app bundle, or its folder)
	staged string // the unpacked update, ready to swap in
	kick   chan struct{}
	client *http.Client
	base   string
}

// updateCache is where downloads and the "just updated" note go.
func updateCache() string {
	d, err := os.UserCacheDir()
	if err != nil {
		d = os.TempDir()
	}
	return filepath.Join(d, "agentyard", "updates")
}

func justUpdatedFile() string { return filepath.Join(updateCache(), "updated-from") }

func newUpdater() *updater {
	u := &updater{info: UpdateInfo{Current: cli.Version, State: "off"}, kick: make(chan struct{}, 1),
		client: &http.Client{Timeout: 10 * time.Minute}, base: update.Base(os.Getenv)}
	if b, err := os.ReadFile(justUpdatedFile()); err == nil {
		u.info.Updated = strings.TrimSpace(string(b))
	}
	exe, err := os.Executable()
	if err != nil {
		u.info.Why = err.Error()
		return u
	}
	root, rel, err := update.Root(exe)
	switch {
	case errors.Is(err, update.ErrNotRelease) || (err == nil && !update.IsRelease(cli.Version)):
		u.info.Why = "a development build: it doesn't update itself"
	case err != nil:
		u.info.Why = err.Error()
	default:
		u.root, u.info.Current, u.info.State = root, rel.Version, "idle"
	}
	return u
}

func (u *updater) snapshot() UpdateInfo {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.info
}

func (u *updater) set(f func(*UpdateInfo)) {
	u.mu.Lock()
	f(&u.info)
	u.mu.Unlock()
}

// run checks soon after launch, then every checkEvery or when kicked.
// changed is called on every state change. It starts after ready is
// closed: the app first restarts the daemon if it was just updated, and
// only then may the replaced app's files go.
func (u *updater) run(ctx context.Context, ready <-chan struct{}, changed func()) {
	if u.root == "" {
		return
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return
	}
	update.Cleanup(u.root)
	first := time.NewTimer(20 * time.Second)
	defer first.Stop()
	tick := time.NewTicker(checkEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-first.C:
		case <-tick.C:
		case <-u.kick:
		}
		u.check(ctx, changed)
	}
}

// check looks for a newer release and, if there is one, downloads and
// stages it.
func (u *updater) check(ctx context.Context, changed func()) {
	u.mu.Lock()
	if u.info.State == "ready" || u.info.State == "checking" || u.info.State == "downloading" {
		u.mu.Unlock()
		return
	}
	u.info.State, u.info.Error = "checking", ""
	u.mu.Unlock()
	changed()
	fail := func(err error) {
		u.set(func(i *UpdateInfo) { i.State, i.Error, i.Checked = "error", err.Error(), time.Now() })
		changed()
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	m, err := update.Fetch(cctx, u.client, u.base)
	cancel()
	if err != nil {
		fail(err)
		return
	}
	cur := u.snapshot().Current
	u.set(func(i *UpdateInfo) { i.Latest, i.Notes, i.Checked = m.Version, m.Notes, time.Now() })
	if !update.Newer(m.Version, cur) {
		u.set(func(i *UpdateInfo) { i.State = "idle" })
		changed()
		return
	}
	a, ok := m.Assets[update.Platform()]
	if !ok {
		fail(errors.New("release " + m.Version + " has no build for " + update.Platform()))
		return
	}
	u.set(func(i *UpdateInfo) { i.State = "downloading" })
	changed()
	archive, err := update.Download(ctx, u.client, a, updateCache())
	if err != nil {
		fail(err)
		return
	}
	staged, err := update.Stage(archive, u.root, m.Version)
	if err != nil {
		fail(err)
		return
	}
	os.Remove(archive)
	u.mu.Lock()
	u.staged, u.info.State = staged, "ready"
	u.mu.Unlock()
	changed()
}

// apply swaps the staged update in, notes the version it replaces, and
// starts the new app; the caller then quits this one.
func (u *updater) apply() error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.info.State != "ready" || u.staged == "" {
		return errors.New("no update is ready to install")
	}
	if err := update.Swap(u.root, u.staged); err != nil {
		u.info.State, u.info.Error, u.staged = "error", err.Error(), ""
		return err
	}
	os.MkdirAll(updateCache(), 0o700)
	_ = os.WriteFile(justUpdatedFile(), []byte(u.info.Current+"\n"), 0o600)
	cmd := update.RelaunchCommand(u.root)
	if err := cmd.Start(); err != nil {
		return errors.New("agentyard " + u.info.Latest + " is installed, but didn't start (" + err.Error() + "): open it again")
	}
	go cmd.Wait()
	return nil
}

// ---- the service's side

// UpdateStatus is the self-updater's state (it's in every snapshot too).
func (s *Service) UpdateStatus() UpdateInfo { return s.upd.snapshot() }

// CheckForUpdates looks for a release now.
func (s *Service) CheckForUpdates() {
	select {
	case s.upd.kick <- struct{}{}:
	default:
	}
}

// RestartToUpdate installs the downloaded update and restarts the app.
// Agents keep running: only the app restarts, and then the daemon, as
// Update does on another machine.
func (s *Service) RestartToUpdate() error {
	if err := s.upd.apply(); err != nil {
		s.forceRefresh()
		return err
	}
	if s.app != nil {
		go func() {
			time.Sleep(300 * time.Millisecond)
			s.app.Quit()
		}()
	}
	return nil
}

// afterUpdate runs once the daemon is up: when this app was just updated,
// the daemon is the old build's, so it's restarted (agents keep running).
func (s *Service) afterUpdate(ctx context.Context) {
	from := s.upd.snapshot().Updated
	if from == "" {
		return
	}
	os.Remove(justUpdatedFile())
	if snap := s.b.Snapshot(ctx); snap.DaemonOlder {
		_, _ = s.RestartDaemon()
	}
}
