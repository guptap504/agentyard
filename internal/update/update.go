// Package update is what agentyard's own code knows of a release: where
// releases are published, the release key, what a release version is, and
// the file that says which release an installed app is of. The updates
// themselves are MyGo's (desktop/packaging makes them, desktop/core
// installs them). It also says which build is running (BuildID), release
// or not.
package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// Repo is where releases are published.
const Repo = "guptap504/agentyard"

// publicKey is the release key's public half (base64 ed25519). Its private
// half is the AGENTYARD_SIGNING_KEY secret of the repo's Actions.
var publicKey = "9BeKHl4ZhS9SVnuhJpkIJMTTHWqXpLDZn1NttVHAQA4="

// PublicKey is the release key built in (base64).
func PublicKey() string { return publicKey }

// IsRelease says whether v is a release version (semver, with or without
// a v: 0.9.0, v0.9.0-rc.1). A development build's (20261219-dev) isn't.
func IsRelease(v string) bool {
	core, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(v), "v"), "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, p := range parts {
		if n, err := strconv.Atoi(p); err != nil || n < 0 {
			return false
		}
	}
	return true
}

// Release is the file a release carries in its install root (release.json;
// in a macOS bundle, Contents/Resources/release.json). An app without it
// wasn't installed from a release (a development build in bin/, say).
type Release struct {
	Version  string `json:"version"`
	Platform string `json:"platform"`
}

// ErrNotRelease: this app wasn't installed from a release.
var ErrNotRelease = errors.New("this agentyard wasn't installed from a release, so it doesn't update itself")

// ErrTranslocated: macOS runs the app from a read-only copy (it was opened
// where it was downloaded), so it can't be replaced.
var ErrTranslocated = errors.New("macOS runs agentyard from a temporary read-only copy: move agentyard.app to Applications (or any folder of yours) and open it from there to update")

func releaseFile(root string) string {
	if strings.HasSuffix(root, ".app") {
		return filepath.Join(root, "Contents", "Resources", "release.json")
	}
	return filepath.Join(root, "release.json")
}

// Root is the install root of the app at exe: its .app bundle on macOS
// (exe is Contents/MacOS/…), else exe's folder. It must hold release.json.
func Root(exe string) (string, Release, error) {
	exe, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return "", Release{}, err
	}
	root := filepath.Dir(exe)
	if runtime.GOOS == "darwin" {
		if filepath.Base(root) != "MacOS" || filepath.Base(filepath.Dir(root)) != "Contents" {
			return "", Release{}, ErrNotRelease
		}
		root = filepath.Dir(filepath.Dir(root))
		if strings.Contains(root, "/AppTranslocation/") {
			return "", Release{}, ErrTranslocated
		}
	}
	r, err := readRelease(root)
	if err != nil {
		return "", Release{}, ErrNotRelease
	}
	return root, r, nil
}

// WriteRelease stamps root as a release install (desktop/packaging).
func WriteRelease(root string, r Release) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(releaseFile(root)), 0o755); err != nil {
		return err
	}
	return os.WriteFile(releaseFile(root), append(b, '\n'), 0o644)
}

func readRelease(root string) (Release, error) {
	b, err := os.ReadFile(releaseFile(root))
	if err != nil {
		return Release{}, err
	}
	var r Release
	if err := json.Unmarshal(b, &r); err != nil || !IsRelease(r.Version) {
		return Release{}, fmt.Errorf("%s: no release version", releaseFile(root))
	}
	return r, nil
}
