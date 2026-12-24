package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/ebitengine/purego"
	"github.com/egoist/mygo"
	"github.com/guptap504/agentyard/internal/proc"
	"github.com/guptap504/agentyard/internal/update"
)

// runInstalled, in an AppImage, installs the app it holds and becomes that
// one; elsewhere it does nothing. The daemon and the agents outlive the app,
// and run the agentyard beside it, while an AppImage's files are gone once
// it exits. So the first run, and a newer AppImage's, copies them to
// ~/.local/share/agentyard/app, where the Wails app was too, and updates
// keep that copy current. An older AppImage never undoes an update.
func runInstalled() (bool, error) {
	mount := os.Getenv("APPDIR")
	exe, err := os.Executable()
	if err != nil || os.Getenv("APPIMAGE") == "" || mount == "" {
		return false, nil
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return false, err
	}
	if m, err := filepath.EvalSymlinks(mount); err != nil || !strings.HasPrefix(exe, m+"/") {
		return false, nil // started by an AppImage, but not one of ours
	}
	data := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(data) {
		home, err := os.UserHomeDir()
		if err != nil {
			return false, err
		}
		data = filepath.Join(home, ".local", "share")
	}
	dest := filepath.Join(data, "agentyard", "app")
	if err := install(filepath.Dir(exe), dest); err != nil {
		say("Not installed in " + dest + ": " + err.Error())
		return false, err
	}
	if err := integrate(data, dest); err != nil {
		fmt.Fprintln(os.Stderr, "agentyard: the app menu:", err)
	}
	// The copy isn't in an AppImage: it updates itself as a folder.
	var env []string
	for _, kv := range os.Environ() {
		switch k, _, _ := strings.Cut(kv, "="); k {
		case "APPIMAGE", "APPDIR", "ARGV0", "OWD":
		default:
			env = append(env, kv)
		}
	}
	to := filepath.Join(dest, filepath.Base(exe))
	err = syscall.Exec(to, append([]string{to}, os.Args[1:]...), env)
	err = fmt.Errorf("%s can't be started: %w (is its disk mounted noexec?)", to, err)
	say(err.Error())
	return false, err
}

const program = "agentyard-gui"

// checkGTK says what to install where MyGo's GTK is missing or too old.
var checkGTK = func() error {
	const need = "agentyard needs GTK 4.14 or later from your system"
	lib, err := purego.Dlopen("libgtk-4.so.1", purego.RTLD_LAZY|purego.RTLD_GLOBAL)
	if err != nil {
		return errors.New(need + ": install libgtk-4-1 (Debian, Ubuntu) or gtk4 (Fedora, Arch)")
	}
	var major, minor func() uint32
	purego.RegisterLibFunc(&major, lib, "gtk_get_major_version")
	purego.RegisterLibFunc(&minor, lib, "gtk_get_minor_version")
	if a, b := major(), minor(); a != 4 || b < 14 {
		return fmt.Errorf("%s, which has %d.%d: a newer release of your system has it", need, a, b)
	}
	return nil
}

// install copies the app in src to dest unless the one there is as new.
func install(src, dest string) error {
	_, mine, err := update.Root(filepath.Join(src, program))
	if err != nil {
		return err
	}
	if _, have, err := update.Root(filepath.Join(dest, program)); err == nil && mygo.CompareUpdateVersions(have.Version, mine.Version) >= 0 {
		return nil
	}
	// Before the one there goes, which may run where this one can't.
	if err := checkGTK(); err != nil {
		return err
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// One at a time: a second double-click comes before the first is done.
	lock, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer lock.Close() // which unlocks it
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	if _, have, err := update.Root(filepath.Join(dest, program)); err == nil && mygo.CompareUpdateVersions(have.Version, mine.Version) >= 0 {
		return nil
	}
	tmp, err := os.MkdirTemp(dir, ".app.appimage-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	next, old := filepath.Join(tmp, "app"), filepath.Join(tmp, "old")
	if err := copyTree(src, next); err != nil {
		return err
	}
	// Programs of the old one that run go on: their files are only unlinked.
	if err := os.Rename(dest, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(next, dest); err != nil {
		return errors.Join(err, os.Rename(old, dest))
	}
	return nil
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, to)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(to, b, info.Mode().Perm()|0o600)
	})
}

// integrate puts the app in the app menu, with its icons: the entry the
// Wails app wrote, for the same path. It writes only what differs.
func integrate(data, dest string) error {
	exe := filepath.Join(dest, program)
	// Exec's quoting (the Desktop Entry spec), which % escapes too.
	quoted := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, `%`, `%%`).Replace(exe)
	entry := `[Desktop Entry]
Type=Application
Name=agentyard
Comment=Coding agents in their own sandboxes, linked across machines
Exec="` + quoted + `" %u
TryExec=` + exe + `
Icon=agentyard
Categories=Development;
Terminal=false
StartupWMClass=agentyard-gui
`
	icons, err := filepath.Glob(filepath.Join(os.Getenv("APPDIR"), "usr/share/icons/hicolor/*/apps/"+program+".png"))
	if err != nil {
		return err
	}
	for _, icon := range icons {
		b, err := os.ReadFile(icon)
		if err != nil {
			return err
		}
		size := filepath.Base(filepath.Dir(filepath.Dir(icon)))
		if _, err := writeChanged(filepath.Join(data, "icons/hicolor", size, "apps/agentyard.png"), b); err != nil {
			return err
		}
	}
	apps := filepath.Join(data, "applications")
	changed, err := writeChanged(filepath.Join(apps, "agentyard.desktop"), []byte(entry))
	if changed {
		_ = proc.Command("update-desktop-database", "-q", apps).Run() // not everywhere
	}
	return err
}

func writeChanged(path string, b []byte) (bool, error) {
	if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, b) {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path+".new", b, 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(path+".new", path)
}

// say tells a person who started the app from a file manager, before there
// is a window: a notification, or a dialog where nothing shows those.
func say(msg string) {
	for _, c := range [][]string{
		{"notify-send", "agentyard", msg}, {"zenity", "--error", "--no-markup", "--text", msg}, {"kdialog", "--error", msg}, {"xmessage", msg},
	} {
		if proc.Command(c[0], c[1:]...).Run() == nil {
			return
		}
	}
}
