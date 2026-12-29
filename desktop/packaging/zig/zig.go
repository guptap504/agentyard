// Package zig has the C compiler that two of the app's libraries are built
// with, for any platform on any other: Ghostty's (term/natives), and the
// browser's engine for Windows (packaging). It's pinned, and downloaded when
// it's first needed.
package zig

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/guptap504/agentyard/internal/sys"
)

const Version = "0.17.0" // Ghostty's minimum_zig_version

// Env names a zig of one's own to use instead.
const Env = "ZIG"

// sums are ziglang.org's hashes (download/index.json), by its names.
var sums = map[string]string{
	"aarch64-macos":  "b607e9b9234790a008116ae5bdb71c6243b84b9fb42a53a9e70fde41c06c536a",
	"x86_64-macos":   "4f9a1c5269aa17ebda5e6d3c2b89d6cbf36f7d2b22a0306e9ab98f25f95529c6",
	"aarch64-linux":  "9e8d11661d4ae3bd57702a3832781e23ad151dde5798e16a5ccd503f65234ff8",
	"x86_64-linux":   "1cbe9df9f27e6b78d14ccbca43b6703a404ef79ef1c463de901d7f088d4e2026",
	"x86_64-windows": "b5663f69581dcf391293fbf16c06cb80d81d806545ce618b4d0bab7f0eb8c428",
}

// Cache is where Zig, and what it keeps of its builds, goes: MyGo's place for
// native libraries, in the user's cache.
func Cache() (string, error) {
	dir, err := os.UserCacheDir()
	return filepath.Join(dir, "mygo", "natives", "build"), err
}

// Tool is the program zig, downloaded into dir once.
func Tool(dir string) (string, error) {
	if own := os.Getenv(Env); own != "" {
		return own, nil
	}
	arch := map[string]string{"arm64": "aarch64", "amd64": "x86_64"}[runtime.GOARCH]
	host := arch + "-" + runtime.GOOS
	if runtime.GOOS == "darwin" {
		host = arch + "-macos"
	}
	want, ok := sums[host]
	if !ok {
		return "", fmt.Errorf("no Zig pinned for %s", host)
	}
	name := "zig-" + host + "-" + Version
	ext, exe := ".tar.xz", filepath.Join(dir, name, "zig")
	if runtime.GOOS == "windows" {
		ext, exe = ".zip", exe+".exe"
	}
	if _, err := os.Stat(exe); err == nil {
		return exe, nil
	}
	archive := filepath.Join(dir, name+ext)
	if err := Download("https://ziglang.org/download/"+Version+"/"+name+ext, want, archive); err != nil {
		return "", err
	}
	defer os.Remove(archive)
	if out, err := sys.Command("tar", "-xf", archive, "-C", dir).CombinedOutput(); err != nil { // Windows' tar reads zip files
		return "", fmt.Errorf("unpacking %s: %w: %s", archive, err, strings.TrimSpace(string(out)))
	}
	return exe, nil
}

// Environ is what zig needs to keep its own files in dir.
func Environ(dir string) []string {
	return []string{"ZIG_GLOBAL_CACHE_DIR=" + filepath.Join(dir, "zig-global"), "ZIG_LOCAL_CACHE_DIR=" + filepath.Join(dir, "zig-local")}
}

// Download writes url to path if its SHA-256 is want.
func Download(url, want, path string) error {
	if url == "" {
		return errors.New("no download")
	}
	c := http.Client{Timeout: 10 * time.Minute}
	r, err := c.Get(url)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", url, r.Status)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r.Body)
	if err = errors.Join(err, f.Close()); err == nil {
		var got string
		if got, err = Sum(path); err == nil && got != want {
			err = fmt.Errorf("%s: SHA-256 is %s, not %s: refused", url, got, want)
		}
	}
	if err != nil {
		os.Remove(path)
	}
	return err
}

// Sum is the SHA-256 of the file at path.
func Sum(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	_, err = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), err
}
