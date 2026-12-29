package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/guptap504/agentyard/internal/update"
)

// A throwaway key, made here: mygo's form of it signs as ours does.
func TestKey(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	seed := base64.StdEncoding.EncodeToString(priv.Seed())
	t.Setenv(ourKey, seed+"\n")
	t.Setenv(mygoKey, "another")
	env, err := takeKey()
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv(ourKey) != "" || os.Getenv(mygoKey) != "" {
		t.Error("the key stays in the environment, for every program it starts")
	}
	name, value, _ := strings.Cut(env, "=")
	key, err := base64.StdEncoding.DecodeString(value)
	if err != nil || name != mygoKey || len(key) != ed25519.PrivateKeySize {
		t.Fatalf("%s has %d bytes, %v", name, len(key), err)
	}
	// What internal/update checks, and mygo.json's publicKey is: the raw
	// public half.
	sig := ed25519.Sign(key, []byte("x"))
	if !ed25519.Verify(pub, []byte("x"), sig) || string(ed25519.PrivateKey(key).Public().(ed25519.PublicKey)) != string(pub) {
		t.Error("not the same key")
	}
	if env, err := takeKey(); env != "" || err != nil {
		t.Errorf("without a key: %v", err)
	}
	for _, bad := range []string{"not base64!", base64.StdEncoding.EncodeToString(priv), seed[:20]} {
		t.Setenv(ourKey, bad)
		if env, err := takeKey(); err == nil || env != "" || strings.Contains(err.Error(), bad) {
			t.Error("a bad key was taken, or shown")
		}
	}
}

type config struct {
	Name, Executable, Identifier string
	Updates                      struct{ PublicKey, GitHub string }
}

func TestConfig(t *testing.T) {
	b, err := os.ReadFile("../mygo.json")
	if err != nil {
		t.Fatal(err)
	}
	var c config
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatal(err)
	}
	// The key that installed apps check, and the names their files have.
	if c.Updates.PublicKey != update.PublicKey() || c.Updates.GitHub != update.Repo {
		t.Errorf("mygo.json's updates: %+v", c.Updates)
	}
	if c.Name != "agentyard" || c.Executable != "agentyard-gui" || c.Identifier != "dev.agentyard.app" {
		t.Errorf("the app's identity changed: %+v", c)
	}
}

func TestShipped(t *testing.T) {
	for target, want := range map[string]string{
		"darwin/arm64":  "agentyard agentyard-browser linux-amd64/agentyard linux-arm64/agentyard windows-amd64/agentyard.exe",
		"windows/amd64": "agentyard.exe agentyard-browser.dll linux-amd64/agentyard linux-arm64/agentyard",
		"linux/amd64":   "agentyard agentyard-browser linux-arm64/agentyard windows-amd64/agentyard.exe",
	} {
		goos, goarch, _ := strings.Cut(target, "/")
		var got []string
		for _, s := range shipped(goos, goarch) {
			got = append(got, filepath.ToSlash(s.path))
		}
		if strings.Join(got, " ") != want {
			t.Errorf("%s: %q", target, got)
		}
	}
}

func TestNotes(t *testing.T) {
	repo := fstest.MapFS{
		notesDir + "/v0.9.0.md":  {Data: []byte("- nine\n")},
		notesDir + "/v0.10.0.md": {Data: []byte("### Fixed\n- ten\n")},
		notesDir + "/v0.11.0.md": {Data: []byte("## Fixed\n")},
	}
	text, err := changelog(repo, "0.12.0")
	if err != nil {
		t.Fatal(err)
	}
	last := -1
	for _, s := range []string{"## 0.12.0\n\nSee https://", "## 0.11.0", "## 0.10.0\n\n### Fixed\n- ten", "## 0.9.0\n\n- nine"} {
		if i := strings.Index(text, s); i <= last {
			t.Errorf("%q is at %d in\n%s", s, i, text)
		} else {
			last = i
		}
	}
	for tag, ok := range map[string]bool{"v0.9.0": true, "v0.10.0": true, "v0.13.0-rc.1": true, "0.9.0": false, "v0.11.0": false, "vv0.9.0": false, "libghostty-vt-22f100c63670": false, "v1": false} {
		if err := checkVersion(tag, repo); (err == nil) != ok {
			t.Errorf("%s: %v", tag, err)
		}
	}
}

// checkRelease takes a whole release of the right key alone.
func TestCheckRelease(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	dir := t.TempDir()
	t.Chdir(dir)
	conf, _ := json.Marshal(map[string]any{"updates": map[string]string{"publicKey": base64.StdEncoding.EncodeToString(pub), "github": "o/r"}})
	write := func(name string, b []byte) {
		t.Helper()
		if err := os.WriteFile(name, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("mygo.json", conf)
	os.Mkdir("rel", 0o755)
	manifest := func(plat, file, ver string, key ed25519.PrivateKey) {
		b := []byte("app of " + file)
		sum := sha256.Sum256(b)
		write("rel/"+file, b)
		m, _ := json.Marshal(map[string]any{"version": ver, "url": "https://github.com/o/r/releases/download/v1.0.0/" + file, "size": len(b),
			"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(key, sum[:])), "signature2": "x"})
		write("rel/update-"+plat+".json", m)
	}
	for _, p := range platforms {
		goos, goarch, _ := strings.Cut(p, "/")
		_, setup := installer("1.0.0", goos, goarch)
		write("rel/"+setup, []byte(setup))
		manifest(goos+"-"+goarch, goos+goarch+".zip", "1.0.0", priv)
	}
	for range 2 { // SHA256SUMS of the first check doesn't bother the second
		if err := checkRelease("v1.0.0", "rel"); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile("rel/" + sums); strings.Count(string(b), "\n") != 15 {
		t.Errorf("the sums:\n%s", b)
	}
	bad := func(what string, change, undo func()) {
		t.Helper()
		change()
		if checkRelease("1.0.0", "rel") == nil {
			t.Errorf("%s: taken", what)
		}
		undo()
		if err := checkRelease("1.0.0", "rel"); err != nil {
			t.Fatalf("after %s: %v", what, err)
		}
	}
	good := func() { manifest("linux-arm64", "linuxarm64.zip", "1.0.0", priv) }
	bad("another key", func() { manifest("linux-arm64", "linuxarm64.zip", "1.0.0", other) }, good)
	bad("another version", func() { manifest("linux-arm64", "linuxarm64.zip", "1.0.1", priv) }, good)
	bad("a changed archive", func() { write("rel/linuxarm64.zip", []byte("app of linuxarm64.ziq")) }, good)
	bad("a stray file", func() { write("rel/x", nil) }, func() { os.Remove("rel/x") })
	bad("no dmg", func() { os.Rename("rel/agentyard-darwin-arm64.dmg", "x") }, func() { os.Rename("x", "rel/agentyard-darwin-arm64.dmg") })
	bad("no manifest", func() { os.Remove("rel/update-linux-arm64.json") }, good)
}

// The notices are those of the terminal's library that ships.
func TestGhosttyNotices(t *testing.T) {
	b, err := os.ReadFile("../third_party/mygo/plugins/terminal/mygo-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	all, ours := strings.Count(string(b), "/releases/download/"), strings.Count(string(b), "/releases/download/"+ghosttyRelease+"/")
	if ours == 0 || ours != all {
		t.Errorf("%d of the library's %d files are of %s", ours, all, ghosttyRelease)
	}
	if _, err := os.Stat(ghosttyRelease + "-LICENSES.txt"); err != nil {
		t.Error(err)
	}
}

// The programs end up beside the app's own, each signed.
func TestSign(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("codesign is macOS's")
	}
	t.Setenv("AGENTYARD_CODESIGN_IDENTITY", "")
	app := filepath.Join(t.TempDir(), "x.app")
	bin, err := os.ReadFile("/usr/bin/true")
	if err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"MacOS/agentyard-gui": bin, "Resources/agentyard": bin, "Resources/agentyard-browser": bin,
		"Info.plist": []byte(`<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleExecutable</key><string>agentyard-gui</string><key>CFBundleIdentifier</key><string>x.y</string></dict></plist>`)} {
		p := filepath.Join(app, "Contents", name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := sign(app); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agentyard", "agentyard-browser"} {
		if err := codesign("--verify", "--strict", filepath.Join(app, "Contents", "MacOS", name)); err != nil {
			t.Error(err)
		}
	}
}
