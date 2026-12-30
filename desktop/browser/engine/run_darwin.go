package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	c "github.com/guptap504/agentyard/desktop/browser/cef"
)

// AppKit and Chromium want the first thread.
func init() { runtime.LockOSThread() }

func main() {
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "--type=") {
			os.Exit(helper())
		}
	}
	os.Exit(begin(os.Args[1:]))
}

func run(o options) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	// It's what assemble made if it runs from there.
	app := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	if filepath.Base(exe) != bundle || filepath.Ext(app) != ".app" {
		if app, err = assemble(exe, o.framework, o.data); err != nil {
			return fmt.Errorf("preparing the browser: %w", err)
		}
		args := []string{os.Args[1], "--framework", o.framework, "--data", o.data, "--port", o.port, "--ads", o.ads}
		return syscall.Exec(filepath.Join(contents(app), "MacOS", bundle), append([]string{bundle}, args...), os.Environ())
	}
	os.Args[0] = exe
	o.framework = frameworkPath(app)
	if err := frameworks(); err != nil {
		return err
	}
	return serve(o, map[uintptr]string{
		c.CefSettings_FrameworkDirPath: o.framework, c.CefSettings_MainBundlePath: app, c.CefSettings_BrowserSubprocessPath: helperPath(app),
	})
}

func (*engine) prepare() error { return errors.Join(application(), attentive()) }

// sandbox is nothing here: each helper shuts itself in (c.Sandbox).
func sandbox() c.P { return 0 }

// shut shuts a helper in Chromium's sandbox, before it loads Chromium, and
// says where that is.
func shut() (framework string, err error) {
	for _, a := range os.Args[1:] {
		if v, ok := strings.CutPrefix(a, "--framework-dir-path="); ok {
			framework = v
		}
	}
	return framework, c.Sandbox(framework)
}

// framed is for the window of the developer tools, Chromium's own: macOS gives
// it a frame.
func framed(*engine, *page, c.P, c.P) (client c.P) { return 0 }

// switches are Chromium's that only macOS needs.
func switches(options) map[string]string {
	// Chromium keeps the key to the profile's cookies in the user's Keychain,
	// which would ask for a password at every new version of this program. The
	// profile is readable by the user only.
	return map[string]string{"use-mock-keychain": ""}
}
