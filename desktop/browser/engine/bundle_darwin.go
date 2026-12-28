package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

// Chromium wants to run from an app, with an app for each kind of process
// beside it: macOS gives their windows, menus and permissions by it. A small
// one is made under the data folder, whose programs are all copies of this
// one, and the engine starts again from there. The framework is in it too, as
// the sandbox lets the helpers read nothing outside of it: a clone, which
// takes no room on the disk.
const (
	bundle     = "agentyard Browser"
	bundleID   = "dev.agentyard.browser"
	programDir = "program"
)

// kinds are Chromium's names for its processes' apps.
var kinds = []string{"", " (GPU)", " (Renderer)", " (Plugin)", " (Alerts)"}

func contents(app string) string { return filepath.Join(app, "Contents") }

func helperPath(app string) string {
	n := bundle + " Helper"
	return filepath.Join(contents(app), "Frameworks", n+".app", "Contents", "MacOS", n)
}

func frameworkPath(app string) string {
	return filepath.Join(contents(app), "Frameworks", "Chromium Embedded Framework.framework")
}

// assemble makes the app for this program and framework under data, unless
// it's there, and returns it.
func assemble(exe, framework, data string) (string, error) {
	f, err := os.Open(exe)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	f.Close()
	if err != nil {
		return "", err
	}
	io.WriteString(h, framework) // its folder is its version's
	all := filepath.Join(data, programDir)
	dir := filepath.Join(all, hex.EncodeToString(h.Sum(nil)[:8]))
	app := filepath.Join(dir, bundle+".app")
	if _, err := os.Stat(app); err == nil {
		return app, nil
	}
	if err := os.MkdirAll(all, 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(all, ".new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	made := filepath.Join(tmp, bundle+".app")
	if err := part(contents(made), bundle, bundleID, exe); err != nil {
		return "", err
	}
	for _, k := range kinds {
		id := bundleID + ".helper"
		if k != "" {
			id += "." + strings.ToLower(strings.Trim(k, " ()"))
		}
		n := bundle + " Helper" + k
		if err := part(filepath.Join(contents(made), "Frameworks", n+".app", "Contents"), n, id, exe); err != nil {
			return "", err
		}
	}
	if err := clone(framework, frameworkPath(made)); err != nil {
		return "", err
	}
	// Another engine may have made it meanwhile.
	if err := os.Rename(tmp, dir); err != nil {
		if _, e := os.Stat(app); e != nil {
			return "", err
		}
	}
	// Older ones: the app starts one engine at a time, once the last ended.
	if old, err := os.ReadDir(all); err == nil {
		for _, e := range old {
			if e.Name() != filepath.Base(dir) && !strings.HasPrefix(e.Name(), ".new-") {
				_ = os.RemoveAll(filepath.Join(all, e.Name()))
			}
		}
	}
	return app, nil
}

// part makes an app's Contents with a copy of exe.
func part(contents, name, id, exe string) error {
	mac := filepath.Join(contents, "MacOS")
	for _, d := range []string{mac, filepath.Join(contents, "Resources")} { // Chromium complains without the second
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleExecutable</key><string>%s</string>
<key>CFBundleIdentifier</key><string>%s</string>
<key>CFBundleName</key><string>%[1]s</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleVersion</key><string>1</string>
<key>LSUIElement</key><string>1</string>
<key>NSHighResolutionCapable</key><true/>
<key>NSSupportsAutomaticGraphicsSwitching</key><true/>
</dict></plist>
`, name, id)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o600); err != nil {
		return err
	}
	return clone(exe, filepath.Join(mac, name))
}

// clone copies a file or a folder, sharing its blocks on the disk where it can.
func clone(from, to string) error {
	if unix.Clonefile(from, to, 0) == nil {
		return nil
	}
	info, err := os.Stat(from)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.CopyFS(to, os.DirFS(from))
	}
	b, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, b, 0o700)
}
