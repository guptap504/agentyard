package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/guptap504/agentyard/internal/update"
)

// writeApp makes an app's folder as an AppImage or an install has it.
func writeApp(t *testing.T, dir, version, only string) {
	t.Helper()
	for name, mode := range map[string]os.FileMode{program: 0o755, "agentyard": 0o755, "linux-arm64/agentyard": 0o755, only: 0o644} {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(version), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := update.WriteRelease(dir, update.Release{Version: version, Platform: "linux-amd64"}); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestInstallFromAppImage(t *testing.T) {
	gtk := checkGTK
	defer func() { checkGTK = gtk }()
	checkGTK = func() error { return nil }
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "mount"), filepath.Join(dir, "data", "agentyard", "app")
	writeApp(t, src, "0.9.0", "libghostty-vt.so")

	if err := install(src, dest); err != nil {
		t.Fatal(err)
	}
	// Over the Wails app's: its files go.
	os.RemoveAll(dest)
	writeApp(t, dest, "0.8.5", "of-the-wails-app")
	checkGTK = func() error { return errors.New("too old") }
	if err := install(src, dest); err == nil || read(t, filepath.Join(dest, program)) != "0.8.5" {
		t.Errorf("without its GTK: %v; the app there is %s", err, read(t, filepath.Join(dest, program)))
	}
	checkGTK = func() error { return nil }
	if err := install(src, dest); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{program, "agentyard", "linux-arm64/agentyard", "libghostty-vt.so"} {
		if got := read(t, filepath.Join(dest, name)); got != "0.9.0" {
			t.Errorf("%s is of %s", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, "of-the-wails-app")); err == nil {
		t.Error("a file of the Wails app is left")
	}
	if info, _ := os.Stat(filepath.Join(dest, "agentyard")); info.Mode()&0o100 == 0 {
		t.Error("the command can't run")
	}
	// Never back over what an update installed.
	writeApp(t, dest, "0.10.0", "libghostty-vt.so")
	if err := install(src, dest); err != nil || read(t, filepath.Join(dest, program)) != "0.10.0" {
		t.Errorf("an older AppImage undid an update: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Dir(dest)); len(left) != 1 {
		t.Errorf("left beside the app: %v", left)
	}
}

func TestAppMenu(t *testing.T) {
	dir := t.TempDir()
	mount, data := filepath.Join(dir, "mount"), filepath.Join(dir, "da$ta")
	icon := "icons/hicolor/256x256/apps/"
	os.MkdirAll(filepath.Join(mount, "usr/share", icon), 0o755)
	os.WriteFile(filepath.Join(mount, "usr/share", icon, program+".png"), []byte("png"), 0o644)
	t.Setenv("APPDIR", mount)
	if err := integrate(data, filepath.Join(data, "agentyard/app")); err != nil {
		t.Fatal(err)
	}
	entry := read(t, filepath.Join(data, "applications/agentyard.desktop"))
	if !strings.Contains(entry, "\nStartupWMClass=agentyard\n") || !strings.Contains(entry, `da\$ta/agentyard/app/agentyard-gui" %u`) || read(t, filepath.Join(data, icon, "agentyard.png")) != "png" {
		t.Errorf("the entry:\n%s", entry)
	}
}

// Not in an AppImage, or in another's (a terminal's), it does nothing.
func TestNotInAppImage(t *testing.T) {
	t.Setenv("APPIMAGE", "/x/Terminal.AppImage")
	t.Setenv("APPDIR", t.TempDir())
	if ran, err := runInstalled(); ran || err != nil {
		t.Errorf("%v, %v", ran, err)
	}
}

// Opened several times at once, it's installed once and each goes on.
func TestInstallAtOnce(t *testing.T) {
	gtk := checkGTK
	defer func() { checkGTK = gtk }()
	checkGTK = func() error { return nil }
	dir := t.TempDir()
	src, dest := filepath.Join(dir, "mount"), filepath.Join(dir, "data", "agentyard", "app")
	writeApp(t, src, "0.9.0", "new")
	writeApp(t, dest, "0.8.5", "old")
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := install(src, dest); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if v := read(t, filepath.Join(dest, program)); v != "0.9.0" {
		t.Error("installed", v)
	}
}

// Without a notification service it's said in a dialog.
func TestSay(t *testing.T) {
	dir := t.TempDir()
	for name, script := range map[string]string{"notify-send": "exit 1", "kdialog": `echo "$2" > "$0.said"`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	say("needs GTK")
	if got := read(t, filepath.Join(dir, "kdialog.said")); got != "needs GTK\n" {
		t.Errorf("said %q", got)
	}
}

// A start that fails before there's a window (here the app's folder can't
// be made) is said to a person who has no terminal to read it in.
func TestFailedStartIsSaid(t *testing.T) {
	if os.Getenv("AGENTYARD_TEST_MAIN") != "" {
		main()
		return
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	for name, text := range map[string]string{"file": "", "notify-send": "#!/bin/sh\necho \"$2\" > \"$0.said\"\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	c := exec.Command(os.Args[0], "-test.run=^TestFailedStartIsSaid$")
	c.Env = append(os.Environ(), "AGENTYARD_TEST_MAIN=1", "PATH="+dir, "AGENTYARD_APP_DIR="+filepath.Join(file, "app"))
	if err := c.Run(); err == nil {
		t.Error("it started")
	}
	if got := read(t, filepath.Join(dir, "notify-send.said")); !strings.HasPrefix(got, "agentyard can't start: ") {
		t.Errorf("said %q", got)
	}
}
