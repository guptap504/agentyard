package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"

	"github.com/ebitengine/purego"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// Chromium wants the first thread.
func init() { runtime.LockOSThread() }

func main() {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "--type=") {
			fmt.Fprintln(os.Stderr, "agentyard-browser: it was built without -ldflags=-E=main.start, which Chromium's helpers need")
			os.Exit(1)
		}
	}
	if len(os.Args) == 2 && os.Args[1] == "able" { // asked before Chromium is downloaded (browsercheck.Able)
		if err := sandboxed(); err != nil {
			fmt.Fprintln(os.Stderr, "agentyard-browser:", err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(begin(os.Args[1:]))
}

func run(o options) error {
	for _, ok := range []func() error{sandboxed, func() error { return libraries(o.framework) }} {
		if err := ok(); err != nil {
			return err
		}
	}
	noDumps()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.Setenv(envLibrary, filepath.Join(o.framework, c.Library)); err != nil {
		return err
	}
	if _, err := fmt.Sscanf(o.screen, "%dx%d", &screen.w, &screen.h); err != nil || screen.w <= 0 || screen.h <= 0 {
		screen.w, screen.h = 1440, 900
	}
	trial.with = o.gpu
	return serve(o, map[uintptr]string{
		c.CefSettings_ResourcesDirPath: o.framework, c.CefSettings_LocalesDirPath: filepath.Join(o.framework, "locales"), c.CefSettings_BrowserSubprocessPath: exe,
	})
}

// noDumps has the system keep no memory of this program or its helpers when one
// crashes. With a reporter of its own (systemd-coredump, apport) it reads all
// that a page had set aside first, and Chromium hears of the crash only then:
// after more than a minute, with the page still as it was. A limit of 0 is
// for files alone; one byte is how the kernel is told to start no reporter.
func noDumps() {
	var l syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_CORE, &l) == nil && l.Max >= 1 {
		l.Cur = 1
		_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &l)
	}
}

// sandbox is nothing here: Chromium's zygote shuts the helpers in.
func sandbox() c.P { return 0 }

func (e *engine) prepare() error {
	// On Wayland only the program with the keyboard gets at the clipboard, and
	// that's the app.
	e.clip.apart = server() != "x11" || os.Getenv("WAYLAND_DISPLAY") != ""
	return nil
}

// server is where Chromium's own windows go, the developer tools, and what gives
// it pictures of the GPU's. Pages are painted for the app with none, too. On
// Wayland it's the X server that desktops have there for older programs: as a
// Wayland program itself Chromium takes a page's scale from the page's window,
// of which there's none, and paints for a scale of 1.
var server = sync.OnceValue(func() string {
	if os.Getenv("DISPLAY") != "" && opens() {
		return "x11"
	}
	return "headless"
})

// opens reports whether the X server lets us in. Chromium would end if not.
func opens() bool {
	x, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW)
	if err != nil {
		return false
	}
	var open func(name *byte) uintptr
	var shut func(uintptr) int32
	purego.RegisterLibFunc(&open, x, "XOpenDisplay")
	purego.RegisterLibFunc(&shut, x, "XCloseDisplay")
	d := open(nil)
	if d != 0 {
		shut(d)
	}
	return d != 0
}

// shares reports whether Chromium can have its pictures in the GPU: it takes the
// X server's way of sharing them, which one on another computer hasn't.
var shares = func() bool {
	if server() != "x11" {
		return false
	}
	x, err := purego.Dlopen("libX11.so.6", purego.RTLD_NOW)
	if err != nil {
		return false
	}
	var open func(name *byte) uintptr
	var has func(display uintptr, name string, code, event, failure *int32) int32
	var shut func(uintptr) int32
	purego.RegisterLibFunc(&open, x, "XOpenDisplay")
	purego.RegisterLibFunc(&has, x, "XQueryExtension")
	purego.RegisterLibFunc(&shut, x, "XCloseDisplay")
	d := open(nil)
	if d == 0 {
		return false
	}
	defer shut(d)
	var n [3]int32
	return has(d, "DRI3", &n[0], &n[1], &n[2]) != 0
}

// now runs f, which gives a page an event of the app's. CEF has those of now
// on Linux.
func now(f func()) { f() }

// display is the main screen's size, in points, which the app knows.
func display() (w, h int) { return screen.w, screen.h }

var screen struct{ w, h int }

// languages are the user's, for pages to choose from.
func languages() string {
	var out []string
	add := func(l string) {
		l, _, _ = strings.Cut(l, ".")
		l, _, _ = strings.Cut(l, "@")
		if l = strings.ReplaceAll(l, "_", "-"); l == "" || l == "C" || l == "POSIX" {
			return
		}
		for _, x := range out {
			if x == l {
				return
			}
		}
		out = append(out, l)
	}
	for l := range strings.SplitSeq(os.Getenv("LANGUAGE"), ":") {
		add(l)
	}
	for _, n := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(n); v != "" {
			add(v)
			break
		}
	}
	return strings.Join(out[:min(len(out), 5)], ",")
}

// downloads is the user's Downloads folder, which has another name in other
// languages (xdg-user-dirs).
func downloads() string {
	home, _ := os.UserHomeDir()
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	b, _ := os.ReadFile(filepath.Join(config, "user-dirs.dirs"))
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "XDG_DOWNLOAD_DIR="); ok {
			v = strings.TrimSuffix(strings.TrimPrefix(v, `"`), `"`)
			if rest, ok := strings.CutPrefix(v, "$HOME"); ok {
				v = home + rest
			}
			if v = strings.ReplaceAll(v, `\`, ""); filepath.IsAbs(v) && filepath.Clean(v) != filepath.Clean(home) { // home itself is for none
				return filepath.Clean(v)
			}
		}
	}
	return filepath.Join(home, "Downloads")
}

// framed is for the window of the developer tools, Chromium's own: it has a frame.
func framed(*engine, *page, c.P, c.P) (client c.P) { return 0 }

// extra are switches that a test adds.
var extra map[string]string

// switches are Chromium's that only Linux needs.
func switches(o options) map[string]string {
	m := map[string]string{
		"ozone-platform": server(),
		// OpenGL as the system has it. Chromium would look for an X server
		// first.
		"use-angle": "gl-egl",
		// The key to the profile's cookies would be in the user's keyring,
		// which may ask for a password. The profile is readable by the user
		// only.
		"password-store": "basic",
		// Chromium looks for a mouse itself, and without a window finds none:
		// pages would have no hover styles. A page gets a mouse's events only,
		// which these say (blink::mojom::PointerType and HoverType).
		"blink-settings": "primaryPointerType=4,availablePointerTypes=4,primaryHoverType=2,availableHoverTypes=2",
	}
	if o.dark {
		m["force-dark-mode"] = ""
	}
	// In a container /dev/shm is often 64 MB, and a page that fills it
	// crashes. Files take longer.
	const enough = 256 << 20
	var fs syscall.Statfs_t
	if err := syscall.Statfs("/dev/shm", &fs); err != nil || fs.Bavail*uint64(fs.Bsize) < enough || syscall.Access("/dev/shm", 2) != nil {
		m["disable-dev-shm-usage"] = ""
	}
	maps.Copy(m, extra)
	return m
}

// fine is what CEF takes for d points that a touchpad scrolls.
func fine(_ *float64, d int, _ bool) int { return d }
