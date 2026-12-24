// Package library finds libghostty-vt for the terminal plugin: next to
// the app or in the user's cache, as mygo-plugin.json names it.
package library

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/egoist/mygo"
)

// nativeLibraries is the format of mygo-plugin.json.
type nativeLibraries struct {
	Libraries []struct {
		Name  string                `json:"name"`
		Files map[string]nativeFile `json:"files"`
	} `json:"libraries"`
}

type nativeFile struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	// Unsigned is a macOS library's Unsigned hash.
	Unsigned string `json:"unsigned"`
}

// library returns the build of libghostty-vt for this platform that the
// manifest names.
func library(manifest []byte) (nativeFile, error) {
	var n nativeLibraries
	if err := json.Unmarshal(manifest, &n); err != nil {
		return nativeFile{}, err
	}
	target := runtime.GOOS + "-" + runtime.GOARCH
	for _, l := range n.Libraries {
		if f, ok := l.Files[target]; ok && l.Name == "libghostty-vt" {
			return f, nil
		}
	}
	return nativeFile{}, fmt.Errorf("terminal: libghostty-vt has no build for %s", target)
}

// Find returns the libghostty-vt that manifest names for this platform,
// the first of:
//
//   - the file $MYGO_GHOSTTY_VT names;
//   - the one among the app's resources (mygo.PathResources);
//   - the one next to the executable;
//   - the one in the user's cache (<cache>/mygo/natives/<sha256>/), where
//     agentyard's desktop/term/natives and `mygo build` put it, for
//     programs that are not packaged apps.
//
// Wherever it is, a file that is not the manifest's is refused, and nothing
// is downloaded here (agentyard).
func Find(manifest []byte) (string, error) {
	f, err := library(manifest)
	if err != nil {
		return "", err
	}
	if p := os.Getenv("MYGO_GHOSTTY_VT"); p != "" {
		return p, check(p, f)
	}
	var dirs []string
	if dir, err := mygo.App.Path(mygo.PathResources); err == nil {
		dirs = append(dirs, dir)
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	packaged := mygo.App.IsPackaged()
	if !packaged {
		if cached, err := cachePath(f); err == nil {
			dirs = append(dirs, filepath.Dir(cached))
		}
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, f.Name)
		if _, err := os.Stat(p); err == nil {
			return p, check(p, f)
		}
	}
	if packaged {
		return "", fmt.Errorf("terminal: %s is missing from the app", f.Name)
	}
	return "", fmt.Errorf("terminal: no %s: in agentyard's desktop folder, run go run ./term/natives", f.Name)
}

// check reports how the library at path is not f. macOS's may carry another
// signature, which signing an app gives it.
func check(path string, f nativeFile) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("terminal: %w", err)
	}
	if sum := sha256.Sum256(b); hex.EncodeToString(sum[:]) == f.SHA256 {
		return nil
	}
	if f.Unsigned != "" {
		if sum, err := Unsigned(b, runtime.GOARCH); err == nil && sum == f.Unsigned {
			return nil
		}
	}
	return fmt.Errorf("terminal: %s is not the library this app was built with: refused", path)
}

// cachePath returns where the CLI and this package keep a downloaded
// library.
func cachePath(f nativeFile) (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "mygo", "natives", f.SHA256, f.Name), nil
}
