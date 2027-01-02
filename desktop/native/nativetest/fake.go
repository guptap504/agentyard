// Package nativetest is an operating system for tests: it shows nothing, and
// remembers what was asked of it.
package nativetest

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/guptap504/agentyard/desktop/native"
)

// Fake is a native.System. Set its answers before the call that needs them.
type Fake struct {
	mu                              sync.Mutex
	asked                           []native.Question
	notifications                   []native.Notification
	opened                          []string
	revealed                        []string
	openedPaths                     []string
	text                            string
	wake, change, installed, folder listeners
	holds                           []string
	lidHolds                        int
	watched                         []string
	available                       string
	checked                         time.Time
	noCheck, download               bool
	checks                          int
	shortcuts                       map[string]func()
	bound                           func(string)
	panels                          []*Panel
	beeps                           int
	relaunched                      int

	// Answer is Ask's (nil: Cancel's button), Folder PickFolder's, Files
	// PickFiles', Save SaveAs'.
	Answer func(native.Question) int
	Folder string
	Files  []string
	Save   string
	// NoApp is OpenPath's error: no app for that kind of file.
	NoApp error
	// NotifyErr is Notify's, such as native.ErrDenied.
	NotifyErr error
	// Guide is GuidePermission (nil: it waits for ctx, as a user who does
	// nothing would have it).
	Guide    func(ctx context.Context, p native.Permission, app, name string) (bool, error)
	Settings []native.Permission // the pages OpenPrivacySettings opened

	Undone      string // RolledBack's, once
	Store       bool   // the Microsoft Store updates it
	NoLid       bool   // HasLid says no
	WatchErr    error
	ShortcutErr error    // GlobalShortcut's
	Taken       []string // the shortcuts another app has
}

var _ native.System = (*Fake)(nil)

func locked[T any](f *Fake, v *T) T {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *v
}

// Asked, Opened, OpenedPaths, Revealed, Notifications, Beeps and Relaunched are what was
// asked for so far; Notifications only those still shown.
func (f *Fake) Asked() []native.Question { return slices.Clone(locked(f, &f.asked)) }
func (f *Fake) Opened() []string         { return slices.Clone(locked(f, &f.opened)) }
func (f *Fake) OpenedPaths() []string    { return slices.Clone(locked(f, &f.openedPaths)) }
func (f *Fake) Revealed() []string       { return slices.Clone(locked(f, &f.revealed)) }
func (f *Fake) Notifications() []native.Notification {
	return slices.Clone(locked(f, &f.notifications))
}
func (f *Fake) Beeps() int        { return locked(f, &f.beeps) }
func (f *Fake) Relaunched() int   { return locked(f, &f.relaunched) }
func (f *Fake) UpdateChecks() int { return locked(f, &f.checks) }

// Wake is the machine waking up.
func (f *Fake) Wake() { f.wake.call() }

func (f *Fake) OpenExternal(url string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.opened = append(f.opened, url)
	return nil
}

func (f *Fake) OpenPath(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.openedPaths = append(f.openedPaths, path)
	return f.NoApp
}

func (f *Fake) Reveal(path string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.revealed = append(f.revealed, path)
	return nil
}

func (f *Fake) FileIcon(string, int) ([]byte, error) { return nil, nil }
func (f *Fake) TypeIcon(string, int) ([]byte, error) { return nil, nil }
func (f *Fake) Clipboard() string                    { return locked(f, &f.text) }

func (f *Fake) Copy(text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.text = text
}

func (f *Fake) Beep() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.beeps++
}

func (f *Fake) Ask(q native.Question) (int, error) {
	f.mu.Lock()
	f.asked = append(f.asked, q)
	fn := f.Answer
	f.mu.Unlock()
	if fn == nil {
		return q.Cancel, nil
	}
	return fn(q), nil
}

func (f *Fake) PickFolder(string, string) (string, error)        { return f.Folder, nil }
func (f *Fake) PickFiles(string, string, bool) ([]string, error) { return f.Files, nil }
func (f *Fake) SaveAs(string, string) (string, error)            { return f.Save, nil }

func (f *Fake) Notify(n native.Notification) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.NotifyErr != nil {
		return f.NotifyErr
	}
	f.notifications = append(slices.DeleteFunc(f.notifications, func(o native.Notification) bool { return o.ID == n.ID }), n)
	return nil
}

func (f *Fake) CloseNotification(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.notifications = slices.DeleteFunc(f.notifications, func(o native.Notification) bool { return o.ID == id })
}

func (f *Fake) OnWake(fn func()) (off func()) { return f.wake.add(fn) }

// KeepAwake holds; Holds are the reasons held now, and more than one is a
// mistake.
func (f *Fake) KeepAwake(reason string) (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.holds = append(f.holds, reason)
	return sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		i := slices.Index(f.holds, reason)
		f.holds = slices.Delete(f.holds, i, i+1)
	})
}

// KeepAwakeClosed holds the lid; LidHolds is how often it's held now.
func (f *Fake) KeepAwakeClosed() (release func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lidHolds++
	return sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.lidHolds--
	})
}

func (f *Fake) HasLid() bool  { return !f.NoLid }
func (f *Fake) LidHolds() int { return locked(f, &f.lidHolds) }

func (f *Fake) Holds() []string { return slices.Clone(locked(f, &f.holds)) }

// WatchFolder follows FolderChanged; WatchErr has it fail at once.
func (f *Fake) WatchFolder(ctx context.Context, dir string, changed func()) error {
	f.mu.Lock()
	f.watched = append(f.watched, dir)
	err := f.WatchErr
	f.mu.Unlock()
	if err != nil {
		return err
	}
	defer f.folder.add(changed)()
	changed()
	<-ctx.Done()
	return ctx.Err()
}

// FolderChanged is a change in every folder watched; Watched are the folders
// a watch was asked for.
func (f *Fake) FolderChanged()    { f.folder.call() }
func (f *Fake) Watched() []string { return slices.Clone(locked(f, &f.watched)) }

// Watching is how many watches are up now: one that was asked for and ended
// isn't counted.
func (f *Fake) Watching() int {
	f.folder.mu.Lock()
	defer f.folder.mu.Unlock()
	return len(f.folder.fns)
}

func (f *Fake) GuidePermission(ctx context.Context, p native.Permission, app, name string) (bool, error) {
	if f.Guide != nil {
		return f.Guide(ctx, p, app, name)
	}
	<-ctx.Done()
	return false, ctx.Err()
}

func (f *Fake) OpenPrivacySettings(p native.Permission) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Settings = append(f.Settings, p)
	return nil
}

func (f *Fake) StoreUpdates() bool { return f.Store }

func (f *Fake) CheckForUpdates() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.checks++
}

func (f *Fake) AvailableUpdate() string    { return locked(f, &f.available) }
func (f *Fake) LastUpdateCheck() time.Time { return locked(f, &f.checked) }

func (f *Fake) AutoUpdate() (check, download bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.noCheck, f.download
}

func (f *Fake) SetAutoUpdate(check, download bool) {
	f.mu.Lock()
	f.noCheck, f.download = !check, download
	f.mu.Unlock()
	f.change.call()
}

func (f *Fake) OnUpdateChange(fn func()) (off func())    { return f.change.add(fn) }
func (f *Fake) OnUpdateInstalled(fn func()) (off func()) { return f.installed.add(fn) }

// FindUpdate is a check that found version ("" for none).
func (f *Fake) FindUpdate(version string, at time.Time) {
	f.mu.Lock()
	f.available, f.checked = version, at
	f.mu.Unlock()
	f.change.call()
}

// InstallUpdate is the update window having installed a version.
func (f *Fake) InstallUpdate() { f.installed.call() }

func (f *Fake) RolledBack() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	v := f.Undone
	f.Undone = ""
	return v
}

func (f *Fake) Relaunch() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.relaunched++
}

func (f *Fake) GlobalShortcut(keys string, fn func(), bound func(string)) (off func(), err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ShortcutErr != nil {
		return func() {}, f.ShortcutErr
	}
	if slices.Contains(f.Taken, keys) {
		return func() {}, errors.New("the shortcut is taken")
	}
	if f.shortcuts == nil {
		f.shortcuts = map[string]func(){}
	}
	f.shortcuts[keys], f.bound = fn, bound
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		delete(f.shortcuts, keys)
	}, nil
}

// Press presses a system-wide shortcut, and is false if none is registered.
func (f *Fake) Press(keys string) bool {
	f.mu.Lock()
	fn := f.shortcuts[keys]
	f.mu.Unlock()
	if fn == nil {
		return false
	}
	fn()
	return true
}

// Shortcuts are the system-wide ones held now.
func (f *Fake) Shortcuts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Sorted(maps.Keys(f.shortcuts))
}

// Bind is a Wayland desktop saying which keys the last shortcut got.
func (f *Fake) Bind(keys string) { locked(f, &f.bound)(keys) }

// Panel is a panel that isn't there: draw its Options.View with a ui.Tester.
type Panel struct {
	Options native.PanelOptions
	Shows   int
	Height  int // SetHeight's
	visible bool
}

// Panels are those made so far.
func (f *Fake) Panels() []*Panel { return slices.Clone(locked(f, &f.panels)) }

func (f *Fake) NewPanel(o native.PanelOptions) native.Panel {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := &Panel{Options: o}
	f.panels = append(f.panels, p)
	return p
}

func (p *Panel) Show()           { p.visible = true; p.Shows++ }
func (p *Panel) Visible() bool   { return p.visible }
func (p *Panel) SetHeight(h int) { p.Height = h }

// Hide is the app's, and what the user going elsewhere does.
func (p *Panel) Hide() {
	if p.visible {
		p.visible = false
		p.Options.OnHide()
	}
}

// listeners are the functions some event runs.
type listeners struct {
	mu   sync.Mutex
	next int
	fns  map[int]func()
}

func (l *listeners) add(fn func()) (off func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fns == nil {
		l.fns = map[int]func(){}
	}
	id := l.next
	l.next++
	l.fns[id] = fn
	return func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		delete(l.fns, id)
	}
}

func (l *listeners) call() {
	l.mu.Lock()
	fns := make([]func(), 0, len(l.fns))
	for _, fn := range l.fns {
		fns = append(fns, fn)
	}
	l.mu.Unlock()
	for _, fn := range fns {
		fn()
	}
}
