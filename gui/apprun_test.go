package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestAppRunAddsTheMenuEntry runs the AppImage's AppRun on a fake AppDir:
// it installs the app's copy, then a desktop entry for that copy, quoted
// for a home with a space, and the hicolor icons, in the user's data dir;
// a second launch rewrites neither.
func TestAppRunAddsTheMenuEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("AppRun is the Linux AppImage's")
	}
	dir := t.TempDir()
	appdir := filepath.Join(dir, "AppDir")
	lib := filepath.Join(appdir, "usr", "lib", "agentyard")
	write := func(p, s string, mode os.FileMode) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(s), mode); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile("build/linux/appimage/AppRun")
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(appdir, "AppRun"), string(b), 0o755)
	write(filepath.Join(lib, "agentyard-gui"), "#!/bin/sh\necho \"ran $0 $*\"\n", 0o755)
	write(filepath.Join(lib, "release.json"), `{"version": "0.8.3"}`+"\n", 0o644)
	for _, size := range []string{"16x16", "512x512"} {
		write(filepath.Join(appdir, "usr/share/icons/hicolor", size, "apps/agentyard.png"), "png "+size, 0o644)
	}
	home := filepath.Join(dir, "my home")
	share := filepath.Join(home, ".local", "share")
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(appdir, "AppRun"), args...)
		cmd.Env = append(os.Environ(), "HOME="+home, "XDG_DATA_HOME=")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("AppRun: %v\n%s", err, out)
		}
		return string(out)
	}
	gui := filepath.Join(share, "agentyard", "app", "agentyard-gui")
	if out := run("--x"); !strings.Contains(out, "ran "+gui+" --x") {
		t.Fatalf("AppRun didn't run the installed copy: %q", out)
	}
	entry := filepath.Join(share, "applications", "agentyard.desktop")
	got, err := os.ReadFile(entry)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[Desktop Entry]\n", "Exec=\"" + gui + "\" %u\n", "TryExec=" + gui + "\n", "Icon=agentyard\n", "StartupWMClass=agentyard-gui\n"} {
		if !strings.Contains(string(got), want) {
			t.Errorf("the entry has no %q:\n%s", want, got)
		}
	}
	for _, size := range []string{"16x16", "512x512"} {
		if b, err := os.ReadFile(filepath.Join(share, "icons/hicolor", size, "apps/agentyard.png")); err != nil || string(b) != "png "+size {
			t.Errorf("icon %s: %q %v", size, b, err)
		}
	}

	// The second launch leaves the entry as it was.
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(entry, old, old); err != nil {
		t.Fatal(err)
	}
	run()
	if fi, err := os.Stat(entry); err != nil || !fi.ModTime().Equal(old) {
		t.Errorf("the second launch rewrote the entry (%v)", err)
	}
}
