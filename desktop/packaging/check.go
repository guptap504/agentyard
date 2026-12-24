package main

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// updateManifest is what we read of update-<platform>.json.
type updateManifest struct {
	Version string `json:"version"`
	updateFile
	AppImage *updateFile  `json:"appImage"`
	Deltas   []updateFile `json:"deltas"`
}

type updateFile struct {
	URL        string `json:"url"`
	Size       int64  `json:"size"`
	Signature  string `json:"signature"`
	Signature2 string `json:"signature2"`
}

func (f updateFile) name() string { return path.Base(f.URL) }

func (m updateManifest) files() []updateFile {
	files := append([]updateFile{m.updateFile}, m.Deltas...)
	if m.AppImage != nil {
		files = append(files, *m.AppImage)
	}
	return files
}

// checkRelease checks the files of a whole release before they are
// published: every platform's installer and update, of this version, at the
// URLs they will have, signed with the key the app checks. It then writes
// SHA256SUMS.
func checkRelease(ver, dir string) error {
	ver = strings.TrimPrefix(ver, "v")
	var conf struct {
		Updates struct{ PublicKey, GitHub string }
	}
	b, err := os.ReadFile("mygo.json")
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, &conf); err != nil {
		return err
	}
	pub, err := base64.StdEncoding.DecodeString(conf.Updates.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("mygo.json: updates.publicKey isn't a key")
	}
	base := "https://github.com/" + conf.Updates.GitHub + "/releases/download/v" + ver + "/"
	want := []string{sums}
	for _, p := range platforms {
		goos, goarch, _ := strings.Cut(p, "/")
		_, setup := installer(ver, goos, goarch)
		manifest := "update-" + goos + "-" + goarch + ".json"
		want = append(want, setup, manifest)
		if _, err := os.Stat(filepath.Join(dir, setup)); err != nil {
			return err
		}
		b, err := os.ReadFile(filepath.Join(dir, manifest))
		if err != nil {
			return err
		}
		var m updateManifest
		if err := json.Unmarshal(b, &m); err != nil {
			return fmt.Errorf("%s: %w", manifest, err)
		}
		if m.Version != ver {
			return fmt.Errorf("%s is of version %s", manifest, m.Version)
		}
		for _, f := range m.files() {
			want = append(want, f.name())
			if f.URL != base+f.name() {
				return fmt.Errorf("%s: %s isn't this release's", manifest, f.URL)
			}
			data, err := os.ReadFile(filepath.Join(dir, f.name()))
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			sig, _ := base64.StdEncoding.DecodeString(f.Signature)
			if int64(len(data)) != f.Size || f.Signature2 == "" || !ed25519.Verify(pub, sum[:], sig) {
				return fmt.Errorf("%s: %s isn't the file that was signed, or not with the release key", manifest, f.name())
			}
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var out strings.Builder
	for _, e := range entries {
		if !slices.Contains(want, e.Name()) {
			return fmt.Errorf("%s isn't part of a release", e.Name())
		}
		if e.Name() == sums {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return err
		}
		fmt.Fprintf(&out, "%x  %s\n", sha256.Sum256(data), e.Name())
	}
	return os.WriteFile(filepath.Join(dir, sums), []byte(out.String()), 0o644)
}

const sums = "SHA256SUMS"
