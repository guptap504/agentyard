//go:build linux && !android && (amd64 || arm64 || loong64)

package linux

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Starting at login follows the XDG autostart specification: a desktop
// entry in $XDG_CONFIG_HOME/autostart, named after the app's desktop
// entry (GLib's program name once Init has set it, else the package slug,
// else the executable's base name) so systemd and xdg-desktop-portal
// match the autostarted process to the installed desktop entry.

func autostartPath(name string) string {
	return filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "autostart", desktopName(name)+".desktop")
}

func autostartName(id, slug string) string {
	if gGetPrgname != nil {
		if name := goStr(gGetPrgname()); name != "" {
			return name
		}
	}
	if slug != "" {
		return slug
	}
	if exe, err := os.Executable(); err == nil {
		if base := filepath.Base(exe); base != "" && base != "." && base != string(filepath.Separator) {
			return base
		}
	}
	return id
}

// autostartEntries returns the autostart entry path and, when earlier MyGo
// versions wrote one named after id instead of the desktop entry, that
// legacy path so toggling or checking open-at-login handles upgrades cleanly.
func autostartEntries(id, slug string) (path, legacy string) {
	path = autostartPath(autostartName(id, slug))
	if id != "" {
		if p := autostartPath(id); p != path {
			legacy = p
		}
	}
	return path, legacy
}

func (a appController) SetOpenAtLogin(open bool, id, slug, name, arg string) error {
	path, legacy := autostartEntries(id, slug)
	if !open {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if legacy != "" {
			if err := os.Remove(legacy); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	exe, err := executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	entry := "[Desktop Entry]\nType=Application\nName=" + entryString(name) + "\nExec=" + execArg(exe) + " " + arg +
		"\nTerminal=false\nX-GNOME-Autostart-enabled=true\n"
	if err := writeFileAtomic(path, []byte(entry)); err != nil {
		return err
	}
	if legacy != "" {
		if err := os.Remove(legacy); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

func autostartEnabled(path string) (exists, enabled bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return false, false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case "Hidden=true", "X-GNOME-Autostart-enabled=false":
			return true, false // turned off in the desktop's settings
		}
	}
	return true, true
}

func (a appController) OpenAtLogin(id, slug, name, arg string) bool {
	path, legacy := autostartEntries(id, slug)
	if exists, enabled := autostartEnabled(path); exists {
		return enabled
	}
	if legacy != "" {
		_, enabled := autostartEnabled(legacy)
		return enabled
	}
	return false
}

// OpenedAtLogin reports false: the autostart entry passes the login
// argument instead.
func (a appController) OpenedAtLogin() bool { return false }
