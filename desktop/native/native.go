// Package native is what the app asks of the operating system, behind one
// interface, so that no test opens a real dialog, notification or browser
// (nativetest.Fake stands in). New(nil) is the system itself, through MyGo.
//
// Agents write files, links and text that reach the app, so this interface
// has no way to delete, and core/open.go alone decides which links leave
// (OpenExternal) and which files open (OpenPath): never one that would run.
//
// Everything here is this machine's. For an agent on another machine, don't
// offer it (Reveal and the like) and don't guess a local path.
package native

import (
	"context"
	"errors"
	"time"
)

// ErrDenied: the user told the system to show no notifications of ours, or
// this build can't show any (macOS: an app outside a bundle).
var ErrDenied = errors.New("the system shows no notifications of agentyard")

// System is the operating system. Its methods may be called from any
// goroutine. The ones that ask the user block until the answer, and Notify
// may: never call those on the UI goroutine (desktop/ui/app's App has them
// ready made).
type System interface {
	// OpenExternal opens a URL in the app the system has for it. Only for
	// constants of our own code and core/open.go.
	OpenExternal(url string) error
	// OpenPath opens a file of this machine in the app the system has for its
	// kind, a folder in the file manager. Only for core/open.go, which has
	// seen that it wouldn't run.
	OpenPath(path string) error
	// Reveal shows a file or folder of this machine, selected, in its folder.
	Reveal(path string) error
	// FileIcon and TypeIcon are the system's icons (a PNG, size in pixels) of
	// a file here and of an extension.
	FileIcon(path string, size int) ([]byte, error)
	TypeIcon(ext string, size int) ([]byte, error)
	Copy(text string)
	Clipboard() string
	Beep()

	// Ask shows the system's message dialog and returns the index of the
	// button chosen. Escape and closing it are Cancel's.
	Ask(Question) (int, error)
	// PickFolder and PickFiles are the system's pickers; "" and nil when
	// cancelled. SaveAs asks where to save.
	PickFolder(title, dir string) (string, error)
	PickFiles(title, dir string, multiple bool) ([]string, error)
	SaveAs(title, path string) (string, error)

	// Notify shows a notification, or replaces the one with its ID that
	// still shows; CloseNotification takes it away.
	Notify(Notification) error
	CloseNotification(id string)

	// OnWake runs fn, on any goroutine, when the machine woke or its network
	// came back: a hint to look at everything again now.
	OnWake(fn func()) (off func())
	// KeepAwake keeps the computer from sleeping by itself until release,
	// and its display from turning off, which would lock it. The system shows people the reason. Only
	// core's awake.go uses it.
	KeepAwake(reason string) (release func())
	// HasLid reports whether this computer has a lid and KeepAwakeClosed
	// works here. KeepAwakeClosed keeps a closed lid from putting it to
	// sleep until release, or the app's end; not while it runs on a battery
	// that's low.
	HasLid() bool
	KeepAwakeClosed() (release func())

	// WatchFolder calls changed when something in or under dir may have
	// changed (not what), and once as the watch is up. It blocks until ctx
	// ends, the folder goes, or the system can't watch it. What tools fill
	// with files by the thousand (node_modules, git's objects) is left out.
	WatchFolder(ctx context.Context, dir string, changed func()) error

	Mac
	Updates
	Shortcuts
	Panels
}

// Question is a message dialog.
type Question struct {
	Message, Detail string
	Buttons         []string // left to right in reading order; the system may turn them around
	Cancel          int      // the safe one, which Escape chooses
	Destructive     int      // the one that deletes or can't be undone, or -1
	Warning         bool
}

// Notification is one notification of the system.
type Notification struct {
	ID    string // stable, per agent or task: a click brings it, also after a restart
	Group string // the agent: they stack together (macOS)
	Title string
	Body  string
}

// Permission is one of the two macOS permissions agents without isolation
// may need. No others are offered.
type Permission string

const (
	ScreenRecording Permission = "screen-recording"
	Accessibility   Permission = "accessibility"
)

// Mac is macOS's privacy settings; elsewhere errors.ErrUnsupported.
type Mac interface {
	// GuidePermission opens the permission's page of System Settings and
	// shows the steps beside it, with the app at the bundle path to add. It
	// blocks until the user closes it, ctx ends, or THIS app has the
	// permission (granted), whichever app the guide is for.
	GuidePermission(ctx context.Context, p Permission, app, name string) (granted bool, err error)
	OpenPrivacySettings(p Permission) error
}

// Updates is the app's self-updater: MyGo's updater plugin, with its own
// window.
type Updates interface {
	// StoreUpdates: the Microsoft Store installed this app and updates it.
	// Then CheckForUpdates opens the Store, and the rest says nothing.
	StoreUpdates() bool
	// CheckForUpdates opens the update window, which checks now, says how it
	// went, and offers to install what it finds. It returns at once.
	CheckForUpdates()
	AvailableUpdate() string // the newer version the last check found, or ""
	LastUpdateCheck() time.Time
	// AutoUpdate is whether it checks by itself, and whether it installs
	// what it finds without asking.
	AutoUpdate() (check, download bool)
	SetAutoUpdate(check, download bool)
	// OnUpdateChange: one of the above changed. OnUpdateInstalled: a newer
	// version is in place, and runs once the app restarts; on Windows and
	// Linux the files beside the app are its already.
	OnUpdateChange(fn func()) (off func())
	OnUpdateInstalled(fn func()) (off func())
	// RolledBack is the version that didn't start and was undone, the first
	// time it's asked after that.
	RolledBack() string
	// Relaunch quits the app and starts it again, the newer version if one
	// is installed.
	Relaunch()
}

// Shortcuts are the system-wide keys. The app has one, the launcher's.
type Shortcuts interface {
	// GlobalShortcut runs fn, on the UI goroutine, whenever keys such as
	// "Alt+Shift+Space" are pressed in any app. It fails when they're taken
	// (macOS doesn't tell: both apps get the key). Under Wayland the desktop
	// binds them, asking the user: bound, on the UI goroutine, then hears the
	// keys it gave, "" for none. Elsewhere bound isn't called.
	GlobalShortcut(keys string, fn func(), bound func(keys string)) (off func(), err error)
}

// Panels are windows over every app.
type Panels interface {
	// NewPanel makes a panel, hidden. Call it, and the panel's methods, on
	// the UI goroutine.
	NewPanel(PanelOptions) Panel
}

// PanelOptions are a panel's.
type PanelOptions struct {
	Title         string
	Width, Height int    // Height is the most it takes
	View          func() // its contents, made once
	OnHide        func() // it hid, whoever hid it
}

// Panel is a window that floats over every app, also one in full screen, and
// takes the keyboard while the app the user is in stays the active one. It
// hides, and doesn't close, on Escape, on the window's close key and when the
// user goes elsewhere; it never keeps the app from quitting.
type Panel interface {
	// Show shows it on the display with the pointer.
	Show()
	Hide()
	Visible() bool
	// SetHeight makes it as high as its contents, its top where it is.
	SetHeight(h int)
}
