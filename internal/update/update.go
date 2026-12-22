// Package update is the app's self-updater. A release publishes a
// manifest (latest.json) naming each platform's archive with its SHA-256,
// and the manifest's ed25519 signature (latest.json.sig) by the release
// key, whose public half is built in here. The updater fetches both,
// installs nothing the key didn't sign, downloads this platform's archive,
// checks its hash, unpacks it beside the installed app, and swaps it in
// when the user restarts.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Repo is where releases are published.
const Repo = "guptap504/agentyard"

// DefaultBase is where the latest release's files are downloaded from.
const DefaultBase = "https://github.com/" + Repo + "/releases/latest/download"

// publicKey is the release key's public half (base64 ed25519). Its private
// half is the AGENTYARD_SIGNING_KEY secret of the repo's Actions.
var publicKey = "9BeKHl4ZhS9SVnuhJpkIJMTTHWqXpLDZn1NttVHAQA4="

// Manifest is a release, as latest.json says.
type Manifest struct {
	Version string           `json:"version"` // semver, no v: 0.2.0
	Date    time.Time        `json:"date"`
	Notes   string           `json:"notes,omitempty"` // release notes (Markdown)
	Assets  map[string]Asset `json:"assets"`          // by platform: darwin-arm64, linux-amd64, windows-amd64…
}

// Asset is one platform's archive.
type Asset struct {
	Name   string `json:"name"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"` // hex
	Size   int64  `json:"size"`
}

// Platform is this build's key in Manifest.Assets.
func Platform() string { return runtime.GOOS + "-" + runtime.GOARCH }

// Base is where to fetch the manifest from: $AGENTYARD_UPDATE_URL (a
// mirror, or a test server) or the latest GitHub release. Whatever serves
// it, the signature must verify.
func Base(getenv func(string) string) string {
	if v := strings.TrimRight(getenv("AGENTYARD_UPDATE_URL"), "/"); v != "" {
		return v
	}
	return DefaultBase
}

const maxManifest = 1 << 20

// Fetch gets the latest release's manifest from base and verifies its
// signature.
func Fetch(ctx context.Context, c *http.Client, base string) (*Manifest, error) {
	body, err := get(ctx, c, base+"/latest.json", maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := get(ctx, c, base+"/latest.json.sig", 4096)
	if err != nil {
		return nil, err
	}
	if err := Verify(body, sig); err != nil {
		return nil, err
	}
	var m Manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, fmt.Errorf("the release manifest: %w", err)
	}
	if _, ok := parseVersion(m.Version); !ok {
		return nil, fmt.Errorf("the release manifest names no version (%q)", m.Version)
	}
	return &m, nil
}

// ErrSignature: the manifest isn't signed by the release key.
var ErrSignature = errors.New("the release manifest's signature doesn't verify: not installing it")

// Verify checks sig (base64, as latest.json.sig holds it) over body with
// the release key.
func Verify(body, sig []byte) error { return VerifyWith(body, sig, publicKey) }

// PublicKey is the release key built in (base64).
func PublicKey() string { return publicKey }

// VerifyWith checks sig over body with the base64 public key pub64.
func VerifyWith(body, sig []byte, pub64 string) error {
	pub, err := base64.StdEncoding.DecodeString(pub64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("update: the built-in release key is malformed")
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || !ed25519.Verify(ed25519.PublicKey(pub), body, s) {
		return ErrSignature
	}
	return nil
}

// Sign signs body with seed (base64 ed25519 seed, as the secret holds it),
// for the release workflow.
func Sign(body []byte, seed string) (string, error) {
	b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(b) != ed25519.SeedSize {
		return "", errors.New("the signing key isn't a base64 ed25519 seed")
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(ed25519.NewKeyFromSeed(b), body)), nil
}

func get(ctx context.Context, c *http.Client, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: %s", url, res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("%s: more than %d bytes", url, limit)
	}
	return b, nil
}

// Newer says whether latest is a later version than current. A current
// that isn't a release version (a development build, 20261219-dev) is
// never updated.
func Newer(latest, current string) bool {
	l, ok1 := parseVersion(latest)
	c, ok2 := parseVersion(current)
	return ok1 && ok2 && compare(l, c) > 0
}

// IsRelease says whether v is a release version (semver), so this build
// can update itself.
func IsRelease(v string) bool {
	_, ok := parseVersion(v)
	return ok
}

type version struct {
	n   [3]int
	pre string // "" for a release; rc.1 sorts before it
}

func parseVersion(s string) (version, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "v")
	var v version
	core, pre, _ := strings.Cut(s, "-")
	v.pre = pre
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p == "" {
			return v, false
		}
		v.n[i] = n
	}
	return v, true
}

func compare(a, b version) int {
	for i := range a.n {
		if a.n[i] != b.n[i] {
			if a.n[i] > b.n[i] {
				return 1
			}
			return -1
		}
	}
	switch {
	case a.pre == b.pre:
		return 0
	case a.pre == "":
		return 1
	case b.pre == "":
		return -1
	case a.pre > b.pre:
		return 1
	}
	return -1
}

// maxAsset caps an archive's size.
const maxAsset = 1 << 30

// Download fetches a into dir (as a.Name) and checks its size and SHA-256.
// One already there with the right hash is kept, not fetched again. What
// arrives is also written to count (nil: nowhere), to show how far it is
// of a.Size.
func Download(ctx context.Context, c *http.Client, a Asset, dir string, count io.Writer) (string, error) {
	if count == nil {
		count = io.Discard
	}
	if a.Size <= 0 || a.Size > maxAsset || len(a.SHA256) != 64 || a.Name == "" || filepath.Base(a.Name) != a.Name {
		return "", fmt.Errorf("the release manifest's asset %q is malformed", a.Name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, a.Name)
	if sum, err := fileSHA256(dst); err == nil && sum == a.SHA256 {
		return dst, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.URL, nil)
	if err != nil {
		return "", err
	}
	res, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("downloading %s: %s", a.Name, res.Status)
	}
	tmp, err := os.CreateTemp(dir, ".dl-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h, count), io.LimitReader(res.Body, a.Size+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("downloading %s: %w", a.Name, err)
	}
	if n != a.Size {
		return "", fmt.Errorf("downloading %s: %d bytes, the manifest says %d", a.Name, n, a.Size)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != a.SHA256 {
		return "", fmt.Errorf("downloading %s: its SHA-256 isn't the manifest's: not installing it", a.Name)
	}
	return dst, os.Rename(tmp.Name(), dst)
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
