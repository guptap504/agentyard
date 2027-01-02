package native

import (
	"context"
	"errors"
	"os"
	"path"
	"runtime"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/permissionflow"
	"github.com/egoist/mygo/plugins/updater"
	mygoui "github.com/egoist/mygo/ui"
	"github.com/guptap504/agentyard/internal/store"
)

// New is this machine's system. Dialogs show on the window parent gives (a
// sheet on macOS), if it gives one.
func New(parent func() *mygo.Window) System {
	if parent == nil {
		parent = func() *mygo.Window { return nil }
	}
	return system{parent}
}

type system struct{ parent func() *mygo.Window }

func (system) OpenExternal(url string) error { return mygo.Shell.OpenExternal(url) }
func (system) OpenPath(path string) error    { return mygo.Shell.OpenPath(path) }
func (system) Reveal(path string) error      { return mygo.Shell.RevealItem(path) }
func (system) FileIcon(path string, size int) ([]byte, error) {
	return mygo.Shell.FileIcon(path, size)
}
func (system) TypeIcon(ext string, size int) ([]byte, error) { return mygo.Shell.TypeIcon(ext, size) }
func (system) Copy(text string)                              { mygo.Clipboard.WriteText(text) }
func (system) Clipboard() string                             { return mygo.Clipboard.ReadText() }
func (system) Beep()                                         { mygo.Shell.Beep() }

func (s system) Ask(q Question) (int, error) {
	o := mygo.MessageOptions{Parent: s.parent(), Message: q.Message, Detail: q.Detail, Buttons: q.Buttons,
		DefaultButton: q.Cancel, CancelButton: q.Cancel}
	if q.Warning {
		o.Type = mygo.MessageWarning
	}
	if q.Destructive >= 0 {
		o.DestructiveButtons = []int{q.Destructive}
	} else if len(q.Buttons) == 2 {
		o.DefaultButton = 1 - q.Cancel // nothing to lose: Enter goes on
	}
	r, err := mygo.Dialog.Message(o)
	if err != nil || r.Button < 0 {
		return q.Cancel, err
	}
	return r.Button, nil
}

func (s system) PickFolder(title, dir string) (string, error) {
	home, _ := os.UserHomeDir()
	dir = startFolder(runtime.GOOS, dir, home)
	ps, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: s.parent(), Title: title, Message: title, DefaultPath: dir, Directory: true, CreateDirectories: true})
	if err != nil || len(ps) == 0 {
		return "", err
	}
	return ps[0], nil
}

func (s system) PickFiles(title, dir string, multiple bool) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: s.parent(), Title: title, Message: title, DefaultPath: dir, Multiple: multiple})
}

func (s system) SaveAs(title, path string) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: s.parent(), Title: title, DefaultPath: path})
}

func (system) Notify(n Notification) error {
	if !mygo.NotificationsSupported() {
		return ErrDenied
	}
	err := notification(n).Show()
	if errors.Is(err, mygo.ErrNotificationsDenied) {
		return ErrDenied
	}
	return err
}

func (system) CloseNotification(id string) {
	if mygo.NotificationsSupported() {
		notification(Notification{ID: id}).Close()
	}
}

func notification(n Notification) *mygo.Notification {
	return mygo.NewNotification(mygo.NotificationOptions{ID: n.ID, Group: n.Group, Title: n.Title, Body: n.Body})
}

func (system) OnWake(fn func()) (off func()) {
	a := mygo.Power.OnResume(fn)
	b := mygo.Network.OnChanged(func(s mygo.NetworkStatus) {
		if s.Online {
			fn()
		}
	})
	return func() { a(); b() }
}

func (system) KeepAwake(reason string) (release func()) { return mygo.Power.KeepAwake(reason, true) }

func (system) WatchFolder(ctx context.Context, dir string, changed func()) error {
	w, err := mygo.WatchFiles(ctx, dir, mygo.FileWatchOptions{Recursive: true, HintsOnly: true, Debounce: 150 * time.Millisecond, MaxDelay: time.Second, Ignore: bulky})
	if err != nil {
		return err
	}
	defer w.Close()
	changed()
	for {
		if _, err := w.Next(ctx); err != nil {
			if werr := w.Err(); werr != nil {
				return werr
			}
			return err
		}
		changed()
	}
}

// bulky are the folders whose changes nobody waits for.
func bulky(p string, dir bool) bool {
	if !dir {
		return false
	}
	switch path.Base(p) {
	case "node_modules", ".venv", "__pycache__":
		return true
	case "objects", "lfs", "logs":
		return path.Base(path.Dir(p)) == ".git"
	}
	return false
}

var permissions = map[Permission]permissionflow.Permission{
	ScreenRecording: permissionflow.ScreenRecording,
	Accessibility:   permissionflow.Accessibility,
}

func (system) GuidePermission(ctx context.Context, p Permission, app, name string) (bool, error) {
	q, ok := permissions[p]
	if !ok {
		return false, errors.ErrUnsupported
	}
	st, err := permissionflow.Guide(ctx, q, permissionflow.GuideOptions{App: app, Name: name})
	return st == permissionflow.Granted, err
}

func (system) OpenPrivacySettings(p Permission) error {
	q, ok := permissions[p]
	if !ok {
		return errors.ErrUnsupported
	}
	return permissionflow.OpenSettings(q)
}

// UseUpdater has the app update itself, unless the Microsoft Store does it.
// Before the app runs.
func UseUpdater() {
	if !inStore {
		mygo.Use(updater.New(updater.Options{Interval: 6 * time.Hour, OfferRelaunch: true}))
	}
}

var _, inStore = store.Current()

// UpdateMenuItem is the menu bar's "Check for Updates…".
func UpdateMenuItem() *mygo.MenuItem {
	if inStore {
		return &mygo.MenuItem{Label: "Check for Updates…", Click: func(*mygo.MenuItem, *mygo.Window) { system{}.CheckForUpdates() }}
	}
	return updater.MenuItem()
}

func (system) StoreUpdates() bool { return inStore }

func (system) CheckForUpdates() {
	if inStore {
		_ = mygo.Shell.OpenExternal("ms-windows-store://downloadsandupdates")
		return
	}
	updater.CheckForUpdates()
}

func (system) AvailableUpdate() string {
	if inStore {
		return ""
	}
	return updater.AvailableVersion()
}

func (system) LastUpdateCheck() time.Time {
	if inStore {
		return time.Time{}
	}
	return updater.LastCheck()
}

func (system) AutoUpdate() (check, download bool) {
	if inStore {
		return false, false
	}
	return updater.AutomaticChecks(), updater.AutomaticDownloads()
}

func (system) SetAutoUpdate(check, download bool) {
	if !inStore {
		updater.SetAutomaticChecks(check)
		updater.SetAutomaticDownloads(download)
	}
}

func (system) OnUpdateChange(fn func()) (off func()) {
	if inStore {
		return func() {}
	}
	return updater.OnChange(fn)
}

func (system) OnUpdateInstalled(fn func()) (off func()) {
	if inStore {
		return func() {}
	}
	return updater.OnInstalled(fn)
}

func (system) RolledBack() string { return mygo.Updater.RolledBack() }
func (system) Relaunch()          { mygo.App.Relaunch() }

// Quiet registers no system-wide shortcut and has no panel take the keyboard:
// for the end-to-end tests' build. Set it before the app runs.
var Quiet bool

func (system) GlobalShortcut(keys string, fn func(), bound func(keys string)) (off func(), err error) {
	if Quiet {
		return func() {}, nil
	}
	if err := mygo.GlobalShortcut.RegisterWith(keys, mygo.GlobalShortcutOptions{Description: "Find an agent", OnKeys: bound}, fn); err != nil {
		return func() {}, err
	}
	return func() { mygo.GlobalShortcut.Unregister(keys) }, nil
}

type panel struct {
	w    *mygo.Window
	most int // its height at most
}

func (s system) NewPanel(o PanelOptions) Panel {
	w := mygo.NewWindow(mygo.WindowOptions{Title: o.Title, Width: o.Width, Height: o.Height, Panel: true, Hidden: true, Frameless: true,
		Transparent: true, Vibrancy: mygo.VibrancyPopover, CornerRadius: 14, DisableResize: true, Content: mygoui.View(o.View)})
	w.OnClose(func(e *mygo.CloseEvent) {
		if !e.Quitting { // kept open then, it would cancel the quit
			e.PreventDefault()
			w.Hide()
		}
	})
	w.OnBlur(w.Hide)
	w.OnHide(o.OnHide)
	// Off macOS the app ends with its main window; a hidden panel would keep
	// it running with nothing on screen.
	if main := s.parent(); main != nil && runtime.GOOS != "darwin" {
		main.OnClosed(w.Destroy)
	}
	return panel{w, o.Height}
}

func (p panel) Show() {
	if Quiet {
		p.w.ShowInactive()
		return
	}
	// A third of the way down, as such panels are. (Under Wayland the desktop
	// places it, on the display in use.)
	d := mygo.Screen.DisplayNearestPoint(mygo.Screen.CursorScreenPoint())
	w, _ := p.w.Size()
	p.w.SetPosition(d.WorkArea.X+(d.WorkArea.Width-w)/2, d.WorkArea.Y+(d.WorkArea.Height-p.most)/3)
	p.w.Show()
}

func (p panel) Hide()         { p.w.Hide() }
func (p panel) Visible() bool { return p.w.IsVisible() }

func (p panel) SetHeight(h int) {
	if w, was := p.w.Size(); was != h {
		p.w.SetSize(w, h)
	}
}

// startFolder is where the folder picker starts: with none given, GTK's
// shows recent files, which has no folder to pick.
func startFolder(goos, dir, home string) string {
	if dir == "" && goos == "linux" {
		return home
	}
	return dir
}
